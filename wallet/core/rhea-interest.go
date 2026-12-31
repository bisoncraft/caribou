// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// The interest record. Each operation carries its pool flows: the Burrow
// deposit and withdraw_succeeded events for its MCA and token, read from the
// same final, fully reported receipt subtree as its ledger events and
// written in the same update that attributes the phase. Interest on a
// lending position is measured over counting periods from settled readings
// (see rhea-reading.go) as
//
//	balance at the reading - starting balance + releases - deposits
//
// so the money moved in and out by recorded operations cancels, and what is
// left is what the balance grew by itself.

// poolFlows reads the Burrow deposit and withdraw_succeeded events for
// tokenID and mca logged in the receipts of sub, each placed at the height
// of its receipt's block, with a release's start height (DebitHeight). Like ledgerEvents it fails when a receipt names no
// block or the block's height can't be read, so the caller stores nothing
// for the phase and retries. Heights are read before opMtx is taken.
func (e *rheaEngine) poolFlows(ctx context.Context, tree *rhea.TxTree, sub map[string]bool, tokenID, mca string) ([]db.RheaPoolFlow, error) {
	if mca == "" {
		return nil, errors.New("no account to place pool flows in")
	}
	evs, err := tree.BurrowEvents(e.dep.Burrow)
	if err != nil {
		return nil, err
	}
	height := func(ev *rhea.BurrowEvent) (uint64, error) {
		r := tree.Receipt(ev.ReceiptID)
		if r == nil || r.Outcome == nil || r.Outcome.BlockHash == "" {
			return 0, fmt.Errorf("the Burrow event in receipt %s of %s names no block", ev.ReceiptID, tree.Hash)
		}
		h, err := e.blockHeight(ctx, r.Outcome.BlockHash)
		if err != nil {
			return 0, fmt.Errorf("the block of receipt %s of %s: %w", ev.ReceiptID, tree.Hash, err)
		}
		return h, nil
	}
	// starts holds the heights of the withdraw_started events by amount:
	// Burrow lowers the supplied balance there, and logs the release's
	// withdraw_succeeded in a later callback.
	starts := make(map[string]map[uint64]bool)
	for _, ev := range evs {
		if !sub[ev.ReceiptID] || ev.TokenID != tokenID || ev.AccountID != mca || ev.Event != rhea.BurrowEventWithdrawStarted {
			continue
		}
		h, err := height(ev)
		if err != nil {
			return nil, err
		}
		amt := ev.Amount.String()
		if starts[amt] == nil {
			starts[amt] = make(map[uint64]bool)
		}
		starts[amt][h] = true
	}
	var flows []db.RheaPoolFlow
	for _, ev := range evs {
		if !sub[ev.ReceiptID] || ev.TokenID != tokenID || ev.AccountID != mca {
			continue
		}
		var deposit bool
		switch ev.Event {
		case rhea.BurrowEventDeposit:
			deposit = true
		case rhea.BurrowEventWithdrawSucceeded:
		default:
			continue
		}
		h, err := height(ev)
		if err != nil {
			return nil, err
		}
		// A release is dated by the start of its amount when exactly one
		// start height matches, at or below the success; otherwise the
		// start isn't known.
		var debit uint64
		if !deposit && len(starts[ev.Amount.String()]) == 1 {
			for sh := range starts[ev.Amount.String()] {
				if sh <= h {
					debit = sh
				}
			}
		}
		flows = append(flows, db.RheaPoolFlow{
			Key:         db.RheaPoolFlowKey(ev.ReceiptID, ev.LogIndex, ev.ItemIndex, ev.TokenID, mca),
			ReceiptID:   ev.ReceiptID,
			Token:       ev.TokenID,
			Account:     mca,
			Deposit:     deposit,
			Internal:    ev.Amount.String(),
			BlockHash:   tree.Receipt(ev.ReceiptID).Outcome.BlockHash,
			Height:      h,
			DebitHeight: debit,
		})
	}
	return flows, nil
}

// sameEvent reports whether two pool flows record the same event. A
// release's start height is left out: one recorded before it was kept is
// the same event, and is kept as it is.
func sameEvent(a, b db.RheaPoolFlow) bool {
	a.DebitHeight, b.DebitHeight = 0, 0
	return a == b
}

// mergePoolFlows adds a phase's pool flows to an operation under opMtx,
// as mergeLedger adds ledger events: a flow already recorded, on this
// operation or another, is kept as it is, and one recorded under the same
// key with other contents refuses the whole phase. It reports whether any
// flow was added.
func mergePoolFlows(o *RheaOp, flows []db.RheaPoolFlow, all []*RheaOp) (bool, error) {
	known := make(map[string]db.RheaPoolFlow)
	for _, op := range all {
		if op.ID == o.ID {
			continue
		}
		for _, f := range op.PoolFlows {
			known[f.Key] = f
		}
	}
	have := make(map[string]bool, len(o.PoolFlows))
	for _, f := range o.PoolFlows {
		known[f.Key] = f
		have[f.Key] = true
	}
	var add []db.RheaPoolFlow
	for _, f := range flows {
		if k, ok := known[f.Key]; ok && !sameEvent(k, f) {
			return false, fmt.Errorf("pool flow %s conflicts with the recorded one (%s deposit %t at %d, recorded %s deposit %t at %d)",
				f.Key, f.Internal, f.Deposit, f.Height, k.Internal, k.Deposit, k.Height)
		}
		known[f.Key] = f
		if have[f.Key] {
			continue
		}
		have[f.Key] = true
		add = append(add, f)
	}
	o.PoolFlows = append(o.PoolFlows, add...)
	return len(add) > 0, nil
}

// storePhase merges a phase's ledger events and pool flows into an
// operation under opMtx, loading every operation once for both conflict
// checks, and marks the operation's flows known when the phase is the last
// one that can move its money into or out of the pool. Nothing changes
// when either merge is refused.
func (e *rheaEngine) storePhase(o *RheaOp, ledger []db.RheaLedgerEvent, flows []db.RheaPoolFlow, flowsFinal bool) error {
	if len(ledger) == 0 && len(flows) == 0 {
		if flowsFinal {
			o.PoolFlowsKnown = true
		}
		return nil
	}
	all, err := e.db.RheaOps()
	if err != nil {
		return fmt.Errorf("error loading lending operations: %w", err)
	}
	prevLedger, prevFlows := o.Ledger, o.PoolFlows
	if _, err := mergeLedger(o, ledger, all); err != nil {
		return err
	}
	if _, err := mergePoolFlows(o, flows, all); err != nil {
		o.Ledger, o.PoolFlows = prevLedger, prevFlows
		return err
	}
	if flowsFinal {
		o.PoolFlowsKnown = true
	}
	return nil
}

// recordLegPayout hands the payout of a delivered withdrawal, or the refund
// of a refunded supply, to the receiving wallet's history when that wallet
// can't observe incoming transfers on its own (the EVM wallets), as swaps
// do. No amount hint is given: the wallet attributes the transaction from
// the chain.
func (e *rheaEngine) recordLegPayout(op *RheaOp) {
	if e.c == nil || op.Leg == nil {
		return
	}
	ieng, err := e.oneClick()
	if err != nil {
		return
	}
	swap := &IntentsSwap{DepositAddress: op.Leg.DepositAddress, DestAssetID: intentsAssetUnknown, OriginAssetID: intentsAssetUnknown}
	switch {
	case op.Kind != db.RheaOpSupply && len(op.Leg.DestTxIDs) > 0:
		swap.State, swap.DestAssetID, swap.DestinationTxs = intents.StatusSuccess, op.WalletAssetID, op.Leg.DestTxIDs
	case op.Kind == db.RheaOpSupply && op.State == intents.StatusRefunded && len(op.Leg.RefundTxIDs) > 0:
		swap.State, swap.OriginAssetID, swap.RefundTxs = intents.StatusRefunded, op.WalletAssetID, op.Leg.RefundTxIDs
	default:
		return
	}
	ieng.recordIncomingTxs(swap)
}

// poolFlowsHave reports whether an operation already holds every flow with
// identical contents (compare ledgerHas).
func poolFlowsHave(o *RheaOp, flows []db.RheaPoolFlow) bool {
	have := make(map[string]db.RheaPoolFlow, len(o.PoolFlows))
	for _, f := range o.PoolFlows {
		have[f.Key] = f
	}
	for _, f := range flows {
		if h, ok := have[f.Key]; !ok || h != f {
			return false
		}
	}
	return true
}
