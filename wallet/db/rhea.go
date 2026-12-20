// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA lending storage. Operation records (supply, withdraw, sweep) live in
// their own table keyed by operation ID, with a creation-stamp index for
// newest-first listing and an active index holding the records that still
// need polling (RheaOp.Active), including terminal records whose state was
// locally inferred. Account records hold what this installation has learned
// about each identity's multichain account (MCA): when it was first seen,
// in chain time, and how far its nonce history has been verified. Discovery
// never depends on account records; they only narrow later work.

package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/kvstore"
	"github.com/bisoncraft/caribou/wallet/intents"
)

const (
	rheaOpsTable      = "rheaOps"
	rheaAccountsTable = "rheaAccounts"

	rheaStampIndexName  = "rheaStamp"
	rheaActiveIndexName = "rheaActive"
)

// ErrRheaOpNotFound is returned by RheaOp for an unknown operation ID.
var ErrRheaOpNotFound = util.ErrorKind("rhea op not found")

// RHEA operation kinds.
const (
	RheaOpSupply   = "supply"
	RheaOpWithdraw = "withdraw"
	RheaOpSweep    = "sweep"
)

// RHEA operation states. A supply's 1Click leg uses the intents states
// (QUOTED, DEPOSIT_SENT, the service statuses, EXPIRED, DEPOSIT_FAILED) until
// delivery; a delivered supply is then attributed from receipts. Withdraw
// and sweep start with a signed business submitted through the relayer.
const (
	// RheaStateDelivered: 1Click reports the supply delivered; receipt
	// attribution is pending. Active.
	RheaStateDelivered = "DELIVERED"
	// RheaStateSupplied: receipts show the delivery supplied to Burrow.
	// Terminal.
	RheaStateSupplied = "SUPPLIED"
	// RheaStatePartial: receipts show part of the delivery supplied and
	// the rest refunded into the MCA's plain balance (located, sweepable).
	// Terminal.
	RheaStatePartial = "PARTIAL"
	// RheaStateStranded: tokens attributed to the operation sit in the
	// MCA's plain balance, located and sweepable. Terminal for the
	// operation.
	RheaStateStranded = "STRANDED"
	// RheaStateDeliveryUnresolved: receipts are unavailable, incomplete,
	// or show a refund outside the MCA. Active.
	RheaStateDeliveryUnresolved = "DELIVERY_UNRESOLVED"

	// RheaStateSigned: a business is signed and persisted, not yet
	// submitted. Active.
	RheaStateSigned = "SIGNED"
	// RheaStateSubmitted: the relayer accepted the business. Active.
	RheaStateSubmitted = "SUBMITTED"
	// RheaStateSubmitUnknown: the submission's outcome is unknown. Active.
	RheaStateSubmitUnknown = "SUBMIT_UNKNOWN"
	// RheaStateExecuted: an exec carrying the signed business is
	// attributed, and its evidence has not yet settled the outcome (a
	// sweep whose receipts are missing or contradictory). Active and
	// retried.
	RheaStateExecuted = "EXECUTED"
	// RheaStateDelivering: the withdrawal's 1Click leg is in progress.
	// Active.
	RheaStateDelivering = "DELIVERING"
	// RheaStateWithdrawn: the withdrawal's 1Click leg delivered to the
	// wallet. Terminal.
	RheaStateWithdrawn = "WITHDRAWN"
	// RheaStateWithdrawnFromAccount: the withdrawal's 1Click leg delivered
	// to the wallet, but the exec's Burrow withdrawal moved less into the
	// MCA than was sent: the shortfall (RheaOp.DrawnFromAccount) came from
	// the MCA's plain balance, and that much stayed supplied. Terminal.
	RheaStateWithdrawnFromAccount = "WITHDRAWN_FROM_ACCOUNT"
	// RheaStateNotExecuted: finalized chain state past the deadline shows
	// the signed nonce unconsumed. Terminal.
	RheaStateNotExecuted = "NOT_EXECUTED"
	// RheaStateExecFailed: the attributed exec's child receipts failed in
	// part; moved tokens are recorded. Terminal.
	RheaStateExecFailed = "EXEC_FAILED"
	// RheaStateNonceConsumedUnattributed: the nonce was consumed by an exec
	// that does not carry this operation's signature, or whose exec could
	// not be found. Active.
	RheaStateNonceConsumedUnattributed = "NONCE_CONSUMED_UNATTRIBUTED"
)

// rheaTerminalStates are the states that need no further polling. The
// 1Click terminal statuses and the local EXPIRED and DEPOSIT_FAILED end a
// supply that never delivered. A withdrawal or sweep leg that 1Click
// refunds is not terminal: the refund returns to the MCA and is attributed
// as STRANDED funds (see Terminal).
var rheaTerminalStates = map[string]bool{
	RheaStateSupplied:             true,
	RheaStatePartial:              true,
	RheaStateStranded:             true,
	RheaStateWithdrawn:            true,
	RheaStateWithdrawnFromAccount: true,
	RheaStateNotExecuted:          true,
	RheaStateExecFailed:           true,
	IntentsStateExpired:           true,
	IntentsStateDepositFailed:     true,
	intents.StatusRefunded:        true,
	intents.StatusFailed:          true,
}

// RheaPendingBusinessStates are the states in which a signed business may
// still be admitted by its MCA.
var RheaPendingBusinessStates = map[string]bool{
	RheaStateSigned:        true,
	RheaStateSubmitted:     true,
	RheaStateSubmitUnknown: true,
}

// RheaLeg is an operation's 1Click leg. Amounts are the quote's base-unit
// strings for the leg's assets.
type RheaLeg struct {
	DepositAddress string `json:"depositAddress"`
	DepositMemo    string `json:"depositMemo,omitempty"`
	OriginAsset    string `json:"originAsset"`
	DestAsset      string `json:"destAsset"`
	AmountIn       string `json:"amountIn"`
	AmountOut      string `json:"amountOut"`
	MinAmountOut   string `json:"minAmountOut,omitempty"`
	// Recipient and CustomRecipientMsg are where and how the leg pays out;
	// RefundTo is where 1Click refunds the deposit.
	Recipient          string          `json:"recipient,omitempty"`
	CustomRecipientMsg string          `json:"customRecipientMsg,omitempty"`
	RefundTo           string          `json:"refundTo,omitempty"`
	Deadline           time.Time       `json:"deadline"`
	QuoteEnvelope      json.RawMessage `json:"quoteEnvelope,omitempty"`
	DepositTxID        string          `json:"depositTxID,omitempty"`
	// DepositTxFee is the origin network's fee for the deposit, in the
	// origin chain's parent-asset atoms; USDDepositFee its value at send.
	DepositTxFee  uint64  `json:"depositTxFee,omitempty"`
	USDDepositFee float64 `json:"usdDepositFee,omitempty"`
	Status        string  `json:"status,omitempty"`
	RefundReason  string  `json:"refundReason,omitempty"`
	// Unconfirmed marks a supply that ended EXPIRED with no deposit
	// transaction recorded and none reported by the service. The deposit
	// may still have been sent: the operation couldn't be confirmed,
	// which is not proof that nothing was sent.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// SendError is why the wallet's deposit send failed after the
	// operation was stored. The send may still have been broadcast: the
	// deposit address shows whether it was, and an unfunded quote expires.
	SendError    string   `json:"sendError,omitempty"`
	NearTxHashes []string `json:"nearTxHashes,omitempty"`
	// SawNearHashes records that 1Click listed NEAR transactions for a
	// supply leg at some point. It is set before a later status can replace
	// the list, and never cleared. A FAILED status, or a REFUNDED one with
	// an empty list, after that goes through receipt attribution instead of
	// ending the operation.
	SawNearHashes bool `json:"sawNearHashes,omitempty"`
	// ListedNearTxHashes is every NEAR transaction 1Click has listed for a
	// supply leg, in first-listed order, kept when a later status replaces
	// or empties NearTxHashes. Attribution reads every one, so a
	// transaction 1Click stops listing is still examined: a delivery it
	// carries keeps the operation from being settled as anything else. It
	// grows only, and holds at most one more entry than attribution reads,
	// so a union over the bound is still recognized as one.
	ListedNearTxHashes []string `json:"listedNearTxHashes,omitempty"`
	// ListedComplete is set when ListedNearTxHashes has been kept since
	// the wallet first observed a transaction list for the leg, so it holds
	// every list the wallet observed. Complete means observed: status reads
	// can be up to the attribution backoff (two hours) apart, and a list
	// 1Click published and replaced between two reads is never seen. A leg
	// that saw transactions before the union was kept (SawNearHashes set
	// with no union) never gets it: its earlier lists are lost, and a supply
	// is ended on 1Click's report (RheaReportedEnd) only from a complete
	// history.
	ListedComplete bool `json:"listedComplete,omitempty"`
	// UnknownNearTxs records dropped transactions (listed earlier, no
	// longer on NearTxHashes) that every regular and archival endpoint
	// reported unknown after the quote deadline. Such a transaction no
	// longer blocks attribution while it stays off the current list; one
	// that 1Click lists again is read like any other, and its record is
	// removed. A record is an observation at its check time under an
	// accepted policy, not proof the transaction can never land.
	UnknownNearTxs []RheaUnknownTx `json:"unknownNearTxs,omitempty"`
	// IntentHashes is the intent hash list 1Click reported with
	// NearTxHashes, stored and replaced together with it: a delivery is
	// attributed only through a verifier withdrawal whose intent hash is on
	// the list reported with the transaction that carries it.
	IntentHashes []string `json:"intentHashes,omitempty"`
	// CreditedTx and CreditedIntent claim the delivery a supply was
	// credited with: the transaction and the verifier withdrawal's intent
	// hash. No two operations claim the same transaction or intent.
	CreditedTx     string `json:"creditedTx,omitempty"`
	CreditedIntent string `json:"creditedIntent,omitempty"`
	// Received marks a delivery whose receipts show the recipient kept some
	// of the tokens. A later 1Click refund report then contradicts the
	// chain and is not adopted. Like VerifierRefunded it is recomputed by
	// every attribution from the current lists, and a list change clears
	// it.
	Received bool `json:"received,omitempty"`
	// VerifierRefunded marks a delivery whose receipts, in a unique, final,
	// fully reported transaction, show the verifier → recipient transfer
	// returned in full: the evidence required before a later 1Click
	// refund report is adopted. It holds only for the transaction set it
	// was established on: every attribution recomputes it, and a changed
	// transaction list clears it.
	VerifierRefunded bool `json:"verifierRefunded,omitempty"`
	// UnattributedStatus is 1Click's status for a withdrawal's or sweep's
	// deposit address, read while its business is unattributed
	// (NONCE_CONSUMED_UNATTRIBUTED). It is shown, and nothing else: it
	// drives no attribution, ledger event, amount or leg state, because a
	// deposit to the address does not identify the exec that made it.
	UnattributedStatus string `json:"unattributedStatus,omitempty"`
	// Inferred and InferredFrom carry the intents engine's
	// locally-inferred terminal state semantics (see IntentsSwap).
	Inferred     bool   `json:"inferred,omitempty"`
	InferredFrom string `json:"inferredFrom,omitempty"`
	// DestTxIDs, RefundTxIDs and Delivered are the swap service's report of
	// the leg's payout transactions, its refund transactions and the amount
	// delivered, in the destination asset's base units, as swaps record
	// them. They are reports: a payout is in the wallet only when the
	// wallet itself shows it.
	DestTxIDs   []string `json:"destTxIDs,omitempty"`
	RefundTxIDs []string `json:"refundTxIDs,omitempty"`
	Delivered   string   `json:"delivered,omitempty"`
}

// RheaRelayerLeg is an operation's signed business and its submission.
type RheaRelayerLeg struct {
	// SignedRequest is the exact request JSON submitted to the relayer,
	// persisted before any submission.
	SignedRequest json.RawMessage `json:"signedRequest"`
	Nonce         uint64          `json:"nonce"`
	// Deadline is the business deadline (chain time).
	Deadline time.Time `json:"deadline"`
	BatchID  string    `json:"batchID,omitempty"`
	TxHash   string    `json:"txHash,omitempty"`
	// RelayerError is the relayer's error text, if any, made printable and
	// cut to rhea.ErrorTextLimit bytes. It is not evidence that nothing was
	// submitted.
	RelayerError string `json:"relayerError,omitempty"`
	// Unconfirmed marks a NOT_EXECUTED conclusion that rests on the MCA's
	// nonce and deadline semantics (a stale or expired business cannot
	// execute), which a funded test has yet to confirm.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// NonceConsumedAt is when a quorum of endpoints first corroborated the
	// signed nonce consumed while no exec carrying the business was found
	// (NONCE_CONSUMED_UNATTRIBUTED). The consuming exec, and so its block,
	// is unknown; this is the earliest time the wallet knew the nonce was
	// spent. It dates the unattributed-nonce override (RheaOverride).
	NonceConsumedAt *time.Time `json:"nonceConsumedAt,omitempty"`
	// SupersededBy and SupersedingBusiness name the exec that consumed the
	// signed nonce with a different business: its transaction hash and the
	// SHA-256 of that business's canonical encoding, in hex. Set with
	// NOT_EXECUTED when the exec's receipt tree was final and fully
	// reported; the nonce only rises, so the signed business can never be
	// admitted.
	SupersededBy        string `json:"supersededBy,omitempty"`
	SupersedingBusiness string `json:"supersedingBusiness,omitempty"`
}

// RheaNoAccountProof is the evidence that a creation supply can no longer
// create its MCA: the transaction carrying its delivery is final and fully
// reported, it created no MCA, and a quorum of RPC endpoints, with none
// disagreeing, reported no MCA for the identity at a final block above
// every block of that transaction.
type RheaNoAccountProof struct {
	DeliveryTx  string `json:"deliveryTx"`
	BlockHeight uint64 `json:"blockHeight"`
	BlockHash   string `json:"blockHash"`
}

// RheaDismissal records that the user dismissed an unresolved operation.
// Dismissing moves no funds and changes no accounting: the operation keeps
// its state, amounts, refunds, notes, and ledger events, and leaves the
// active set.
type RheaDismissal struct {
	At time.Time `json:"at"`
	// Note says what was dismissed, on what evidence, what the operation's
	// last evidence showed, and what the dismissal changed.
	Note string `json:"note"`
	// Binding is set on a creation supply dismissed after its delivery
	// created the MCA (see RheaBindingProof).
	Binding *RheaBindingProof `json:"binding,omitempty"`
}

// RheaReportedEnd records a supply ended REFUNDED on 1Click's report after
// 1Click had listed NEAR transactions: every transaction it ever listed
// (RheaLeg.ListedComplete), the supply's own deposit included, read final
// and fully reported, or was a dropped transaction every endpoint reported
// unknown (RheaLeg.UnknownNearTxs), and none carried a delivery to the
// recipient with the operation's token and message, under any intent. The
// ending trusts 1Click's report, since a delivery in a transaction 1Click
// never listed cannot be ruled out on chain. A reported FAILED never ends
// a supply this way: the deposit reached 1Click, and FAILED does not say it
// was returned. The operation records no ledger events, and the record
// keeps it from being returned to receipt attribution.
type RheaReportedEnd struct {
	// Status is the reported REFUNDED.
	Status string    `json:"status"`
	At     time.Time `json:"at"`
	// NearTxHashes is every transaction 1Click has listed, the dropped ones
	// included; IntentHashes the intent list reported with the current
	// transactions; UnknownNearTxHashes the dropped transactions not read
	// because every endpoint reported them unknown (RheaLeg.UnknownNearTxs).
	NearTxHashes        []string `json:"nearTxHashes,omitempty"`
	IntentHashes        []string `json:"intentHashes,omitempty"`
	UnknownNearTxHashes []string `json:"unknownNearTxHashes,omitempty"`
}

// RheaUnknownTx is the observation that every regular and archival NEAR
// endpoint reported a dropped transaction unknown, with the 1Click status
// and lists current when the check was made.
type RheaUnknownTx struct {
	Hash         string    `json:"hash"`
	CheckedAt    time.Time `json:"checkedAt"`
	Status       string    `json:"status,omitempty"`
	NearTxHashes []string  `json:"nearTxHashes,omitempty"`
	IntentHashes []string  `json:"intentHashes,omitempty"`
}

// Policy override kinds (RheaOverride.Kind).
const (
	// RheaOverrideUnattributedNonce acknowledges a withdrawal or sweep left
	// in NONCE_CONSUMED_UNATTRIBUTED. It ends nothing: the operation stays
	// active, the exec is still searched for, and a late exec is still
	// attributed, with its leg followed and its ledger events recorded.
	RheaOverrideUnattributedNonce = "unattributed_nonce"
	// RheaOverrideCreationGuard releases the creation guard a creation
	// supply holds while its delivery is attributed. The supply stays
	// active and is still attributed.
	RheaOverrideCreationGuard = "creation_guard"
)

// RheaOverride records a policy override: the user, warned of the
// financial risk, acknowledged it in place of evidence that has not
// arrived. It is not evidence and settles nothing: it sets no
// EvidenceFinal, NoAccountProof or Dismissal, changes no amounts, ledger
// events or state, and stops no polling. The fields after Note are the conditions
// observed when it was accepted.
type RheaOverride struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
	Note string    `json:"note"`
	// QuoteDeadline is the 1Click quote deadline of the operation's leg.
	QuoteDeadline time.Time `json:"quoteDeadline"`
	// ServiceStatus is the 1Click status of the leg's deposit address,
	// read when the override was accepted, or NO_STATUS when 1Click had
	// no status for the address (HTTP 404) past the quote deadline.
	ServiceStatus string `json:"serviceStatus"`
	// NonceConsumedAt is RheaRelayerLeg.NonceConsumedAt (unattributed
	// nonce).
	NonceConsumedAt *time.Time `json:"nonceConsumedAt,omitempty"`
	// NoAccountBlockHeight and NoAccountBlockHash name the final block at
	// which a quorum of endpoints reported no MCA for the identity
	// (creation guard).
	NoAccountBlockHeight uint64 `json:"noAccountBlockHeight,omitempty"`
	NoAccountBlockHash   string `json:"noAccountBlockHash,omitempty"`
}

// RheaBindingProof establishes that a creation supply's MCA exists: a
// quorum of endpoints, none disagreeing, reported the account manager
// binding the identity to MCA at a final block. RheaOp.MCA alone is not
// such proof; it can name the receiver of a transfer that was refunded.
type RheaBindingProof struct {
	MCA         string `json:"mca"`
	BlockHeight uint64 `json:"blockHeight"`
	BlockHash   string `json:"blockHash"`
}

// RheaExecMovement is the movement of an operation's token through the
// MCA's plain balance within its exec's receipt subtree, read from the
// exec's final NEP-141 transfer events, in token base units.
type RheaExecMovement struct {
	// Out is everything of the token leaving the MCA, gross.
	Out string `json:"out"`
	// Returned is everything of the token paid into the MCA in the same
	// subtree, such as the refund of a transfer call the receiver did not
	// use in full.
	Returned string `json:"returned"`
}

// RheaLedgerEvent is one verified NEP-141 transfer of an operation's token
// into (a credit) or out of (a debit) its MCA's plain balance, read from a
// final, fully reported receipt tree and placed at the height of the block
// holding the receipt that logged it. Key identifies the movement (see
// RheaLedgerKey), so the same transfer seen again, through another
// transaction list, a reattribution, or another operation, is one event.
type RheaLedgerEvent struct {
	Key       string `json:"key"`
	ReceiptID string `json:"receiptID"`
	Token     string `json:"token"`
	Account   string `json:"account"`
	Credit    bool   `json:"credit"`
	Amount    string `json:"amount"`
	BlockHash string `json:"blockHash"`
	Height    uint64 `json:"height"`
}

// RheaLedgerKey is a ledger event's identity: the receipt that logged the
// transfer, the log's position in it, the item's position in the event's
// data, the token, and the MCA.
func RheaLedgerKey(receiptID string, logIndex, itemIndex int, token, account string) string {
	return fmt.Sprintf("%s/%d/%d/%s/%s", receiptID, logIndex, itemIndex, token, account)
}

// RheaRefund is an amount attributed to a refund and the account it went
// to.
type RheaRefund struct {
	Account string `json:"account"`
	Amount  string `json:"amount"`
}

// The parties a supply's delivery can be recorded as returned to, outside
// the person's own lending account.
const (
	RheaPartyAccountManager = "accountManager"
	RheaPartyVerifier       = "verifier"
)

// RheaReturnedTo is a supply's recorded return to an account that isn't the
// person's: the party, its account, and the amount in token base units.
type RheaReturnedTo struct {
	Party   string `json:"party"`
	Account string `json:"account"`
	Amount  string `json:"amount"`
}

// RheaOp is a persisted lending operation. Token amounts are decimal
// strings in token base units unless the field says internal (Burrow
// internal units).
type RheaOp struct {
	ID string `json:"id"`
	// PreviewID is the approval the operation was made under: the ID of
	// the preview whose figures were shown. An execute call with a stored
	// PreviewID returns the stored operation and does nothing else. Empty
	// on operations stored before it existed.
	PreviewID         string `json:"previewID,omitempty"`
	Kind              string `json:"kind"`
	State             string `json:"state"`
	AccountManager    string `json:"accountManager"`
	MCA               string `json:"mca,omitempty"`
	Identity          string `json:"identity"`
	DerivationVersion uint32 `json:"derivationVersion"`
	TokenID           string `json:"tokenID"`
	// WalletAssetID is the supply's source or the withdrawal's
	// destination wallet asset.
	WalletAssetID uint32 `json:"walletAssetID"`

	Amount        string `json:"amount,omitempty"`
	Fee           string `json:"fee,omitempty"`
	GrossInternal string `json:"grossInternal,omitempty"`
	// ExtraDecimals is the market's extra decimals when a withdrawal was
	// signed, which scale its internal amounts to token base units.
	ExtraDecimals *uint8 `json:"extraDecimals,omitempty"`
	// GasToken is the token a sweep's GasPayment fee is paid in ("near"
	// for native NEAR); Fee is then in that token's base units.
	GasToken string `json:"gasToken,omitempty"`
	// ExecMovement is set on a sweep once its exec is attributed from
	// final receipts. It describes the exec; the ledger applies Ledger, not
	// this summary.
	ExecMovement *RheaExecMovement `json:"execMovement,omitempty"`
	// DrawnFromAccount is set on a withdrawal whose exec sent more than its
	// Burrow withdrawal moved into the MCA: the token base units taken from
	// the MCA's plain balance instead. It describes the exec; the ledger
	// applies Ledger, not this summary.
	DrawnFromAccount string `json:"drawnFromAccount,omitempty"`
	// Ledger holds the verified movements of the operation's token
	// through its MCA's plain balance, one per transfer, from every
	// attributed phase (a supply's delivery, an exec, a refund payout).
	// A later phase adds to it and never removes an event. Core derives
	// the STRANDED records of an MCA and token by replaying the events of
	// every operation in block order.
	Ledger []RheaLedgerEvent `json:"ledger,omitempty"`
	// PoolFlows are the operation's Burrow deposit and withdraw_succeeded
	// events for its MCA and token, the relayer fee's withdrawal included,
	// one per event (see RheaPoolFlow), written in the same update that
	// attributes each phase. PoolFlowsKnown is set once every phase that can
	// move the operation's money into or out of the pool has been
	// attributed, or the operation is proven never to have reached the pool.
	// A record without it has unknown flows, not none: GrossInternal,
	// Amount, Fees and DrawnFromAccount are never used as flows.
	PoolFlows      []RheaPoolFlow `json:"poolFlows,omitempty"`
	PoolFlowsKnown bool           `json:"poolFlowsKnown,omitempty"`
	// Split is a withdrawal's division into interest and the money put in
	// (see RheaInterestSplit).
	Split *RheaInterestSplit `json:"split,omitempty"`
	// EndedAt is the local time the operation was first recorded as no
	// longer open (it can't change the pool without its flows being
	// recorded), however it ended: attributed, retired, or dismissed.
	EndedAt *time.Time `json:"endedAt,omitempty"`
	// SourceBalanceRead is set on an ended supply once the source wallet's
	// balance was read successfully after it ended, with the wallet
	// reporting it was synced, and the new balance was in place. A balance
	// copied after a snapshot that holds the flag can't still hold the
	// money the supply sent.
	SourceBalanceRead bool `json:"sourceBalanceRead,omitempty"`
	// StartReading is stored with a supply that creates the account: zero
	// shares, and the market's pool at the final block where the account was
	// shown not to exist. It is the earlier reading for the share check of
	// the position's first settled reading.
	StartReading *RheaReadingPoint `json:"startReading,omitempty"`

	// Creation marks a supply that creates the MCA; CreationFee is the
	// fee previewed for it and MinDelivered the delivery floor the user
	// accepted, both in token base units.
	Creation     bool   `json:"creation,omitempty"`
	CreationFee  string `json:"creationFee,omitempty"`
	MinDelivered string `json:"minDelivered,omitempty"`

	Leg     *RheaLeg        `json:"leg,omitempty"`
	Relayer *RheaRelayerLeg `json:"relayer,omitempty"`

	Delivered string       `json:"delivered,omitempty"`
	Supplied  string       `json:"supplied,omitempty"`
	Fees      string       `json:"fees,omitempty"`
	Stranded  string       `json:"stranded,omitempty"`
	Refunds   []RheaRefund `json:"refunds,omitempty"`

	USDIn  float64 `json:"usdIn,omitempty"`
	USDOut float64 `json:"usdOut,omitempty"`

	// EvidenceFinal is set while an unresolved operation's state rests on
	// final, complete evidence: every transaction its resolution depends on
	// was read final and fully reported, and that evidence still does not
	// settle the outcome. Only such an operation can be dismissed. Each
	// resolution pass recomputes it.
	EvidenceFinal bool `json:"evidenceFinal,omitempty"`
	// NoAccountProof is set on a creation supply in DELIVERY_UNRESOLVED once
	// it can no longer create the MCA (see RheaNoAccountProof). It then no
	// longer holds the creation guard or blocks sweeps. A changed 1Click
	// transaction list clears it.
	NoAccountProof *RheaNoAccountProof `json:"noAccountProof,omitempty"`
	// Dismissal is set when the user dismissed the operation.
	Dismissal *RheaDismissal `json:"dismissal,omitempty"`
	// Override is set when the user accepted a policy override for the
	// operation (see RheaOverride).
	Override *RheaOverride `json:"override,omitempty"`
	// ReportedEnd is set on a supply ended REFUNDED on 1Click's report
	// after it listed NEAR transactions (see RheaReportedEnd).
	ReportedEnd *RheaReportedEnd `json:"reportedEnd,omitempty"`
	// ServiceDecimals is the swap service's decimals for the wallet asset
	// (WalletAssetID), the scale of the leg's amounts on the wallet's side:
	// AmountIn for a supply, AmountOut and Delivered for a payout. They can
	// be more than the wallet asset's own. Set when the operation is
	// created. An operation stored without it has no wallet-side amount:
	// the scale is never guessed.
	ServiceDecimals *uint8 `json:"serviceDecimals,omitempty"`
	// TokenDecimals is the market token's decimals, the scale of Amount and,
	// with ExtraDecimals, of the split's internal amounts. Set when the
	// operation is created.
	TokenDecimals *uint8 `json:"tokenDecimals,omitempty"`
	// Outcome, WalletAtoms and InterestToken are set when an operation is
	// read for display (see Core.RheaOps). They are never stored. Outcome
	// is RheaOutcomeActive, Done, Partial, Stranded, Failed, Unconfirmed or
	// Dismissed.
	// WalletAtoms is the leg's wallet-side amount in the wallet asset's
	// atoms: what a supply sent, or what a payout delivered once the service
	// reports it. InterestToken is a recorded split's interest in token
	// base units. Direction is RheaIntoPool or RheaToWallet
	// (DisplayDirection).
	Outcome       string `json:"outcome,omitempty"`
	WalletAtoms   string `json:"walletAtoms,omitempty"`
	InterestToken string `json:"interestToken,omitempty"`
	Direction     string `json:"direction,omitempty"`
	// RetryAt is when an operation that is backing off will next be read.
	// Core sets it when an operation is read for display; it is never
	// stored (StoreRheaOp drops it).
	RetryAt *time.Time `json:"retryAt,omitempty"`
	// NeedsAttention is set when an operation is read for display and its
	// state needs the user (see Core.RheaOps). It is never stored.
	NeedsAttention bool `json:"needsAttention,omitempty"`
	// CanDismiss is set when an operation is read for display and nothing
	// in its record stands in the way of a dismissal (see Core.RheaOps).
	// It offers an attempt, not a result: a creation supply's dismissal
	// still reads the account manager's binding at the call. It is never
	// stored.
	CanDismiss bool `json:"canDismiss,omitempty"`
	// ReturnedTo is set when a supply is read for display, its evidence is
	// final, and its refunds record a return to the account manager or the
	// intents verifier (see Core.RheaOps). It reports the recorded hop, not
	// who holds the money now. It is never stored.
	ReturnedTo *RheaReturnedTo `json:"returnedTo,omitempty"`

	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Operation outcomes, as an operation read for display carries them
// (RheaOp.Outcome).
const (
	// RheaOutcomeActive: under way (RheaOp.Active).
	RheaOutcomeActive = "active"
	// RheaOutcomeDone: a supply supplied in full, or a payout delivered.
	RheaOutcomeDone = "done"
	// RheaOutcomePartial: a supply of which part was supplied and the rest
	// left in the lending account.
	RheaOutcomePartial = "partial"
	// RheaOutcomeStranded: a supply that arrived in the lending account and
	// was not supplied.
	RheaOutcomeStranded = "stranded"
	// RheaOutcomeFailed: ended without doing what it was for.
	RheaOutcomeFailed = "failed"
	// RheaOutcomeUnconfirmed: a supply that ended with no deposit
	// transaction recorded and none reported (RheaLeg.Unconfirmed). Its
	// deposit may have been sent.
	RheaOutcomeUnconfirmed = "unconfirmed"
	// RheaOutcomeDismissed: dismissed by the user while unresolved.
	RheaOutcomeDismissed = "dismissed"
)

// The directions of lending operations (RheaOp.Direction).
const (
	// RheaIntoPool: a supply, or a sweep of unlent money into supply.
	RheaIntoPool = "intoPool"
	// RheaToWallet: a withdrawal, or a sweep of unlent money to a wallet.
	RheaToWallet = "toWallet"
)

// DisplayDirection is the operation's direction. A sweep to a wallet has a
// 1Click leg; a sweep into supply has none.
func (op *RheaOp) DisplayDirection() string {
	if op.Kind == RheaOpSupply || (op.Kind == RheaOpSweep && op.Leg == nil) {
		return RheaIntoPool
	}
	return RheaToWallet
}

// DisplayOutcome is the operation's outcome as the UI shows it, from its
// state and Active.
func (op *RheaOp) DisplayOutcome() string {
	if op.Dismissal != nil {
		return RheaOutcomeDismissed
	}
	if op.Active() {
		return RheaOutcomeActive
	}
	switch op.State {
	case RheaStateSupplied, RheaStateWithdrawn, RheaStateWithdrawnFromAccount:
		return RheaOutcomeDone
	case RheaStatePartial:
		return RheaOutcomePartial
	case RheaStateStranded:
		return RheaOutcomeStranded
	}
	if op.Leg != nil && op.Leg.Unconfirmed {
		return RheaOutcomeUnconfirmed
	}
	return RheaOutcomeFailed
}

// Terminal reports whether the operation's state is final. A withdrawal
// or sweep leg that 1Click refunded is not: the refund still has to be
// attributed. A dismissed operation is terminal whatever its state. A
// terminal state the engine inferred locally (Leg.Inferred) can still be
// superseded; see Active.
func (op *RheaOp) Terminal() bool {
	if op.Dismissal != nil {
		return true
	}
	if op.Kind != RheaOpSupply && op.State == intents.StatusRefunded {
		return false
	}
	return rheaTerminalStates[op.State]
}

// Active reports whether the operation needs polling: every non-terminal
// operation, plus a terminal one whose 1Click leg state was inferred
// locally (a deadline timeout) rather than reported by the service. The
// service can still settle or refund such a leg, so the operation stays
// in the active set until a service-reported status supersedes the
// inference or the engine retires it (RetireInference).
func (op *RheaOp) Active() bool {
	if op.Dismissal != nil {
		return false
	}
	return !op.Terminal() || (op.Leg != nil && op.Leg.Inferred)
}

// RheaUnresolvedStates are the states an operation can be dismissed from:
// active states in which final evidence can still leave the outcome
// unsettled. NONCE_CONSUMED_UNATTRIBUTED is not one: an exec at the nonce
// that is neither the operation's nor a provably different business may be
// the operation's business re-encoded, so that state never rests on final
// evidence.
var RheaUnresolvedStates = map[string]bool{
	RheaStateDeliveryUnresolved: true,
	RheaStateExecuted:           true,
	intents.StatusRefunded:      true,
}

// RetireInference makes a locally inferred terminal leg state final,
// dropping the operation from the active set on its next store. The engine
// calls it once the service-correction window has closed with no
// superseding status.
func (op *RheaOp) RetireInference() {
	if op.Leg != nil {
		op.Leg.Inferred = false
		op.Leg.InferredFrom = ""
	}
}

const rheaRecordVersion = 0

// MarshalBinary encodes the stored record: version(1) || JSON.
func (op *RheaOp) MarshalBinary() ([]byte, error) {
	b, err := json.Marshal(op)
	if err != nil {
		return nil, fmt.Errorf("error encoding rhea op: %w", err)
	}
	return append([]byte{rheaRecordVersion}, b...), nil
}

func decodeRheaRecord(b []byte, v any) error {
	if len(b) < 1 {
		return errors.New("empty rhea record")
	}
	if ver := b[0]; ver != rheaRecordVersion {
		return fmt.Errorf("unknown rhea record version %d", ver)
	}
	return json.Unmarshal(b[1:], v)
}

func rheaOpV(vI kvstore.KV) (*RheaOp, error) {
	op, ok := vI.(*RheaOp)
	if !ok {
		return nil, fmt.Errorf("expected *RheaOp value, got %T", vI)
	}
	return op, nil
}

func rheaStampIndexFunc(_, vI kvstore.KV) ([]byte, error) {
	op, err := rheaOpV(vI)
	if err != nil {
		return nil, err
	}
	return uint64Bytes(uint64(op.CreatedAt.UnixMilli())), nil
}

func rheaActiveIndexFunc(_, vI kvstore.KV) ([]byte, error) {
	op, err := rheaOpV(vI)
	if err != nil {
		return nil, err
	}
	if !op.Active() {
		return nil, kvstore.ErrNotIndexed
	}
	return uint64Bytes(uint64(op.CreatedAt.UnixMilli())), nil
}

// StoreRheaOp stores the operation under its ID, stamping UpdatedAt and
// replacing any existing record, and advances the lending revision.
// CreatedAt orders the listing and must not change across re-stores.
func (d *kvDB) StoreRheaOp(op *RheaOp) error {
	if op.ID == "" {
		return errors.New("no operation ID")
	}
	op.UpdatedAt = time.Now()
	stored := *op
	stored.RetryAt = nil
	stored.NeedsAttention = false
	stored.CanDismiss = false
	stored.ReturnedTo = nil
	stored.Outcome = ""
	stored.WalletAtoms = ""
	stored.InterestToken = ""
	stored.Direction = ""
	d.rheaMtx.Lock()
	defer d.rheaMtx.Unlock()
	if err := d.bumpRheaRevision(); err != nil {
		return err
	}
	return d.rheaOps.Set([]byte(op.ID), &stored, kvstore.WithReplace())
}

// RheaOp fetches an operation by ID. It is ErrRheaOpNotFound if no record
// exists.
func (d *kvDB) RheaOp(id string) (*RheaOp, error) {
	b, err := d.rheaOps.Get([]byte(id))
	if err != nil {
		if errors.Is(err, kvstore.ErrKeyNotFound) {
			return nil, ErrRheaOpNotFound
		}
		return nil, err
	}
	op := new(RheaOp)
	if err := decodeRheaRecord(b, op); err != nil {
		return nil, fmt.Errorf("error decoding rhea op: %w", err)
	}
	return op, nil
}

func readRheaIndex(idx kvstore.StoreIndex, reverse bool) ([]*RheaOp, error) {
	var opts []kvstore.IterationOption
	if reverse {
		opts = append(opts, kvstore.WithReverse())
	}
	var ops []*RheaOp
	err := idx.Iterate(nil, func(it kvstore.StoreIter) error {
		return it.V(func(v []byte) error {
			op := new(RheaOp)
			if err := decodeRheaRecord(v, op); err != nil {
				return fmt.Errorf("error decoding rhea op: %w", err)
			}
			ops = append(ops, op)
			return nil
		})
	}, opts...)
	return ops, err
}

// RheaOps returns every operation, newest first.
func (d *kvDB) RheaOps() ([]*RheaOp, error) {
	return readRheaIndex(d.rheaStampIdx, true)
}

// ActiveRheaOps returns the operations that need polling (see
// RheaOp.Active), oldest first.
func (d *kvDB) ActiveRheaOps() ([]*RheaOp, error) {
	return readRheaIndex(d.rheaActiveIdx, false)
}

// RheaGap is a nonce gap as a refresh first read it: the MCA's nonce and
// the final block it was read at.
type RheaGap struct {
	Nonce  uint64    `json:"nonce"`
	Height uint64    `json:"height"`
	Time   time.Time `json:"time"`
}

// RheaAccount is what this installation knows about an identity's MCA on
// one account manager.
type RheaAccount struct {
	AccountManager    string `json:"accountManager"`
	Identity          string `json:"identity"`
	DerivationVersion uint32 `json:"derivationVersion"`
	MCA               string `json:"mca"`
	// FirstSeenHeight, FirstSeenHash, and FirstSeenTime name the final
	// block at which this installation first saw the MCA bound to the
	// identity, whether it discovered or created it. The time is the block
	// timestamp, never the local clock.
	FirstSeenHeight uint64    `json:"firstSeenHeight"`
	FirstSeenHash   string    `json:"firstSeenHash"`
	FirstSeenTime   time.Time `json:"firstSeenTime"`
	// VerifiedBelow is the nonce checkpoint: every business the MCA admitted
	// with a nonce below it has been found as an exec on the MCA whose
	// receipt tree was final and fully reported, or, below AssumedBelow,
	// is taken as complete without its exec. Zero means nothing is
	// verified, which is also the state of an MCA that has never admitted a
	// business. A lost database restarts the walk from zero.
	VerifiedBelow uint64 `json:"verifiedBelow"`
	// AssumedBelow and AssumedHeight record the last gap assumption: the
	// businesses admitted with a nonce below AssumedBelow, the nonce read at
	// the final block AssumedHeight once it had held still through the
	// signature window since its gap was seen (GapSince), are taken as
	// complete without finding their execs. AssumedHeight zero means no
	// assumption was taken.
	AssumedBelow  uint64 `json:"assumedBelow,omitempty"`
	AssumedHeight uint64 `json:"assumedHeight,omitempty"`
	// GapSince is the gap being waited on, nil when there is none: nonces
	// below the account's nonce that the walk has not verified, with no
	// business of this installation that may still be admitted. A restore
	// sees one at first sight, and another installation's request makes
	// one later. It moves to every refresh that reads a different nonce.
	GapSince *RheaGap `json:"gapSince,omitempty"`
	// ForeignExecs are execs on the MCA, found by the nonce walk, whose
	// business was signed by this identity but matches no operation this
	// installation recorded: another installation on the same seed, or a
	// restored database. The most recent RheaMaxForeignExecs are kept.
	ForeignExecs []RheaForeignExec `json:"foreignExecs,omitempty"`
	// LastLookup is the local time of the last discovery that confirmed the
	// binding.
	LastLookup time.Time `json:"lastLookup"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// RheaMaxForeignExecs bounds RheaAccount.ForeignExecs.
const RheaMaxForeignExecs = 16

// RheaForeignExec is an exec of a business this identity signed that no
// local operation recorded.
type RheaForeignExec struct {
	Nonce  uint64 `json:"nonce"`
	TxHash string `json:"txHash"`
}

// MarshalBinary encodes the stored record: version(1) || JSON.
func (a *RheaAccount) MarshalBinary() ([]byte, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("error encoding rhea account: %w", err)
	}
	return append([]byte{rheaRecordVersion}, b...), nil
}

// rheaAccountKey keys an account record by account manager, derivation
// version, and identity.
func rheaAccountKey(am string, version uint32, identity string) []byte {
	return []byte(am + "/" + strconv.FormatUint(uint64(version), 10) + "/" + identity)
}

// StoreRheaAccount stores the account record, stamping UpdatedAt and
// replacing any existing record for the same account manager, derivation
// version, and identity.
func (d *kvDB) StoreRheaAccount(a *RheaAccount) error {
	if a.AccountManager == "" || a.Identity == "" || a.MCA == "" {
		return errors.New("account record lacks an account manager, identity, or MCA")
	}
	a.UpdatedAt = time.Now()
	d.rheaMtx.Lock()
	defer d.rheaMtx.Unlock()
	if err := d.bumpRheaRevision(); err != nil {
		return err
	}
	return d.rheaAccounts.Set(rheaAccountKey(a.AccountManager, a.DerivationVersion, a.Identity), a, kvstore.WithReplace())
}

// rheaAccountsAll returns every stored account record.
func (d *kvDB) rheaAccountsAll() ([]*RheaAccount, error) {
	var out []*RheaAccount
	err := d.rheaAccounts.Iterate(nil, func(it kvstore.StoreIter) error {
		return it.V(func(v []byte) error {
			a := new(RheaAccount)
			if err := decodeRheaRecord(v, a); err != nil {
				return fmt.Errorf("error decoding rhea account: %w", err)
			}
			out = append(out, a)
			return nil
		})
	})
	return out, err
}

// RheaAccount fetches the account record for an account manager,
// derivation version, and identity. It is ErrRheaAccountNotFound if none
// is stored.
func (d *kvDB) RheaAccount(am string, version uint32, identity string) (*RheaAccount, error) {
	b, err := d.rheaAccounts.Get(rheaAccountKey(am, version, identity))
	if err != nil {
		if errors.Is(err, kvstore.ErrKeyNotFound) {
			return nil, ErrRheaAccountNotFound
		}
		return nil, err
	}
	a := new(RheaAccount)
	if err := decodeRheaRecord(b, a); err != nil {
		return nil, fmt.Errorf("error decoding rhea account: %w", err)
	}
	return a, nil
}

// ErrRheaAccountNotFound is returned by RheaAccount when no record is
// stored.
var ErrRheaAccountNotFound = util.ErrorKind("rhea account not found")
