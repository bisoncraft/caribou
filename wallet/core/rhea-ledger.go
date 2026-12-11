// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// The STRANDED ledger of an MCA and token is derived from the ledger events
// of every operation (RheaOp.Ledger): one per verified NEP-141 transfer of
// the token into or out of the MCA's plain balance, at the height of the
// block holding the receipt that logged it. Supply deliveries and 1Click
// refunds carry no relayer nonce, so only chain order places them against
// execs. The replay applies the events in block order: a credit adds a
// record owned by its operation, and a debit takes from the live records,
// oldest first, discarding any excess, which took tokens no record names
// (recovered balance). The amounts recorded as STRANDED, the exec movement
// and a withdrawal's draw are summaries of the same transfers; the replay
// never applies them.
//
// Receipts of different transactions in one block execute in an order the
// tree does not report, so within a block credits apply before debits, and
// ties go by event key. Among the orderings of the observed events that
// is deterministic and conservative: no ordering gives a lower aggregate
// total. It bounds nothing beyond the observed events: a debit outside
// the wallet's view (a transfer from the MCA that no attributed operation
// reports) is not in the ledger, so the total is a provenance estimate,
// not a balance, and readers clamp it to the balance read on chain. Which
// record a debit took from is bookkeeping, not proof of which units
// remain.

const (
	// rheaHeaderTimeout bounds one block header lookup.
	rheaHeaderTimeout = 30 * time.Second
	// rheaHeightCacheSize bounds the hash-to-height cache; it is cleared
	// when full.
	rheaHeightCacheSize = 4096
)

// strandedRecord is the STRANDED funds an operation's credits put in an
// MCA's plain balance that no debit has taken.
type strandedRecord struct {
	op        *RheaOp
	remaining *big.Int
}

// strandedLedger replays the ledger events of ops for an MCA and token
// and returns the operations with funds remaining, in the order of ops.
// With through set, only events at or below that block height apply: the
// records as of that block, with nothing later applied.
//
// The same event (by key) recorded on more than one operation applies
// once, owned by the operation with the lowest ID.
func strandedLedger(ops []*RheaOp, mca, tokenID string, through *uint64) []*strandedRecord {
	type entry struct {
		ev     *db.RheaLedgerEvent
		op     *RheaOp
		amount *big.Int
	}
	byID := make([]*RheaOp, len(ops))
	copy(byID, ops)
	sort.SliceStable(byID, func(i, j int) bool { return byID[i].ID < byID[j].ID })
	seen := make(map[string]bool)
	var entries []*entry
	for _, op := range byID {
		for i := range op.Ledger {
			ev := &op.Ledger[i]
			if ev.Account != mca || ev.Token != tokenID || seen[ev.Key] || (through != nil && ev.Height > *through) {
				continue
			}
			a, err := parseTokenAmount(ev.Amount)
			if err != nil || a.Sign() <= 0 {
				continue
			}
			seen[ev.Key] = true
			entries = append(entries, &entry{ev: ev, op: op, amount: a})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].ev, entries[j].ev
		if a.Height != b.Height {
			return a.Height < b.Height
		}
		if a.Credit != b.Credit {
			return a.Credit
		}
		return a.Key < b.Key
	})
	type live struct {
		op   *RheaOp
		left *big.Int
	}
	var recs []*live // oldest first
	head := 0        // recs before head are used up
	for _, e := range entries {
		if e.ev.Credit {
			recs = append(recs, &live{op: e.op, left: new(big.Int).Set(e.amount)})
			continue
		}
		need := new(big.Int).Set(e.amount)
		for ; head < len(recs) && need.Sign() > 0; head++ {
			r := recs[head]
			if r.left.Cmp(need) > 0 {
				r.left.Sub(r.left, need)
				need.SetInt64(0)
				break
			}
			need.Sub(need, r.left)
			r.left.SetInt64(0)
		}
	}
	left := make(map[string]*big.Int)
	for _, r := range recs[head:] {
		if r.left.Sign() <= 0 {
			continue
		}
		if cur := left[r.op.ID]; cur != nil {
			cur.Add(cur, r.left)
		} else {
			left[r.op.ID] = new(big.Int).Set(r.left)
		}
	}
	var out []*strandedRecord
	for _, op := range ops {
		if a := left[op.ID]; a != nil {
			out = append(out, &strandedRecord{op: op, remaining: a})
			delete(left, op.ID)
		}
	}
	return out
}

// attributedStranded totals the STRANDED records of an MCA and token (see
// strandedLedger), with the IDs of the operations holding them, in the
// order of ops.
func attributedStranded(ops []*RheaOp, mca, tokenID string, through *uint64) (*big.Int, []string) {
	v := new(big.Int)
	var ids []string
	for _, r := range strandedLedger(ops, mca, tokenID, through) {
		v.Add(v, r.remaining)
		ids = append(ids, r.op.ID)
	}
	return v, ids
}

// ledgerEvents reads the transfers of tokenID into and out of mca logged
// in a final, fully reported tree, limited to the receipts in sub (the
// receipt subtree of the call being attributed), each placed at the height
// of its receipt's block. A transfer whose receipt names no block, or whose
// block's height cannot be read, fails the read: the caller stores nothing
// for the phase and retries. Heights are read before opMtx is taken.
//
// A matching header establishes the block's height only: the receipt's
// contents rest on the endpoint that reported the tree, as all attribution
// evidence does.
func (e *rheaEngine) ledgerEvents(ctx context.Context, tree *rhea.TxTree, sub map[string]bool, tokenID, mca string) ([]db.RheaLedgerEvent, error) {
	if mca == "" {
		return nil, errors.New("no account to place ledger events in")
	}
	xfers, err := tree.FTTransfers()
	if err != nil {
		return nil, err
	}
	var evs []db.RheaLedgerEvent
	for _, t := range xfers {
		if !sub[t.ReceiptID] || t.Token != tokenID {
			continue
		}
		in, out := t.To == mca, t.From == mca
		if in == out { // neither, or a transfer to itself
			continue
		}
		r := tree.Receipt(t.ReceiptID)
		if r == nil || r.Outcome == nil || r.Outcome.BlockHash == "" {
			return nil, fmt.Errorf("the transfer in receipt %s of %s names no block", t.ReceiptID, tree.Hash)
		}
		h, err := e.blockHeight(ctx, r.Outcome.BlockHash)
		if err != nil {
			return nil, fmt.Errorf("the block of receipt %s of %s: %w", t.ReceiptID, tree.Hash, err)
		}
		evs = append(evs, db.RheaLedgerEvent{
			Key:       db.RheaLedgerKey(t.ReceiptID, t.LogIndex, t.ItemIndex, t.Token, mca),
			ReceiptID: t.ReceiptID,
			Token:     t.Token,
			Account:   mca,
			Credit:    in,
			Amount:    t.Amount.String(),
			BlockHash: r.Outcome.BlockHash,
			Height:    h,
		})
	}
	return evs, nil
}

// blockHeight returns the height of the block with the given hash, from
// a header whose hash matches, cached by hash. Callers do not hold opMtx.
func (e *rheaEngine) blockHeight(ctx context.Context, hash string) (uint64, error) {
	e.heightMtx.Lock()
	h, ok := e.heights[hash]
	e.heightMtx.Unlock()
	if ok {
		return h, nil
	}
	cctx, cancel := context.WithTimeout(ctx, rheaHeaderTimeout)
	defer cancel()
	b, err := e.chain.BlockByHash(cctx, hash)
	if err != nil {
		return 0, err
	}
	if b.Hash != hash || b.Height == 0 {
		return 0, fmt.Errorf("requested block %s, got block %s at height %d", hash, b.Hash, b.Height)
	}
	e.heightMtx.Lock()
	if e.heights == nil || len(e.heights) >= rheaHeightCacheSize {
		e.heights = make(map[string]uint64)
	}
	e.heights[hash] = b.Height
	e.heightMtx.Unlock()
	return b.Height, nil
}

// mergeLedger adds a phase's events to an operation's ledger under opMtx.
// An event already on the operation is kept as it is; a later phase only
// adds. The whole phase is validated before the ledger changes: an event
// whose key is recorded, on this operation or another, or appears earlier
// in the same phase, with different contents refuses the phase, the
// ledger is left unchanged, and the caller stores nothing for the phase.
// It reports whether any event was added.
func mergeLedger(o *RheaOp, evs []db.RheaLedgerEvent, all []*RheaOp) (bool, error) {
	known := make(map[string]db.RheaLedgerEvent)
	for _, op := range all {
		if op.ID == o.ID {
			continue
		}
		for _, ev := range op.Ledger {
			known[ev.Key] = ev
		}
	}
	have := make(map[string]bool, len(o.Ledger))
	for _, ev := range o.Ledger {
		known[ev.Key] = ev
		have[ev.Key] = true
	}
	var add []db.RheaLedgerEvent
	for _, ev := range evs {
		if k, ok := known[ev.Key]; ok && k != ev {
			return false, fmt.Errorf("ledger event %s conflicts with the recorded one (%s %t at %d in %s, recorded %s %t at %d in %s)",
				ev.Key, ev.Amount, ev.Credit, ev.Height, ev.BlockHash, k.Amount, k.Credit, k.Height, k.BlockHash)
		}
		known[ev.Key] = ev
		if have[ev.Key] {
			continue
		}
		have[ev.Key] = true
		add = append(add, ev)
	}
	o.Ledger = append(o.Ledger, add...)
	return len(add) > 0, nil
}

// storeLedger merges a phase's events into an operation under opMtx (see
// mergeLedger), loading every operation for the conflict check.
func (e *rheaEngine) storeLedger(o *RheaOp, evs []db.RheaLedgerEvent) (bool, error) {
	if len(evs) == 0 {
		return false, nil
	}
	all, err := e.db.RheaOps()
	if err != nil {
		return false, fmt.Errorf("error loading lending operations: %w", err)
	}
	return mergeLedger(o, evs, all)
}

// ledgerHas reports whether an operation's ledger holds every event, each
// with identical contents. An event recorded under the same key with other
// contents is not held, so a caller's no-op shortcut falls through to
// mergeLedger, which refuses the conflict.
func ledgerHas(o *RheaOp, evs []db.RheaLedgerEvent) bool {
	have := make(map[string]db.RheaLedgerEvent, len(o.Ledger))
	for _, ev := range o.Ledger {
		have[ev.Key] = ev
	}
	for _, ev := range evs {
		if h, ok := have[ev.Key]; !ok || h != ev {
			return false
		}
	}
	return true
}
