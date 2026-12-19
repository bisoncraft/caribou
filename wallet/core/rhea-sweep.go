// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA lending sweep: a signed business that moves an MCA's plain token
// balance back into supply or out to a wallet through 1Click, paying the
// relayer with a native NEAR GasPayment from the MCA's own NEAR balance.
// The balance swept is whatever the MCA holds at a final block: part of it
// may be attributed to earlier operations (STRANDED, PARTIAL, EXEC_FAILED
// records), and the rest is recovered balance owned by virtue of the MCA's
// binding to the identity, origin unknown. Sweeps share the withdrawal's
// submission, exec attribution, and 1Click leg machinery (rhea-withdraw.go).

package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// rheaGasFiatTicker is the ticker of the sweep relayer fee's token, NEAR.
const rheaGasFiatTicker = "NEAR"

// storageAmountPerByteYocto is NEAR's storage staking price in yoctoNEAR
// per byte; an account's NEAR balance below storage_usage at this price is
// locked.
var storageAmountPerByteYocto = new(big.Int).Exp(big.NewInt(10), big.NewInt(19), nil)

// unlockedNEAR returns an account's NEAR balance less the part locked for
// storage, in yoctoNEAR, from an account view read at the block it names.
func unlockedNEAR(v *nearrpc.AccountView) (*big.Int, error) {
	bal, err := parseTokenAmount(v.Amount)
	if err != nil {
		return nil, fmt.Errorf("bad account balance: %w", err)
	}
	locked := new(big.Int).Mul(new(big.Int).SetUint64(v.StorageUsage), storageAmountPerByteYocto)
	bal.Sub(bal, locked)
	if bal.Sign() < 0 {
		bal.SetInt64(0)
	}
	return bal, nil
}

// readUnlockedNEAR reads an MCA's unlocked NEAR at block B.
func (e *rheaEngine) readUnlockedNEAR(ctx context.Context, mca, B string) (*big.Int, error) {
	v, err := e.chain.ViewAccount(ctx, mca, B)
	if err != nil {
		return nil, err
	}
	if v.BlockHash != B {
		return nil, fmt.Errorf("account %s read at block %s, requested %s", mca, v.BlockHash, B)
	}
	return unlockedNEAR(v)
}

// rheaFundNEAR is the refusal for an MCA whose own NEAR cannot pay what a
// business attaches, with the NEAR missing and the account to send it to.
func rheaFundNEAR(mca string, have, need *big.Int) error {
	missing := new(big.Int).Sub(need, have)
	return withRheaDetails(newError(rheaFundNEARErr, "the lending account needs %s more NEAR for the fees", formatYoctoNEAR(missing)),
		&RheaErrorDetails{NEARMissing: missing.String(), Account: mca})
}

// rheaNotAdmitted is the refusal for a withdrawal or sweep while the
// admission gate is closed: busy while an earlier business may still be
// admitted, and not admitted otherwise, with the gate's codes.
func rheaNotAdmitted(adm *RheaAdmission) error {
	codes := append([]string(nil), adm.Codes...)
	if slices.Contains(codes, RheaAdmitPending) {
		return withRheaDetails(newError(rheaBusyErr, "another transfer from the lending account is still under way"),
			&RheaErrorDetails{Admission: codes})
	}
	return withRheaDetails(newError(rheaNotAdmittedErr, "taking money out isn't possible right now"), &RheaErrorDetails{Admission: codes})
}

// rheaUnavailable is the refusal for a withdrawal, sweep or supply that
// isn't possible now for reason (RheaFeeAboveCap and the rest).
func rheaUnavailable(reason, format string, args ...any) error {
	return withRheaDetails(newError(rheaUnavailableErr, format, args...), &RheaErrorDetails{Reason: reason})
}

// rheaLeastAmount is the least amount of a withdrawal or sweep whose
// relayer fee is worth feeInToken of the market token: the largest of 50
// times the fee, one base unit and the swap service's minimum, swapMin
// (nil when unknown), with the fee added where the amount includes it (a
// withdrawal's amount leaving the lent balance). The fee is then no more
// than 2% of what is moved. by is what set it (RheaLeastByFee,
// RheaLeastBySwap), or empty for one base unit.
func rheaLeastAmount(feeInToken *big.Int, feeIncluded bool, swapMin *big.Int) (least *big.Int, by string) {
	least = new(big.Int).Mul(feeInToken, big.NewInt(50))
	by = RheaLeastByFee
	if least.Sign() < 1 {
		least.SetInt64(1)
		by = ""
	}
	if swapMin != nil && swapMin.Cmp(least) > 0 {
		least.Set(swapMin)
		by = RheaLeastBySwap
	}
	if feeIncluded {
		least.Add(least, feeInToken)
	}
	return least, by
}

// rheaCheckLeast refuses amount below least. A least amount above most,
// the most that can be taken out now, is refused for any amount with
// reason (RheaLeastAboveBalance or RheaLeastAbovePool), since asking for
// more can't help.
func rheaCheckLeast(amount, least *big.Int, by string, most *big.Int, reason string) error {
	if least.Cmp(most) > 0 {
		return withRheaDetails(newError(rheaUnavailableErr, "only %s can be taken out now, less than the least amount of %s", most, least),
			&RheaErrorDetails{Reason: reason, LeastAmount: least.String(), MaxAmount: most.String(), LeastBy: by})
	}
	if amount != nil && amount.Cmp(least) < 0 {
		return withRheaDetails(newError(rheaAmountTooSmallErr, "the least amount is %s", least),
			&RheaErrorDetails{LeastAmount: least.String(), LeastBy: by})
	}
	return nil
}

// rheaCheckPayout refuses a quote whose least delivery isn't above zero
// and at most its expected delivery, or whose expected delivery a
// JavaScript number can't hold. It is checked before anything asks for
// NEAR or issues an approval.
func rheaCheckPayout(atomsOut, minAtomsOut uint64) error {
	if minAtomsOut == 0 || minAtomsOut > atomsOut {
		return rheaUnavailable(RheaQuoteUnusable, "the swap quote's least delivery %d is not above zero and at most its expected delivery %d", minAtomsOut, atomsOut)
	}
	if atomsOut > maxSafeJSInt {
		return rheaUnavailable(RheaQuoteUnusable, "the swap quote's delivery %d is too large", atomsOut)
	}
	return nil
}

// rheaSwapMinimum reads the swap service's minimum from a quote error, or
// nil.
func rheaSwapMinimum(err error) *big.Int {
	s, ok := intents.QuoteMinimum(err)
	if !ok {
		return nil
	}
	min, ok := new(big.Int).SetString(s, 10)
	if !ok || min.Sign() <= 0 {
		return nil
	}
	return min
}

// formatYoctoNEAR formats a yoctoNEAR amount in NEAR, trimming trailing
// zeros.
func formatYoctoNEAR(y *big.Int) string {
	s := new(big.Rat).SetFrac(y, yoctoPerNEARBig).FloatString(24)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// RheaSweepPreview is a preview of a sweep. Token amounts are market-token
// base units; NEAR amounts are yoctoNEAR.
type RheaSweepPreview struct {
	TokenID  string `json:"tokenID"`
	Symbol   string `json:"symbol"`
	Decimals uint8  `json:"decimals"`
	// ToSupply is set for a sweep back into supply; otherwise DestAssetID
	// is the wallet asset 1Click pays, sent even when it is 0 (Bitcoin).
	ToSupply    bool    `json:"toSupply"`
	DestAssetID *uint32 `json:"destAssetID"`
	// Balance is the MCA's plain balance of the token. Attributed is the
	// part earlier operations recorded as left in the account; the rest is
	// recovered balance of unknown origin.
	Balance    string `json:"balance"`
	Attributed string `json:"attributed"`
	Recovered  string `json:"recovered"`
	Amount     string `json:"amount"`
	// Fee is the relayer's GasPayment in yoctoNEAR from the MCA's NEAR
	// balance; FeeCap the most Caribou signs, 2 USD at the NEAR price
	// FeeCapSource names (RheaFeeCapFiatRate, or RheaFeeCapCatalog for the
	// catalog's wNEAR price); FeeInToken the fee valued in the token for
	// the 2 % cap; and NEARAvailable the MCA's unlocked NEAR.
	Fee           string `json:"fee"`
	FeeCap        string `json:"feeCap"`
	FeeCapSource  string `json:"feeCapSource"`
	FeeInToken    string `json:"feeInToken"`
	NEARAvailable string `json:"nearAvailable"`
	// FeeUSD is Fee at the NEAR price FeeCapSource names.
	FeeUSD string `json:"feeUSD,omitempty"`
	// AmountInUSD and AmountOutUSD are the quote's own dollar values of
	// what goes into the swap and what comes out, and CaribouFee is
	// Caribou's part of the swap in token base units, for a sweep to a
	// wallet.
	AmountInUSD  string      `json:"amountInUSD,omitempty"`
	AmountOutUSD string      `json:"amountOutUSD,omitempty"`
	CaribouFee   *RheaAppFee `json:"caribouFee,omitempty"`
	AtomsOut     uint64      `json:"atomsOut,omitempty"`
	MinAtomsOut  uint64      `json:"minAtomsOut,omitempty"`
	TimeEstimate int64       `json:"timeEstimate,omitempty"`
	Block        RheaBlock   `json:"block"`
	// PreviewID is the approval execute takes (see rhea-approval.go): the
	// Amount, at most Fee, and at least MinAtomsOut. RheaRecentOps are the
	// operations under way or just ended.
	PreviewID string `json:"previewID"`
	RheaRecentOps
}

type rheaSweepPlan struct {
	eng          *rheaEngine
	ieng         *intentsEngine
	market       *rhea.Market
	block        *nearrpc.BlockHeader
	identity     rheaIdentity
	mca          string
	nonce        uint64
	decimals     uint8
	balance      *big.Int
	attributed   *big.Int
	amount       *big.Int
	fee          *big.Int
	feeCap       *big.Int
	feeCapSource string
	feeCapPrice  float64 // USD per NEAR, from feeCapSource
	feeInToken   *big.Int
	nearValue    *big.Int
	nearAvail    *big.Int
	toSupply     bool
	destAssetID  uint32
	wallet       *xcWallet
	dest         *intents.Token
	req          *intents.QuoteRequest
	resp         *intents.QuoteResponse
	atomsOut     uint64
	minAtomsOut  uint64
	params       *rhea.SweepParams
	business     *rhea.Business
}

// supplyDelivering refuses a sweep of a token in mca, the MCA bound to
// identity under the account manager am, while a supply of the token to it
// is delivered but not yet attributed: the delivery can still change the
// MCA's balance of the token. ops is every stored operation; only active
// supplies block. A creation supply that can no longer create an account
// (RheaOp.NoAccountProof) cannot reach this MCA, and neither can an
// overridden one whose effects are settled (overriddenCreationSettled).
func supplyDelivering(ops []*RheaOp, mca, identity, am, tokenID string) error {
	for _, op := range ops {
		if !op.Active() || op.Kind != db.RheaOpSupply || op.TokenID != tokenID || !supplyAttributing(op) {
			continue
		}
		if op.MCA != mca && (op.MCA != "" || op.NoAccountProof != nil || overriddenCreationSettled(ops, op, mca, identity, am)) {
			continue
		}
		return rheaUnavailable(RheaSupplyArriving, "supply %s of this token is still being delivered", op.ID)
	}
	return nil
}

// overriddenCreationSettled reports whether a creation supply with no MCA,
// whose creation guard the user released (RheaOverrideCreationGuard), can
// no longer change the balance of mca. A binding of the identity alone
// does not show that: the overridden delivery may itself have created mca,
// with its receipts still running. It is settled when either:
//
//   - another creation supply of the same identity, derivation version
//     and account manager is credited with creating mca (its attribution
//     final, SUPPLIED, PARTIAL or STRANDED, naming mca), so a late delivery
//     of the overridden supply is refused "Already bound" by the account
//     manager and refunded to the verifier; or
//   - the supply's own evidence is final (RheaOp.EvidenceFinal) and rests
//     on trees read final: its union is within the bound, complete
//     (RheaLeg.ListedComplete), and holds no transaction excluded as
//     unknown on every endpoint (RheaLeg.UnknownNearTxs), so every
//     transaction 1Click listed for it was read final and none of its
//     receipts can still run. An exclusion is a point-in-time observation
//     under a policy, not a final tree: a delivery landing under that hash
//     later could still create mca.
func overriddenCreationSettled(ops []*RheaOp, op *RheaOp, mca, identity, am string) bool {
	if !op.Creation || op.Override == nil || op.Override.Kind != db.RheaOverrideCreationGuard {
		return false
	}
	if op.EvidenceFinal && op.Leg != nil && op.Leg.ListedComplete && len(op.Leg.UnknownNearTxs) == 0 &&
		len(op.Leg.ListedNearTxHashes) <= rheaMaxReportedHashes {
		return true
	}
	if op.Identity != identity || op.AccountManager != am {
		return false
	}
	for _, o := range ops {
		if o.ID == op.ID || o.Kind != db.RheaOpSupply || !o.Creation || o.Leg == nil || o.Leg.CreditedTx == "" {
			continue
		}
		if o.Identity != identity || o.AccountManager != am || o.DerivationVersion != op.DerivationVersion || o.MCA != mca {
			continue
		}
		switch o.State {
		case db.RheaStateSupplied, db.RheaStatePartial, db.RheaStateStranded:
			return true
		}
	}
	return false
}

// planSweep resolves a sweep of amount (token base units, empty for the
// whole plain balance) of a token in the MCA, back into supply when dest is
// nil, otherwise to the wallet asset.
func (c *Core) planSweep(ctx context.Context, tokenID string, dest *uint32, amount string, dry bool) (*rheaSweepPlan, error) {
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	if eng.submitter == nil {
		return nil, errors.New("the RHEA relayer is not available")
	}
	ieng, err := eng.oneClick()
	if err != nil {
		return nil, err
	}
	p := &rheaSweepPlan{eng: eng, ieng: ieng, toSupply: dest == nil}
	if dest != nil {
		p.destAssetID = *dest
	}
	if p.market = eng.dep.Market(tokenID); p.market == nil {
		return nil, fmt.Errorf("%s is not a supported lending market", tokenID)
	}
	ids := eng.identities()
	if len(ids) == 0 {
		return nil, errors.New("log in to sweep")
	}
	eng.viewed.Store(true)
	if p.block, err = eng.chain.FinalBlock(ctx); err != nil {
		return nil, fmt.Errorf("error reading the final block: %w", err)
	}
	B := p.block.Hash
	disc := eng.discover(ctx, ids, B)
	if disc.Status != RheaFound {
		return nil, fmt.Errorf("lending account discovery is %s", disc.Status)
	}
	p.mca = disc.found.MCA
	p.identity = rheaIdentity{Version: rhea.DerivationVersion(disc.found.Version), Identity: rhea.Identity(disc.found.Identity)}

	active, err := eng.db.ActiveRheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	acct, err := eng.recordAccount(disc.found, p.block)
	if err != nil {
		return nil, fmt.Errorf("error recording the lending account: %w", err)
	}
	if p.nonce, _, err = eng.reader.Nonce(ctx, p.mca, B); err != nil {
		return nil, err
	}
	admIn, err := eng.admissionInput(disc.Status, p.mca, acct, p.nonce, p.block.Timestamp, active)
	if err != nil {
		return nil, err
	}
	adm := rheaAdmission(admIn)
	if !adm.Open {
		if adm.RecoveryUnresolved {
			eng.poke()
		}
		eng.log.Infof("Sweep not admitted now: %s", strings.Join(adm.Reasons, "; "))
		return nil, rheaNotAdmitted(adm)
	}
	if p.toSupply {
		// A sweep into supply is a deposit from the account's own balance:
		// the position is read first, as a withdrawal's is.
		eng.takeReadings(ctx, acct, rheaBlock(p.block), p.nonce, tokenID)
	}
	all, err := eng.db.RheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	if err := supplyDelivering(all, p.mca, string(p.identity.Identity), eng.dep.AccountManager, tokenID); err != nil {
		return nil, err
	}

	md, _, err := eng.reader.FTMetadata(ctx, tokenID, B)
	if err != nil {
		return nil, err
	}
	p.decimals = md.Decimals
	var balAt rhea.At
	if p.balance, balAt, err = eng.reader.FTBalance(ctx, tokenID, p.mca, B); err != nil {
		return nil, err
	}
	if all, err = eng.db.RheaOps(); err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	// The ledger is replayed through the block the balance was read at,
	// inclusive, so a movement after it never counts against it.
	p.attributed, _ = attributedStranded(all, p.mca, tokenID, &balAt.Height)
	// A debit outside the wallet's view (a transfer from the MCA no
	// attributed operation reports) is not in the ledger, so the replayed
	// figure can exceed what the account holds; it never counts as more
	// than the balance read.
	if p.attributed.Cmp(p.balance) > 0 {
		p.attributed = new(big.Int).Set(p.balance)
	}
	if amount == "" {
		p.amount = new(big.Int).Set(p.balance)
	} else if p.amount, err = parseTokenAmount(amount); err != nil {
		return nil, err
	}
	if p.amount.Sign() <= 0 {
		return nil, fmt.Errorf("the account holds no %s to sweep", p.market.Symbol)
	}
	if p.amount.Cmp(p.balance) > 0 {
		if !dry {
			return nil, newError(rheaPreviewAgainErr, "the account holds only %s; preview again", p.balance)
		}
		return nil, fmt.Errorf("the account holds only %s", p.balance)
	}
	if p.toSupply {
		asset, _, err := eng.reader.Asset(ctx, tokenID, B)
		if err != nil {
			return nil, err
		}
		if !asset.Config.CanDeposit {
			return nil, rheaUnavailable(RheaPoolClosed, "the %s market is not accepting deposits", p.market.Symbol)
		}
		if err := eng.depositsOpen(ctx, B); err != nil {
			if errors.Is(err, errRheaDepositsClosed) {
				return nil, rheaUnavailable(RheaPoolClosed, "%v", err)
			}
			return nil, err
		}
		if h := asset.SupplyHeadroom(); h != nil && rhea.ToInternal(p.amount, asset.Config.ExtraDecimals).Cmp(h) > 0 {
			return nil, rheaUnavailable(RheaPoolFull, "the %s market's supply limit has no room for %s", p.market.Symbol, p.amount)
		}
		pos, _, err := eng.reader.AccountPositions(ctx, p.mca, B)
		if err != nil {
			return nil, err
		}
		if pos == nil {
			return nil, errors.New("the account is not registered with Burrow")
		}
	}

	// The relayer fee is a native NEAR GasPayment from the MCA's own NEAR:
	// the relayer's NEAR fee plus 0.00125 NEAR per storage deposit in the
	// business (the deposit address's registration on a sweep out, none on
	// a sweep into supply). The MCA must also cover the business's
	// attached deposits from its unlocked NEAR, without counting the
	// deposit the relayer attaches to exec, which the signature does not
	// bind.
	storage, deposits := 0, big.NewInt(1) // ft_transfer_call's one yocto
	if !p.toSupply {
		storage = 1
		deposits.SetString(rhea.StorageDeposit, 10)
		deposits.Add(deposits, big.NewInt(1)) // registration + ft_transfer
	}
	cfg, err := eng.submitter.Config(ctx)
	if err != nil {
		return nil, fmt.Errorf("relayer configuration: %w", err)
	}
	if cfg.CollectFeeAccountID != eng.dep.Relayer {
		return nil, fmt.Errorf("the relayer collects fees to %q, not %s", cfg.CollectFeeAccountID, eng.dep.Relayer)
	}
	gasFee := cfg.GasFee[rhea.GasTokenNEAR]
	if gasFee == nil {
		return nil, errors.New("the relayer publishes no NEAR fee")
	}
	if p.fee, err = rhea.RelayerFee(gasFee, yoctoPerNEARBig, storage); err != nil {
		return nil, err
	}
	// The account's NEAR is checked last in a preview, so that an amount
	// that can't be moved is never answered with a request for NEAR, and
	// before the binding quote in an execute.
	checkNEAR := func() error {
		if p.nearAvail, err = eng.readUnlockedNEAR(ctx, p.mca, B); err != nil {
			return err
		}
		if need := new(big.Int).Add(p.fee, deposits); p.nearAvail.Cmp(need) < 0 {
			return rheaFundNEAR(p.mca, p.nearAvail, need)
		}
		return nil
	}

	// The catalog is read when the cap needs its wNEAR price or a sweep out
	// needs a quote, at most once.
	var cat *intents.Catalog
	catalog := func() (*intents.Catalog, error) {
		if cat == nil {
			fetched, err := ieng.freshCatalog(ctx)
			if err != nil {
				return nil, fmt.Errorf("the 1Click catalog is unavailable: %w", err)
			}
			cat = fetched
		}
		return cat, nil
	}
	nearPrice, source, err := eng.feeCapPrice(rheaGasFiatTicker, "NEAR", func() (float64, error) {
		ct, err := catalog()
		if err != nil {
			return 0, err
		}
		return catalogPrice(ct, ct.ByAssetID("nep141:"+eng.dep.WrappedNEAR), "wNEAR")
	})
	if err != nil {
		return nil, err
	}
	if p.feeCap, err = rheaFeeCap(nearPrice, 24); err != nil {
		return nil, err
	}
	p.feeCapSource, p.feeCapPrice = source, nearPrice
	if p.fee.Cmp(p.feeCap) > 0 {
		return nil, rheaUnavailable(RheaFeeAboveCap, "the relayer fee of %s yoctoNEAR exceeds the 2 USD cap", p.fee)
	}
	if tokenID == eng.dep.WrappedNEAR {
		p.feeInToken = new(big.Int).Set(p.fee)
	} else {
		if p.nearValue, _, err = eng.reader.NearValue(ctx, tokenID, B); err != nil {
			return nil, err
		}
		p.feeInToken = ceilDivBig(new(big.Int).Mul(p.fee, p.nearValue), yoctoPerNEARBig)
	}
	// The fee comes from the account's NEAR, not from the amount.
	least, by := rheaLeastAmount(p.feeInToken, false, nil)
	if err := rheaCheckLeast(p.amount, least, by, p.balance, RheaLeastAboveBalance); err != nil {
		eng.log.Infof("Sweep of %s refused: %v (relayer fee worth %s)", p.amount, err, p.feeInToken)
		return nil, err
	}

	var depositAddress string
	nearChecked := false
	if !p.toSupply {
		cat, err := catalog()
		if err != nil {
			return nil, err
		}
		mtok := cat.ByAssetID(p.market.OneClickAssetID)
		if mtok == nil {
			return nil, rheaUnavailable(RheaNoRoute, "the %s market token is not in the swap catalog", p.market.Symbol)
		}
		var found bool
		if p.wallet, found = c.wallet(p.destAssetID); !found {
			return nil, newError(missingWalletErr, "no wallet found for %s", unbip(p.destAssetID))
		}
		if p.dest = resolveIntentsAsset(cat, p.destAssetID); p.dest == nil {
			return nil, rheaUnavailable(RheaNoRoute, "%s is not supported for cross-chain swaps", unbip(p.destAssetID))
		}
		recipient, err := intentsWalletAddress(p.wallet, false)
		if err != nil {
			return nil, fmt.Errorf("error getting the recipient address: %w", err)
		}
		p.req = &intents.QuoteRequest{
			Dry:               dry,
			SwapType:          intents.SwapTypeExactInput,
			SlippageTolerance: intentsDefaultSlippageBps,
			OriginAsset:       mtok.AssetID,
			DepositType:       intents.LocationOriginChain,
			DestinationAsset:  p.dest.AssetID,
			Amount:            p.amount.String(),
			RefundTo:          p.mca,
			RefundType:        intents.LocationOriginChain,
			Recipient:         recipient,
			RecipientType:     intents.LocationDestinationChain,
			Deadline:          time.Now().Add(intentsDeadline(rheaNEARChainID)).UTC().Format("2006-01-02T15:04:05.000Z"),
			NoAppFee:          true,
		}
		if !dry {
			if err := checkNEAR(); err != nil {
				return nil, err
			}
			nearChecked = true
		}
		if p.resp, err = ieng.client.Quote(ctx, p.req); err != nil {
			if min := rheaSwapMinimum(err); min != nil {
				least, by := rheaLeastAmount(p.feeInToken, false, min)
				if err := rheaCheckLeast(p.amount, least, by, p.balance, RheaLeastAboveBalance); err != nil {
					return nil, err
				}
			}
			return nil, err
		}
		if err := verifyMarketAsset(cat, p.resp.Request.OriginAsset, p.market); err != nil {
			return nil, fmt.Errorf("quote origin asset: %w", err)
		}
		if err := verifyQuoteAsset(cat, p.resp.Request.DestinationAsset, p.destAssetID); err != nil {
			return nil, fmt.Errorf("quote destination asset: %w", err)
		}
		q := &p.resp.Quote
		in, err := parseTokenAmount(q.AmountIn)
		if err != nil || in.Cmp(p.amount) != 0 {
			return nil, fmt.Errorf("the quote prices %s, not the %s swept", q.AmountIn, p.amount)
		}
		units := &p.wallet.Info().UnitInfo
		if p.atomsOut, err = fromIntentsAmount(q.AmountOut, units, p.dest.Decimals); err != nil {
			return nil, err
		}
		if p.minAtomsOut, err = fromIntentsAmount(q.MinAmountOut, units, p.dest.Decimals); err != nil {
			return nil, err
		}
		if err := rheaCheckPayout(p.atomsOut, p.minAtomsOut); err != nil {
			return nil, err
		}
		if !dry {
			if q.DepositAddress == "" || q.DepositMemo != "" {
				return nil, errors.New("committed quote carries no usable deposit address")
			}
			depositAddress = q.DepositAddress
		}
	}
	if !nearChecked {
		if err := checkNEAR(); err != nil {
			return nil, err
		}
	}
	if dry {
		return p, nil
	}
	p.params = &rhea.SweepParams{
		MCA:            p.mca,
		TokenID:        tokenID,
		Nonce:          p.nonce,
		BlockTime:      p.block.Timestamp,
		Deadline:       rhea.DeadlineFrom(p.block.Timestamp),
		GasToken:       rhea.GasTokenNEAR,
		Fee:            p.fee,
		FeeCap:         p.feeCap,
		NearValue:      p.nearValue,
		Amount:         p.amount,
		DepositAddress: depositAddress,
	}
	if p.business, err = rhea.BuildSweep(eng.dep, p.params); err != nil {
		return nil, err
	}
	return p, nil
}

// RheaSweepPreview previews a sweep of amount (token base units, empty for
// the whole plain balance) of a token in the MCA, back into supply when
// destAssetID is nil, otherwise to that wallet asset.
func (c *Core) RheaSweepPreview(ctx context.Context, tokenID string, destAssetID *uint32, amount string) (*RheaSweepPreview, error) {
	p, err := c.planSweep(ctx, tokenID, destAssetID, amount, true)
	if err != nil {
		return nil, err
	}
	pv := &RheaSweepPreview{
		TokenID:       tokenID,
		Symbol:        p.market.Symbol,
		Decimals:      p.decimals,
		ToSupply:      p.toSupply,
		Balance:       p.balance.String(),
		Attributed:    p.attributed.String(),
		Recovered:     new(big.Int).Sub(p.balance, p.attributed).String(),
		Amount:        p.amount.String(),
		Fee:           p.fee.String(),
		FeeCap:        p.feeCap.String(),
		FeeCapSource:  p.feeCapSource,
		FeeInToken:    p.feeInToken.String(),
		NEARAvailable: p.nearAvail.String(),
		FeeUSD:        rheaUSD(p.fee, 24, p.feeCapPrice),
		Block:         rheaBlock(p.block),
	}
	if !p.toSupply {
		dest := p.destAssetID
		pv.DestAssetID = &dest
	}
	if p.resp != nil {
		q := &p.resp.Quote
		pv.AtomsOut, pv.MinAtomsOut, pv.TimeEstimate = p.atomsOut, p.minAtomsOut, q.TimeEstimate
		pv.AmountInUSD, pv.AmountOutUSD = q.AmountInUsd, q.AmountOutUsd
		pv.CaribouFee = caribouAppFee(p.resp.Request.AppFees, p.amount, q.AmountInUsd)
	}
	if p.atomsOut > maxSafeJSInt {
		return nil, errors.New("amount too large")
	}
	var dest *uint32
	if destAssetID != nil {
		d := *destAssetID
		dest = &d
	}
	direction := db.RheaToWallet
	if p.toSupply {
		direction = db.RheaIntoPool
	}
	id, recent, err := c.approve(p.eng, db.RheaOpSweep, direction, func(ap *rheaApproval) {
		ap.sweep = &rheaSweepArgs{
			tokenID:     tokenID,
			destAssetID: dest,
			amount:      p.amount.String(),
			minAtomsOut: p.minAtomsOut,
			maxFee:      p.fee.String(),
		}
	})
	if err != nil {
		return nil, err
	}
	pv.PreviewID, pv.RheaRecentOps = id, *recent
	return pv, nil
}

// RheaSweepExecute executes the sweep the preview previewID approved (see
// rhea-approval.go for the answers it gives). The app password is always
// required.
func (c *Core) RheaSweepExecute(previewID string, password RheaPassword) (*RheaOp, error) {
	return c.rheaExecute(previewID, db.RheaOpSweep, password, func(_ *rheaEngine, ap *rheaApproval, pw []byte) (*RheaOp, error) {
		return c.rheaSweepExecute(pw, ap, ap.sweep)
	})
}

// rheaSweepExecute signs and submits a sweep of the approved amount, bound
// to the preview: the fee may not exceed maxFee and, for a sweep to a
// wallet, the committed quote must guarantee at least minAtomsOut. An
// error means as for rheaWithdrawExecute, and a refusal for bounds the
// fresh quote or fee moved past carries the code rheaPreviewAgainErr.
func (c *Core) rheaSweepExecute(pw []byte, ap *rheaApproval, a *rheaSweepArgs) (*RheaOp, error) {
	tokenID, destAssetID, amount, minAtomsOut, maxFee := a.tokenID, a.destAssetID, a.amount, a.minAtomsOut, a.maxFee
	if amount == "" {
		return nil, errors.New("no amount to sweep")
	}
	feeBound, err := parseTokenAmount(maxFee)
	if err != nil {
		return nil, errors.New("no previewed fee supplied")
	}
	if destAssetID != nil && minAtomsOut == 0 {
		return nil, errors.New("no previewed minimum output supplied")
	}
	if len(pw) == 0 {
		return nil, errors.New("the app password is required to sign for the lending account")
	}
	crypter, err := c.encryptionKey(pw)
	if err != nil {
		return nil, fmt.Errorf("password error: %w", err)
	}
	defer crypter.Close()

	ctx := c.ctx
	p, err := c.planSweep(ctx, tokenID, destAssetID, amount, false)
	if err != nil {
		return nil, err
	}
	if p.fee.Cmp(feeBound) > 0 {
		return nil, newError(rheaPreviewAgainErr, "the relayer fee rose to %s since the preview; preview again", p.fee)
	}
	if !p.toSupply && p.minAtomsOut < minAtomsOut {
		units := &p.wallet.Info().UnitInfo
		return nil, newError(rheaPreviewAgainErr, "the rate moved: the committed quote guarantees only %s, below the previewed minimum of %s; preview again",
			units.FormatAtoms(p.minAtomsOut), units.FormatAtoms(minAtomsOut))
	}
	eng := p.eng
	opID := hex.EncodeToString(encode.RandomBytes(16))
	eng.log.Infof("Fee cap for %s %s in the %s market: relayer fee %s yoctoNEAR, cap %s yoctoNEAR, priced by %s at %v USD per NEAR",
		db.RheaOpSweep, opID, p.market.Symbol, p.fee, p.feeCap, p.feeCapSource, p.feeCapPrice)
	var req *rhea.SignedRequest
	if err := c.withRheaKey(crypter, p.identity, func(k *rhea.Key) error {
		var err error
		req, err = k.SignSweep(eng.dep, p.business, p.params, eng.now())
		return err
	}); err != nil {
		return nil, err
	}
	reqJSON, err := req.MarshalJSON()
	if err != nil {
		return nil, err
	}
	op := &RheaOp{
		ID:                opID,
		PreviewID:         ap.id,
		Kind:              db.RheaOpSweep,
		State:             db.RheaStateSigned,
		AccountManager:    eng.dep.AccountManager,
		MCA:               p.mca,
		Identity:          string(p.identity.Identity),
		DerivationVersion: uint32(p.identity.Version),
		TokenID:           tokenID,
		Amount:            p.amount.String(),
		Fee:               p.fee.String(),
		TokenDecimals:     &p.decimals,
		GasToken:          rhea.GasTokenNEAR,
		Relayer: &db.RheaRelayerLeg{
			SignedRequest: reqJSON,
			Nonce:         p.nonce,
			Deadline:      p.params.Deadline,
		},
		CreatedAt: time.Now(),
	}
	if !p.toSupply {
		envelope, err := p.resp.Envelope()
		if err != nil {
			return nil, fmt.Errorf("error persisting quote envelope: %w", err)
		}
		q := &p.resp.Quote
		legDeadline, err := time.Parse(time.RFC3339, q.Deadline)
		if err != nil {
			legDeadline = time.Now().Add(intentsDeadline(rheaNEARChainID))
		}
		op.WalletAssetID = p.destAssetID
		op.ServiceDecimals = decimalsOf(p.dest.Decimals)
		op.Leg = &db.RheaLeg{
			DepositAddress: q.DepositAddress,
			OriginAsset:    p.req.OriginAsset,
			DestAsset:      p.dest.AssetID,
			AmountIn:       q.AmountIn,
			AmountOut:      q.AmountOut,
			MinAmountOut:   q.MinAmountOut,
			Recipient:      p.req.Recipient,
			RefundTo:       p.mca,
			Deadline:       legDeadline,
			QuoteEnvelope:  envelope,
			Status:         IntentsStateQuoted,
		}
		op.USDOut = parseUSD(q.AmountOutUsd)
	}
	eng.opMtx.Lock()
	if err := eng.claimApproval(ap); err != nil {
		eng.opMtx.Unlock()
		return nil, err
	}
	if err := eng.checkPendingBusiness(p.mca, p.nonce); err != nil {
		eng.opMtx.Unlock()
		return nil, err
	}
	all, err := eng.db.RheaOps()
	if err == nil {
		err = supplyDelivering(all, p.mca, string(p.identity.Identity), eng.dep.AccountManager, tokenID)
	}
	if err != nil {
		eng.opMtx.Unlock()
		return nil, err
	}
	// Claimed before the SIGNED operation is visible to the poller; see
	// RheaWithdrawExecute.
	eng.claimSubmit(op.ID, true)
	if err := eng.storeNewOp(op); err != nil {
		eng.opMtx.Unlock()
		eng.abandonSubmit(op.ID)
		return nil, fmt.Errorf("error persisting lending operation: %w", err)
	}
	eng.opMtx.Unlock()
	target := "supply"
	if !p.toSupply {
		target = strings.ToUpper(unbip(p.destAssetID))
	}
	eng.log.Infof("Signed sweep %s: %s %s to %s (fee %s yoctoNEAR, nonce %d)", op.ID, p.amount, p.market.Symbol, target, p.fee, p.nonce)
	op = eng.submit(ctx, op, req)
	c.notify(newRheaOpNote(op, "Sweep submitted",
		fmt.Sprintf("Moving %s %s from the lending account to %s.", p.amount, p.market.Symbol, target), db.Poke))
	eng.pokeOps()
	return op, nil
}

// sweepResolving reports whether a sweep still awaits its exec's outcome:
// submission not yet resolved, or an attributed exec whose evidence did not
// yet settle the outcome (EXECUTED).
func sweepResolving(op *RheaOp) bool {
	return resolvingSubmission(op) || (op.Kind == db.RheaOpSweep && op.State == db.RheaStateExecuted)
}

// reattributeSweep retries a sweep whose attributed exec left the outcome
// unresolved, with backoff.
func (e *rheaEngine) reattributeSweep(ctx context.Context, op *RheaOp) error {
	if !e.attributionDue(op.ID) {
		return nil
	}
	sr, err := rhea.ParseSignedRequest(op.Relayer.SignedRequest)
	if err != nil {
		return fmt.Errorf("persisted signed request: %w", err)
	}
	var x *rheaOurExec
	scan, err := e.findOurExec(ctx, op.Relayer.TxHash, op, sr)
	if err == nil {
		if x = scan.ours; x == nil {
			err = fmt.Errorf("exec %s does not carry the sweep's business", op.Relayer.TxHash)
		} else {
			err = scan.incomplete
		}
	}
	if err != nil {
		if _, uerr := e.updateOp(op.ID, func(o *RheaOp) bool {
			if !o.EvidenceFinal {
				return false
			}
			o.EvidenceFinal = false
			return true
		}); uerr != nil {
			e.log.Errorf("Error updating sweep %s: %v", op.ID, uerr)
		}
		return err
	}
	return e.attributeExec(ctx, op, x)
}

// attributeSweepExec records the outcome of an exec carrying a sweep's
// business, from the exec's own receipt subtree. Only positive evidence
// ends the sweep:
//
//   - a sweep to a wallet: any amount sent from the MCA to the deposit
//     address funds the 1Click leg (DELIVERING); nothing sent, a failed
//     step, and none of the token leaving the MCA is EXEC_FAILED;
//   - a sweep into supply: exactly one resolution of the MCA → Burrow
//     transfer of the signed amount, with Burrow's deposit event for the
//     MCA equal to the amount used. All used is SUPPLIED, part PARTIAL
//     (the rest refunded into the MCA), none EXEC_FAILED (all returned).
//     No resolution, a failed step, and none of the token leaving the MCA
//     is EXEC_FAILED.
//
// Anything else (missing, ambiguous, or contradictory evidence) leaves the
// sweep EXECUTED: active, with the exec recorded, and retried with backoff.
// The GasPayment is credited when the subtree holds a native NEAR transfer
// of the fee from the MCA to the relayer.
func (e *rheaEngine) attributeSweepExec(ctx context.Context, op *RheaOp, x *rheaOurExec) error {
	sub := x.tree.Subtree(x.call.ReceiptID)
	fee, err := parseTokenAmount(op.Fee)
	if err != nil {
		return fmt.Errorf("bad persisted fee: %w", err)
	}
	amount, err := parseTokenAmount(op.Amount)
	if err != nil {
		return fmt.Errorf("bad persisted amount: %w", err)
	}
	gasPaid, failedStep := false, false
	for _, r := range x.tree.Receipts() {
		if !sub[r.ID] || r.Outcome == nil {
			continue
		}
		if r.PredecessorID == op.MCA && r.Outcome.Status.Kind == rhea.StatusFailure {
			failedStep = true
		}
		if r.PredecessorID != op.MCA || r.ReceiverID != e.dep.Relayer || !r.Outcome.Status.OK() {
			continue
		}
		for _, a := range r.Actions {
			if a.Kind == "Transfer" && a.Deposit != nil && a.Deposit.Cmp(fee) == 0 {
				gasPaid = true
			}
		}
	}
	xfers, err := x.tree.FTTransfers()
	if err != nil {
		return err
	}
	// left is everything of the token leaving the MCA in the subtree, and
	// back everything of it paid into the MCA there (refunds).
	left, back := new(big.Int), new(big.Int)
	for _, t := range xfers {
		if !sub[t.ReceiptID] || t.Token != op.TokenID {
			continue
		}
		if t.From == op.MCA {
			left.Add(left, t.Amount)
		}
		if t.To == op.MCA {
			back.Add(back, t.Amount)
		}
	}
	movement := &db.RheaExecMovement{Out: left.String(), Returned: back.String()}
	nothingMoved := failedStep && left.Sign() == 0
	notes := []string{fmt.Sprintf("gas paid %t", gasPaid)}
	state := db.RheaStateExecuted
	var supplied, stranded *big.Int
	if op.Leg != nil {
		sent := new(big.Int)
		for _, t := range xfers {
			if sub[t.ReceiptID] && t.Token == op.TokenID && t.From == op.MCA && t.To == op.Leg.DepositAddress {
				sent.Add(sent, t.Amount)
			}
		}
		notes = append(notes, fmt.Sprintf("sent %s", sent))
		switch {
		case sent.Sign() > 0:
			if sent.Cmp(amount) != 0 {
				notes = append(notes, fmt.Sprintf("the signed amount was %s", amount))
			}
			state = db.RheaStateDelivering
		case nothingMoved:
			notes = append(notes, "a step failed and nothing left the account")
			state = db.RheaStateExecFailed
		default:
			notes = append(notes, fmt.Sprintf("nothing reached the deposit address, %s left the account and %s came back, failed step %t; unresolved", left, back, failedStep))
		}
	} else {
		res, err := x.tree.ResolvedTransfers()
		if err != nil {
			return err
		}
		var hops []*rhea.ResolvedTransfer
		for _, r := range res {
			if sub[r.ReceiptID] && r.Token == op.TokenID && r.SenderID == op.MCA && r.ReceiverID == e.dep.Burrow {
				hops = append(hops, r)
			}
		}
		evs, err := x.tree.BurrowEvents(e.dep.Burrow)
		if err != nil {
			return err
		}
		asset, _, err := e.reader.Asset(ctx, op.TokenID, "")
		if err != nil {
			return fmt.Errorf("market %s: %w", op.TokenID, err)
		}
		deposited := new(big.Int)
		for _, ev := range evs {
			if sub[ev.ReceiptID] && ev.Event == rhea.BurrowEventDeposit && ev.AccountID == op.MCA && ev.TokenID == op.TokenID {
				deposited.Add(deposited, ev.Amount)
			}
		}
		switch {
		case len(hops) == 0 && nothingMoved:
			notes = append(notes, "the supply transfer failed and nothing left the account")
			state = db.RheaStateExecFailed
		case len(hops) == 0:
			notes = append(notes, fmt.Sprintf("no supply transfer resolution in the exec, %s left the account and %s came back, failed step %t; unresolved", left, back, failedStep))
		case len(hops) > 1:
			notes = append(notes, fmt.Sprintf("%d supply transfer resolutions; unresolved", len(hops)))
		case hops[0].Amount.Cmp(amount) != 0:
			notes = append(notes, fmt.Sprintf("supply transfer of %s, not the signed %s; unresolved", hops[0].Amount, amount))
		case deposited.Cmp(rhea.ToInternal(hops[0].Used, asset.Config.ExtraDecimals)) != 0:
			notes = append(notes, fmt.Sprintf("Burrow recorded a deposit of %s internal units for %s used; unresolved", deposited, hops[0].Used))
		case hops[0].Used.Sign() == 0:
			notes = append(notes, "the supply was returned to the account in full")
			state = db.RheaStateExecFailed
		default:
			hop := hops[0]
			supplied = new(big.Int).Set(hop.Used)
			if r := hop.Refunded(); r.Sign() > 0 {
				state, stranded = db.RheaStatePartial, r
				notes = append(notes, fmt.Sprintf("%s supplied, %s refunded into the account", supplied, r))
			} else {
				state = db.RheaStateSupplied
				notes = append(notes, fmt.Sprintf("%s supplied", supplied))
			}
		}
	}
	noteText := strings.Join(notes, "; ")
	// The exec's transfers through the MCA are ledger events, whatever
	// the outcome, since they come from final receipts: the transfer out,
	// and any return into the MCA at its own block. Their heights are read
	// before opMtx; nothing is stored until every one resolves.
	ledger, err := e.ledgerEvents(ctx, x.tree, sub, op.TokenID, op.MCA)
	if err != nil {
		return fmt.Errorf("sweep %s exec %s: %w", op.ID, x.txHash, err)
	}
	// A sweep into supply deposits into the pool in its exec; a sweep out
	// has no pool flows. The flows are known once the outcome is settled.
	flows, err := e.poolFlows(ctx, x.tree, sub, op.TokenID, op.MCA)
	if err != nil {
		return fmt.Errorf("sweep %s exec %s: %w", op.ID, x.txHash, err)
	}
	var ledgerErr error
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !sweepResolving(o) {
			return false
		}
		if state == db.RheaStateExecuted && o.State == state && o.Relayer.TxHash == x.txHash && o.Notes == noteText && o.EvidenceFinal &&
			o.ExecMovement != nil && *o.ExecMovement == *movement && ledgerHas(o, ledger) && poolFlowsHave(o, flows) {
			return false
		}
		if err := e.storePhase(o, ledger, flows, state != db.RheaStateExecuted); err != nil {
			ledgerErr = err
			return false
		}
		o.ExecMovement = movement
		// The exec's tree is final and fully reported (attributeExec checks),
		// so an EXECUTED outcome rests on final evidence.
		o.EvidenceFinal = state == db.RheaStateExecuted
		o.Relayer.TxHash = x.txHash
		if gasPaid {
			o.Fees = fee.String()
		}
		if supplied != nil {
			o.Supplied = supplied.String()
		}
		if stranded != nil {
			o.Refunds = append(o.Refunds, db.RheaRefund{Account: o.MCA, Amount: stranded.String()})
			o.Stranded = sumRefunds(o.Refunds, o.MCA).String()
		}
		o.Notes = noteText
		o.State = state
		if state == db.RheaStateDelivering {
			o.Leg.Status = IntentsStateDepositSent
			o.Leg.DepositTxID = x.txHash
		}
		return true
	})
	if err != nil {
		return err
	}
	if ledgerErr != nil {
		return fmt.Errorf("sweep %s exec %s: %w", op.ID, x.txHash, ledgerErr)
	}
	if state == db.RheaStateExecuted {
		e.deferAttribution(op.ID, noteText)
	} else {
		e.clearAttributionBackoff(op.ID)
	}
	if updated != nil {
		e.log.Infof("Sweep %s exec %s: %s (%s)", updated.ID, x.txHash, updated.State, updated.Notes)
		e.notifyWithdraw(updated)
		if updated.State == db.RheaStateDelivering {
			return e.pollWithdrawLeg(ctx, updated)
		}
	}
	return nil
}
