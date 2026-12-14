// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// Policy overrides: an explicit acknowledgement of a risk, accepted in place
// of evidence that has not arrived. An override is not evidence, resolves
// nothing, and is kept apart from dismissal, which needs final evidence
// (RheaOp.EvidenceFinal).

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

const (
	// rheaUnattributedOverrideAge is how long past both the quote deadline
	// and the first corroborated observation of the consumed nonce a
	// withdrawal or sweep in NONCE_CONSUMED_UNATTRIBUTED waits before the
	// unattributed-nonce override is offered.
	rheaUnattributedOverrideAge = 24 * time.Hour
	// rheaNoServiceStatus is recorded as an override's ServiceStatus when
	// 1Click answered the deposit address with no status (HTTP 404).
	rheaNoServiceStatus = "NO_STATUS"
	// rheaCreationOverrideAge is how long past its quote deadline a
	// creation supply still being attributed waits before the
	// creation-guard override is offered.
	rheaCreationOverrideAge = 72 * time.Hour
)

// The acknowledgement values RheaOverrideOp requires, one per override
// kind.
const (
	RheaAckUnattributedNonce = "accept-unattributed-exec-risk"
	RheaAckCreationGuard     = "accept-refused-creation-risk"
)

// RheaOverrideOp accepts a policy override for an operation whose evidence
// has not arrived, once the caller passes the acknowledgement value for its
// kind (RheaAckUnattributedNonce, RheaAckCreationGuard). Without it, the
// error names the financial risk. Two overrides exist:
//
//   - A withdrawal or sweep in NONCE_CONSUMED_UNATTRIBUTED, once its quote
//     deadline and the first corroborated observation of its consumed
//     nonce are both more than 24 hours past and 1Click still reports its
//     deposit address PENDING_DEPOSIT: it acknowledges the unattributed
//     exec. The operation stays active: the exec is still searched for,
//     and a late exec is attributed, its leg followed and its ledger
//     events recorded, as without the override.
//   - A creation supply still being attributed (DELIVERED or
//     DELIVERY_UNRESOLVED), once 1Click reports a terminal status, its
//     quote deadline is more than 72 hours past, and a quorum of endpoints
//     reports no MCA for the identity at a final block: it releases the
//     creation guard and nothing else. The supply stays active, so a late
//     delivery is still attributed and accounted.
//
// The override is stored on the operation (RheaOp.Override) with the
// conditions observed. Overriding an overridden operation returns it
// unchanged.
func (c *Core) RheaOverrideOp(ctx context.Context, id, acknowledge string) (*RheaOp, error) {
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	return eng.overrideOp(ctx, id, acknowledge)
}

// overrideKind returns the override an operation is eligible to be
// considered for, and the error naming why it has none.
func overrideKind(op *RheaOp) (string, error) {
	if op.Dismissal != nil {
		return "", fmt.Errorf("operation %s is dismissed", op.ID)
	}
	switch {
	case op.Kind != db.RheaOpSupply && op.State == db.RheaStateNonceConsumedUnattributed:
		if op.Leg == nil || op.Leg.DepositAddress == "" {
			return "", fmt.Errorf("operation %s has no 1Click deposit address to check, so it has no override", op.ID)
		}
		return db.RheaOverrideUnattributedNonce, nil
	case op.Kind == db.RheaOpSupply && op.Creation && supplyAttributing(op) && op.Leg != nil:
		if op.NoAccountProof != nil {
			return "", fmt.Errorf("operation %s no longer holds the creation guard", op.ID)
		}
		return db.RheaOverrideCreationGuard, nil
	}
	return "", fmt.Errorf("operation %s is %s, which has no override", op.ID, op.State)
}

// overrideAck returns the acknowledgement value an override kind requires
// and the risk the caller acknowledges with it.
func overrideAck(op *RheaOp, kind string) (ack, risk string) {
	if kind == db.RheaOverrideUnattributedNonce {
		return RheaAckUnattributedNonce, fmt.Sprintf("the exec that consumed nonce %d does not carry this business or "+
			"has not been found, and it may have spent the account's tokens; overriding accepts that without evidence",
			op.Relayer.Nonce)
	}
	return RheaAckCreationGuard, "a delayed delivery from this supply's swap could still land; a second account " +
		"creation supply's delivery would then be refused by the account manager and stranded at the intents " +
		"account that withdrew it, outside the wallet"
}

// overrideDue checks the conditions of an override that need no network
// read.
func (e *rheaEngine) overrideDue(op *RheaOp, kind string) error {
	now := e.now()
	if kind == db.RheaOverrideUnattributedNonce {
		if op.Relayer.NonceConsumedAt == nil {
			return fmt.Errorf("operation %s: a quorum of endpoints has not yet corroborated nonce %d consumed", op.ID, op.Relayer.Nonce)
		}
		if at := op.Relayer.NonceConsumedAt.Add(rheaUnattributedOverrideAge); now.Before(at) {
			return fmt.Errorf("operation %s: the consumed nonce was first corroborated at %s; the override is offered after %s",
				op.ID, op.Relayer.NonceConsumedAt.UTC().Format(time.RFC3339), at.UTC().Format(time.RFC3339))
		}
		if at := op.Leg.Deadline.Add(rheaUnattributedOverrideAge); now.Before(at) {
			return fmt.Errorf("operation %s: the override is offered 24 hours after the quote deadline, at %s", op.ID, at.UTC().Format(time.RFC3339))
		}
		return nil
	}
	if at := op.Leg.Deadline.Add(rheaCreationOverrideAge); op.Leg.Deadline.IsZero() || now.Before(at) {
		return fmt.Errorf("operation %s: the override is offered 72 hours after the quote deadline, at %s", op.ID, at.UTC().Format(time.RFC3339))
	}
	return nil
}

// overrideSnapshot is the evidence an override is decided on: the
// operation's state and every field a pass can change that bears on
// eligibility. An override is stored only if the snapshot is the same after
// the unlocked network reads as before them.
func overrideSnapshot(op *RheaOp) string {
	snap := struct {
		State, MCA, Notes  string
		EvidenceFinal      bool
		NoAccountProof     bool
		Status             string
		Inferred           bool
		Deadline           time.Time
		NearTxHashes       []string
		IntentHashes       []string
		ListedNearTxHashes []string
		UnknownNearTxs     []db.RheaUnknownTx
		UnattributedStatus string
		CreditedTx         string
		TxHash, BatchID    string
		NonceConsumedAt    *time.Time
		Ledger             int
	}{State: op.State, MCA: op.MCA, Notes: op.Notes, EvidenceFinal: op.EvidenceFinal,
		NoAccountProof: op.NoAccountProof != nil, Ledger: len(op.Ledger)}
	if l := op.Leg; l != nil {
		snap.Status, snap.Inferred, snap.Deadline = l.Status, l.Inferred, l.Deadline
		snap.NearTxHashes, snap.IntentHashes, snap.ListedNearTxHashes = l.NearTxHashes, l.IntentHashes, l.ListedNearTxHashes
		snap.UnknownNearTxs = l.UnknownNearTxs
		snap.UnattributedStatus, snap.CreditedTx = l.UnattributedStatus, l.CreditedTx
	}
	if r := op.Relayer; r != nil {
		snap.TxHash, snap.BatchID, snap.NonceConsumedAt = r.TxHash, r.BatchID, r.NonceConsumedAt
	}
	b, _ := json.Marshal(snap)
	return string(b)
}

func (e *rheaEngine) overrideOp(ctx context.Context, id, acknowledge string) (*RheaOp, error) {
	e.opMtx.Lock()
	op, err := e.db.RheaOp(id)
	if err != nil {
		e.opMtx.Unlock()
		return nil, err
	}
	if op.Override != nil {
		e.opMtx.Unlock()
		return op, nil
	}
	kind, err := overrideKind(op)
	if err == nil {
		if ack, risk := overrideAck(op, kind); acknowledge != ack {
			err = fmt.Errorf("operation %s: %s. Pass the acknowledgement %q to override", id, risk, ack)
		} else {
			err = e.overrideDue(op, kind)
		}
	}
	snapshot := overrideSnapshot(op)
	e.opMtx.Unlock()
	if err != nil {
		return nil, err
	}

	// Network reads never run under opMtx. The operation is reloaded and
	// rechecked below.
	o := &db.RheaOverride{Kind: kind, QuoteDeadline: op.Leg.Deadline}
	ieng, err := e.oneClick()
	if err != nil {
		return nil, err
	}
	status, err := e.legStatus(ctx, ieng, op)
	switch {
	case err == nil:
		o.ServiceStatus = status.Status
	case errors.Is(err, intents.ErrSwapNotFound) && kind == db.RheaOverrideUnattributedNonce && e.now().After(op.Leg.Deadline):
		// 1Click may stop answering for an expired deposit address. Its
		// 404 says it has no status for the address, not that nothing was
		// deposited; it is accepted like PENDING_DEPOSIT.
		o.ServiceStatus = rheaNoServiceStatus
	default:
		return nil, fmt.Errorf("operation %s: 1Click status unavailable: %w", id, err)
	}
	switch kind {
	case db.RheaOverrideUnattributedNonce:
		if o.ServiceStatus != intents.StatusPendingDeposit && o.ServiceStatus != rheaNoServiceStatus {
			return nil, fmt.Errorf("operation %s: 1Click reports %s for this deposit address, not %s; funding and the exec "+
				"remain unverified, and the operation is not overridden", id, status.Status, intents.StatusPendingDeposit)
		}
	case db.RheaOverrideCreationGuard:
		if !intents.TerminalStatus(status.Status) {
			return nil, fmt.Errorf("operation %s: 1Click reports %s, which is not terminal", id, status.Status)
		}
		// The status must describe the transactions the supply was last
		// attributed from.
		if !sameStrings(status.SwapDetails.NearTxHashes, op.Leg.NearTxHashes) ||
			!sameStrings(status.SwapDetails.IntentHashes, op.Leg.IntentHashes) {
			return nil, fmt.Errorf("operation %s: 1Click now lists other transactions than the supply was attributed from; "+
				"try again after they are attributed", id)
		}
		ident, err := rhea.ParseIdentity(op.Identity)
		if err != nil {
			return nil, err
		}
		block, err := e.chain.FinalBlock(ctx)
		if err != nil {
			return nil, err
		}
		if err := e.corroborateNoMCA(ctx, ident, block.Hash); err != nil {
			return nil, fmt.Errorf("operation %s: %w", id, err)
		}
		o.NoAccountBlockHeight, o.NoAccountBlockHash = block.Height, block.Hash
	}

	e.opMtx.Lock()
	defer e.opMtx.Unlock()
	if op, err = e.db.RheaOp(id); err != nil {
		return nil, err
	}
	if op.Override != nil {
		return op, nil
	}
	recheck, err := overrideKind(op)
	if err == nil && (recheck != kind || overrideSnapshot(op) != snapshot) {
		err = fmt.Errorf("operation %s changed while its override was checked; try again", id)
	}
	if err == nil {
		err = e.overrideDue(op, kind)
	}
	if err != nil {
		return nil, err
	}
	o.At = e.now()
	if kind == db.RheaOverrideUnattributedNonce {
		consumed := *op.Relayer.NonceConsumedAt
		o.NonceConsumedAt = &consumed
		reported := fmt.Sprintf("1Click still reported the deposit address %s", o.ServiceStatus)
		if o.ServiceStatus == rheaNoServiceStatus {
			reported = "1Click had no status for the deposit address"
		}
		o.Note = fmt.Sprintf("Overridden in %s with the risk acknowledged: nonce %d was consumed by an exec that was "+
			"never attributed, and %s. Overriding moved no funds; "+
			"the exec may have spent the account's tokens. The exec is still searched for and attributed if found.",
			op.State, op.Relayer.Nonce, reported)
	} else {
		o.Note = fmt.Sprintf("Creation guard released in %s with the risk acknowledged: 1Click reported %s, and a quorum "+
			"of endpoints reported no account for the identity at final block %d. The supply is still attributed; "+
			"a delayed delivery landing after another creation supply would be refused and stranded.",
			op.State, o.ServiceStatus, o.NoAccountBlockHeight)
	}
	op.Override = o
	if err := e.db.StoreRheaOp(op); err != nil {
		op.Override = nil
		return nil, fmt.Errorf("error storing the override: %w", err)
	}
	e.log.Warnf("Operation %s: %s", id, o.Note)
	e.notify(newRheaOpNote(op, "Operation overridden", fmt.Sprintf("Lending operation %s: %s", id, o.Note), db.WarningLevel))
	return op, nil
}

// observeUnattributed gathers what can be learned about a withdrawal or
// sweep in NONCE_CONSUMED_UNATTRIBUTED without its exec: when a quorum of
// endpoints first corroborated its nonce consumed (RheaRelayerLeg.
// NonceConsumedAt), and 1Click's status for its deposit address
// (RheaLeg.UnattributedStatus). Neither is evidence of the exec: they are
// shown and date the unattributed-nonce override, and drive no
// attribution, ledger event, amount or leg state. Read failures are
// logged; the next pass retries.
func (e *rheaEngine) observeUnattributed(ctx context.Context, op *RheaOp) {
	if op.Relayer.NonceConsumedAt == nil {
		if err := e.corroborateConsumed(ctx, op.MCA, op.Relayer.Nonce); err != nil {
			e.log.Meter("consumed:"+op.ID, 30*time.Minute).Infof("Operation %s: %v", op.ID, err)
		} else if _, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			if o.State != db.RheaStateNonceConsumedUnattributed || o.Relayer.NonceConsumedAt != nil {
				return false
			}
			now := e.now()
			o.Relayer.NonceConsumedAt = &now
			return true
		}); err != nil {
			e.log.Errorf("Error storing operation %s: %v", op.ID, err)
		}
	}
	if op.Leg == nil || op.Leg.DepositAddress == "" {
		return
	}
	ieng, err := e.oneClick()
	if err != nil {
		return
	}
	status, err := e.legStatus(ctx, ieng, op)
	if err != nil {
		if !errors.Is(err, intents.ErrSwapNotFound) {
			e.log.Meter("unattr-status:"+op.ID, 30*time.Minute).Warnf("1Click status for operation %s unavailable: %v", op.ID, err)
		}
		return
	}
	var prev string
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if o.State != db.RheaStateNonceConsumedUnattributed || o.Leg.UnattributedStatus == status.Status {
			return false
		}
		prev = o.Leg.UnattributedStatus
		o.Leg.UnattributedStatus = status.Status
		return true
	})
	if err != nil {
		e.log.Errorf("Error storing operation %s: %v", op.ID, err)
		return
	}
	if updated == nil || status.Status == intents.StatusPendingDeposit ||
		(prev != "" && prev != intents.StatusPendingDeposit) {
		return
	}
	text := fmt.Sprintf("1Click reports %s for the deposit address of operation %s; funding and the exec remain "+
		"unverified, and the exec is still searched for", status.Status, updated.ID)
	e.log.Warnf("%s", text)
	e.notify(newRheaOpNote(updated, "Unattributed exec: 1Click status changed", text, db.WarningLevel))
}
