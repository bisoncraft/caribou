//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// ledgerEv is a ledger event of the test MCA's USDC at a height.
func ledgerEv(key string, height uint64, credit bool, amount string) db.RheaLedgerEvent {
	return db.RheaLedgerEvent{Key: key, ReceiptID: key, Token: usdcTokenForTest, Account: rheaTestMCA, Credit: credit,
		Amount: amount, BlockHash: fmt.Sprintf("block%d", height), Height: height}
}

func credit(key string, height uint64, amount string) db.RheaLedgerEvent {
	return ledgerEv(key, height, true, amount)
}

func debit(key string, height uint64, amount string) db.RheaLedgerEvent {
	return ledgerEv(key, height, false, amount)
}

func ledgerOp(id, kind string, evs ...db.RheaLedgerEvent) *RheaOp {
	return &RheaOp{ID: id, Kind: kind, State: db.RheaStateStranded, MCA: rheaTestMCA, TokenID: usdcTokenForTest, Ledger: evs,
		CreatedAt: time.Now()}
}

// ledgerLeft lists the test MCA's USDC records as "id=amount", sorted by
// ID, replayed through a height (all with nil).
func ledgerLeft(ops []*RheaOp, through *uint64) string {
	var parts []string
	for _, r := range strandedLedger(ops, rheaTestMCA, usdcTokenForTest, through) {
		parts = append(parts, r.op.ID+"="+r.remaining.String())
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}

func height(h uint64) *uint64 { return &h }

// permutations returns every order of ops.
func permutations(ops []*RheaOp) [][]*RheaOp {
	if len(ops) <= 1 {
		return [][]*RheaOp{append([]*RheaOp(nil), ops...)}
	}
	var out [][]*RheaOp
	for i := range ops {
		rest := append(append([]*RheaOp(nil), ops[:i]...), ops[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]*RheaOp{ops[i]}, p...))
		}
	}
	return out
}

// checkLedger asserts the replay of ops through each height in want, in
// every order the operations could be stored in.
func checkLedger(t *testing.T, ops []*RheaOp, want map[*uint64]string) {
	t.Helper()
	for _, perm := range permutations(ops) {
		for through, w := range want {
			if got := ledgerLeft(perm, through); got != w {
				h := "all"
				if through != nil {
					h = fmt.Sprint(*through)
				}
				var order []string
				for _, op := range perm {
					order = append(order, op.ID)
				}
				t.Fatalf("through %s, stored %v: %q, want %q", h, order, got, w)
			}
		}
	}
}

// TestRheaLedgerFutureSupply places a supply delivered after a draw above
// it: the draw takes the older record and discards the excess, and the
// later supply stays whole.
func TestRheaLedgerFutureSupply(t *testing.T) {
	checkLedger(t, []*RheaOp{
		ledgerOp("a", db.RheaOpSupply, credit("a-in", 10, "300000")),
		ledgerOp("w", db.RheaOpWithdraw, debit("w-out", 20, "500000")),
		ledgerOp("b", db.RheaOpSupply, credit("b-in", 30, "1000000")),
	}, map[*uint64]string{nil: "b=1000000", height(25): "", height(10): "a=300000"})
}

// TestRheaLedgerReverseAttributedDraws stores a later withdrawal's draw
// before an earlier one's, in every order: each takes what was live at
// its own block, so nothing counts and no record goes negative.
func TestRheaLedgerReverseAttributedDraws(t *testing.T) {
	checkLedger(t, []*RheaOp{
		ledgerOp("a", db.RheaOpSupply, credit("a-in", 10, "400000")),
		ledgerOp("b", db.RheaOpSupply, credit("b-in", 11, "600000")),
		ledgerOp("w91", db.RheaOpWithdraw, debit("w91-out", 31, "600000")),
		ledgerOp("w90", db.RheaOpWithdraw, debit("w90-out", 30, "400000")),
	}, map[*uint64]string{nil: "", height(30): "b=600000"})
}

// TestRheaLedgerDelayedRefund places a 1Click refund at its payout's
// block, after a draw that ran between the exec and the payout: the draw
// cannot take the refund.
func TestRheaLedgerDelayedRefund(t *testing.T) {
	checkLedger(t, []*RheaOp{
		ledgerOp("r", db.RheaOpSupply, credit("r-in", 10, "200000")),
		// The withdrawal's exec moved 1000000 in from Burrow and out to the
		// deposit address; 1Click refunded 400000 at block 60.
		ledgerOp("w", db.RheaOpWithdraw, credit("w-in", 30, "1000000"), debit("w-out", 30, "1000000"), credit("w-refund", 60, "400000")),
		ledgerOp("x", db.RheaOpWithdraw, debit("x-out", 45, "300000")),
	}, map[*uint64]string{nil: "w=400000", height(59): "", height(30): "w=200000"})
}

// TestRheaLedgerLateCreditConsumed attributes a supply's credit after the
// sweep that moved it: the sweep's earlier debit still takes it, and a
// return into the MCA is a credit of its own.
func TestRheaLedgerLateCreditConsumed(t *testing.T) {
	checkLedger(t, []*RheaOp{
		ledgerOp("sweep", db.RheaOpSweep, debit("sweep-out", 20, "500000")),
		ledgerOp("s", db.RheaOpSupply, credit("s-in", 10, "500000")),
	}, map[*uint64]string{nil: "", height(19): "s=500000"})
	checkLedger(t, []*RheaOp{
		ledgerOp("sweep", db.RheaOpSweep, debit("sweep-out", 20, "500000"), credit("sweep-back", 22, "100000")),
		ledgerOp("s", db.RheaOpSupply, credit("s-in", 10, "500000")),
	}, map[*uint64]string{nil: "sweep=100000", height(21): ""})
}

// TestRheaLedgerOutAndReturnApart separates a sweep's transfer out from
// its return by other operations' movements, each at its own block.
func TestRheaLedgerOutAndReturnApart(t *testing.T) {
	checkLedger(t, []*RheaOp{
		ledgerOp("r", db.RheaOpSupply, credit("r-in", 10, "1000000")),
		ledgerOp("sweep", db.RheaOpSweep, debit("sweep-out", 20, "1000000"), credit("sweep-back", 30, "400000")),
		ledgerOp("x", db.RheaOpWithdraw, credit("x-refund", 25, "300000")),
		ledgerOp("y", db.RheaOpWithdraw, debit("y-out", 27, "200000")),
	}, map[*uint64]string{nil: "sweep=400000 x=100000", height(26): "x=300000", height(29): "x=100000"})
}

// TestRheaLedgerOverlappingSweeps replays two sweeps over one record,
// either dismissed or not: each acts on what its transfers moved.
func TestRheaLedgerOverlappingSweeps(t *testing.T) {
	for _, dismissed := range []bool{false, true} {
		s1 := ledgerOp("s1", db.RheaOpSweep, debit("s1-out", 20, "1000000"), credit("s1-back", 22, "700000"))
		s2 := ledgerOp("s2", db.RheaOpSweep, debit("s2-out", 30, "700000"), credit("s2-back", 32, "500000"))
		if dismissed {
			s1.Dismissal = &db.RheaDismissal{At: time.Now()}
			s2.Dismissal = &db.RheaDismissal{At: time.Now()}
		}
		checkLedger(t, []*RheaOp{ledgerOp("old", db.RheaOpSupply, credit("old-in", 10, "1000000")), s1, s2},
			map[*uint64]string{nil: "s2=500000", height(29): "s1=700000"})
	}
}

// TestRheaLedgerSameBlock applies several credits and a debit in one
// block, stored in every order: credits first, then by event key.
func TestRheaLedgerSameBlock(t *testing.T) {
	checkLedger(t, []*RheaOp{
		ledgerOp("c", db.RheaOpSupply, credit("k3", 10, "300000")),
		ledgerOp("a", db.RheaOpSupply, credit("k1", 10, "100000")),
		ledgerOp("d", db.RheaOpWithdraw, debit("k0", 10, "250000")),
		ledgerOp("b", db.RheaOpSupply, credit("k2", 10, "200000")),
	}, map[*uint64]string{nil: "b=50000 c=300000", height(9): ""})
}

// TestRheaLedgerCutoff replays through a height inclusively.
func TestRheaLedgerCutoff(t *testing.T) {
	ops := []*RheaOp{
		ledgerOp("a", db.RheaOpSupply, credit("a-in", 10, "100000")),
		ledgerOp("b", db.RheaOpSupply, credit("b-in", 20, "200000")),
		ledgerOp("w", db.RheaOpWithdraw, debit("w-out", 21, "50000")),
	}
	for through, want := range map[uint64]string{19: "100000", 20: "300000", 21: "250000"} {
		if a, _ := attributedStranded(ops, rheaTestMCA, usdcTokenForTest, &through); a.String() != want {
			t.Fatalf("through %d: %s, want %s", through, a, want)
		}
	}
}

// TestRheaLedgerIsolation ignores events of another MCA or token.
func TestRheaLedgerIsolation(t *testing.T) {
	other := ledgerOp("o", db.RheaOpSupply, credit("o-in", 10, "100000"))
	other.Ledger[0].Account = "rhea000002.multica.near"
	token := ledgerOp("t", db.RheaOpSupply, credit("t-in", 10, "100000"))
	token.Ledger[0].Token = "usdt.tether-token.near"
	draw := ledgerOp("w", db.RheaOpWithdraw, debit("w-out", 20, "50000"))
	draw.Ledger[0].Account = "rhea000002.multica.near"
	checkLedger(t, []*RheaOp{other, token, draw, ledgerOp("a", db.RheaOpSupply, credit("a-in", 10, "70000"))},
		map[*uint64]string{nil: "a=70000"})
}

// TestRheaLedgerDuplicates applies an event recorded on two operations
// once, adds a later phase's events without removing the earlier ones,
// and refuses an event that conflicts with a recorded one.
func TestRheaLedgerDuplicates(t *testing.T) {
	in := credit("in", 10, "500000")
	checkLedger(t, []*RheaOp{ledgerOp("b", db.RheaOpSupply, in), ledgerOp("a", db.RheaOpSupply, in)},
		map[*uint64]string{nil: "a=500000"})

	w := ledgerOp("w", db.RheaOpWithdraw)
	exec := []db.RheaLedgerEvent{credit("w-in", 30, "1000000"), debit("w-out", 30, "1000000")}
	if added, err := mergeLedger(w, exec, nil); err != nil || !added || len(w.Ledger) != 2 {
		t.Fatalf("exec phase: %v %t %v", err, added, w.Ledger)
	}
	// A repeat of the exec phase, or a stale subset of it, adds nothing.
	if added, err := mergeLedger(w, exec[:1], nil); err != nil || added || len(w.Ledger) != 2 {
		t.Fatalf("stale phase: %v %t %v", err, added, w.Ledger)
	}
	// The refund phase adds its payout and keeps the exec's events.
	if added, err := mergeLedger(w, []db.RheaLedgerEvent{credit("w-refund", 60, "400000")}, nil); err != nil || !added || len(w.Ledger) != 3 {
		t.Fatalf("refund phase: %v %t %v", err, added, w.Ledger)
	}
	// The same key with other contents, on this operation or another, is
	// refused and changes nothing.
	conflict := credit("w-in", 31, "1000000")
	if _, err := mergeLedger(w, []db.RheaLedgerEvent{credit("new", 70, "1"), conflict}, nil); err == nil || len(w.Ledger) != 3 {
		t.Fatalf("conflict on the operation accepted: %v", w.Ledger)
	}
	x := ledgerOp("x", db.RheaOpWithdraw)
	if _, err := mergeLedger(x, []db.RheaLedgerEvent{debit("w-out", 30, "999999")}, []*RheaOp{w}); err == nil || len(x.Ledger) != 0 {
		t.Fatalf("conflict with another operation accepted: %v", x.Ledger)
	}
	// Two entries of one incoming phase with the same key and different
	// contents refuse the whole phase, the valid entry included.
	same := credit("dup", 80, "100")
	other := same
	other.Amount = "200"
	if _, err := mergeLedger(w, []db.RheaLedgerEvent{credit("fine", 80, "5"), same, other}, nil); err == nil || len(w.Ledger) != 3 {
		t.Fatalf("conflict within a phase accepted: %v %+v", err, w.Ledger)
	}
	// The identical event seen through another operation is recorded and
	// applies once.
	if _, err := mergeLedger(x, []db.RheaLedgerEvent{exec[1]}, []*RheaOp{w}); err != nil || len(x.Ledger) != 1 {
		t.Fatalf("identical event from another operation: %v %v", err, x.Ledger)
	}
	if got := ledgerLeft([]*RheaOp{w, x}, nil); got != "w=400000" {
		t.Fatalf("duplicate applied twice: %q", got)
	}
}

// storeStrandedSupply stores a supply whose ledger credits amount to the
// test MCA at a height.
func storeStrandedSupply(t *testing.T, r *withdrawRig, id, amount string, h uint64) {
	t.Helper()
	op := ledgerOp(id, db.RheaOpSupply, credit(id+"-in", h, amount))
	op.Stranded = amount
	if err := r.rig.db.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
}

// TestRheaLedgerWithdrawExec records a withdrawal exec's transfers through
// the MCA as ledger events at their receipts' blocks, and the replay takes
// the exec's draw on the plain balance from the older records.
func TestRheaLedgerWithdrawExec(t *testing.T) {
	r, op := submittedWithdraw(t)
	storeStrandedSupply(t, r, "old", "300000", 100)
	storeStrandedSupply(t, r, "mid", "400000", 200)
	r.chain.blockHeights = map[string]uint64{"b": 500}
	batchReports(r, "exectx")
	r.chain.execTree("exectx", execArgs(t, op.Relayer.SignedRequest), true,
		withdrawSteps{fee: "4750", withdrawn: "500000", sent: "1000000"})
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.eng.pollOps(tCtx)
	got := r.op(t, op.ID)
	if got.State != db.RheaStateDelivering || got.DrawnFromAccount != "500000" || len(got.Ledger) != 2 {
		t.Fatalf("exec: %s drawn %q ledger %+v (%s)", got.State, got.DrawnFromAccount, got.Ledger, got.Notes)
	}
	in, out := got.Ledger[0], got.Ledger[1]
	if !in.Credit || in.Amount != "500000" || in.Height != 500 || in.ReceiptID != "withdraw-exectx-xfer" ||
		out.Credit || out.Amount != "1000000" || out.Height != 500 || out.ReceiptID != "send-exectx" ||
		in.Key != db.RheaLedgerKey("withdraw-exectx-xfer", 0, 0, usdcTokenForTest, rheaTestMCA) {
		t.Fatalf("events %+v", got.Ledger)
	}
	all, _ := r.rig.db.RheaOps()
	// Credits first in the block: the exec's own 500000 joins last, and
	// the 1000000 out takes old, mid and 300000 of it.
	if left := ledgerLeft(all, nil); left != op.ID+"=200000" {
		t.Fatalf("records %q", left)
	}
	if left := ledgerLeft(all, height(499)); left != "mid=400000 old=300000" {
		t.Fatalf("records before the exec %q", left)
	}
}

// TestRheaLedgerMissingHeight leaves an exec unattributed while a block
// height cannot be read, across an engine restart, and records it once
// every height resolves. A refund phase with a missing height stores
// nothing and keeps the exec's events.
func TestRheaLedgerMissingHeight(t *testing.T) {
	r, op := submittedWithdraw(t)
	r.chain.blockErr = map[string]error{"b": errors.New("header unavailable")}
	batchReports(r, "exectx")
	r.chain.execTree("exectx", execArgs(t, op.Relayer.SignedRequest), true, withdrawSteps{fee: "4750", withdrawn: "1000000", sent: "600000"})
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != op.State || len(got.Ledger) != 0 || got.Stranded != "" {
		t.Fatalf("stored without heights: %s %+v (%s)", got.State, got.Ledger, got.Notes)
	}
	r.restartEngine()
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != op.State || len(got.Ledger) != 0 {
		t.Fatalf("stored without heights after a restart: %s %+v", got.State, got.Ledger)
	}
	r.chain.mtx.Lock()
	r.chain.blockErr = nil
	r.chain.mtx.Unlock()
	r.restartEngine()
	r.eng.pollOps(tCtx)
	got := r.op(t, op.ID)
	if got.State != db.RheaStateDelivering || len(got.Ledger) != 2 || got.Stranded != "400000" {
		t.Fatalf("after the heights resolve: %s %+v stranded %q (%s)", got.State, got.Ledger, got.Stranded, got.Notes)
	}

	// The refund's payout is at a block whose height is unavailable.
	r.chain.refundTree("refundtx", "600000", "", true)
	setPayoutBlock(r, "refundtx", "refundblock")
	r.chain.mtx.Lock()
	r.chain.blockErr = map[string]error{"refundblock": errors.New("header unavailable")}
	r.chain.mtx.Unlock()
	setRefunded(r, "600000", "exectx", "refundtx")
	r.eng.pollOps(tCtx)
	r.restartEngine()
	r.eng.pollOps(tCtx)
	if got = r.op(t, op.ID); got.State != intents.StatusRefunded || len(got.Ledger) != 2 || got.Stranded != "400000" {
		t.Fatalf("refund stored without its height: %s %+v stranded %q (%s)", got.State, got.Ledger, got.Stranded, got.Notes)
	}
	r.chain.mtx.Lock()
	r.chain.blockErr = nil
	r.chain.blockHeights = map[string]uint64{"refundblock": rheaTestBlockHeight - 5}
	r.chain.mtx.Unlock()
	r.restartEngine()
	r.eng.pollOps(tCtx)
	got = r.op(t, op.ID)
	if got.State != db.RheaStateStranded || len(got.Ledger) != 3 || got.Stranded != "1000000" {
		t.Fatalf("refund: %s %+v stranded %q (%s)", got.State, got.Ledger, got.Stranded, got.Notes)
	}
	if pay := got.Ledger[2]; !pay.Credit || pay.Amount != "600000" || pay.Height != rheaTestBlockHeight-5 || pay.BlockHash != "refundblock" {
		t.Fatalf("payout event %+v", pay)
	}
	all, _ := r.rig.db.RheaOps()
	if a, _ := attributedStranded(all, rheaTestMCA, usdcTokenForTest, nil); a.String() != "1000000" {
		t.Fatalf("attributed %s", a)
	}
}

// setPayoutBlock moves a refund tree's payout transfer to another block.
func setPayoutBlock(r *withdrawRig, hash, block string) {
	setReceiptBlock(r, hash, "pay-"+hash, block)
}

// setReceiptBlock moves a receipt of a scripted tree to another block.
func setReceiptBlock(r *withdrawRig, hash, receiptID, block string) {
	r.chain.mtx.Lock()
	defer r.chain.mtx.Unlock()
	var m map[string]any
	_ = json.Unmarshal(r.chain.txs[hash], &m)
	for _, o := range m["receipts_outcome"].([]any) {
		if o := o.(map[string]any); o["id"] == receiptID {
			o["block_hash"] = block
		}
	}
	r.chain.txs[hash], _ = json.Marshal(m)
}

// restartEngine replaces the rig's engine with a new one on the same
// database and chain: nothing held in memory (the height cache, backoffs)
// survives.
func (r *withdrawRig) restartEngine() {
	old := r.eng
	e := newRheaEngine(tLogger, rhea.Mainnet, r.chain, old.history, r.rig.db, r.rig.core.rheaIdentities)
	e.c, e.notify, e.oneClick, e.tickerRates, e.submitter, e.now = old.c, old.notify, old.oneClick, old.tickerRates, old.submitter, old.now
	r.rig.core.rheaEng.Store(e)
	r.eng = e
}

// TestRheaLedgerSweepPreview separates attributed STRANDED funds from
// recovered balance in a sweep preview, replaying through the block the
// balance was read at, inclusive, and records the sweep's own transfers.
// Dismissing the sweep changes no accounting.
func TestRheaLedgerSweepPreview(t *testing.T) {
	r := newSweepRig(t)
	storeStrandedSupply(t, r, "w1", "400000", 100)
	storeStrandedSupply(t, r, "w2", "100000", rheaTestBlockHeight)
	storeStrandedSupply(t, r, "w3", "50000", rheaTestBlockHeight+1)
	pv, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if pv.Attributed != "500000" || pv.Recovered != "500000" {
		t.Fatalf("preview %+v", pv)
	}
	op, err := testSweepExecute(r.rig.core, tPW, usdcTokenForTest, nil, "", 0, sweepGasFeeNEAR)
	if err != nil {
		t.Fatal(err)
	}
	r.chain.sweepSupplyMismatchTree("sweeptx", execArgs(t, op.Relayer.SignedRequest), sweepGasFeeNEAR, "1000000", "300000")
	// The transfer out lands after every record; Burrow's return a block
	// later.
	setReceiptBlock(r, "sweeptx", "res-sweeptx", "ret")
	r.chain.mtx.Lock()
	r.chain.blockHeights = map[string]uint64{"b": rheaTestBlockHeight + 5, "ret": rheaTestBlockHeight + 6}
	r.chain.mtx.Unlock()
	r.sub.mtx.Lock()
	r.sub.batches[op.Relayer.BatchID] = []*rhea.BatchRequest{{BatchID: op.Relayer.BatchID, BatchStatus: rhea.BatchComplete,
		Result: &rhea.RequestResult{TxHash: "sweeptx"}}}
	r.sub.mtx.Unlock()
	if err := r.eng.resolveSubmission(tCtx, r.op(t, op.ID)); err != nil {
		t.Fatal(err)
	}
	got := r.op(t, op.ID)
	if got.State != db.RheaStateExecuted || !got.EvidenceFinal || len(got.Ledger) != 2 {
		t.Fatalf("sweep: %s %+v (%s)", got.State, got.Ledger, got.Notes)
	}
	attributed := func() string {
		all, _ := r.rig.db.RheaOps()
		return ledgerLeft(all, nil)
	}
	// The 1000000 out took w1, w2, w3 and 450000 of unrecorded balance;
	// the 700000 returned is the sweep's own record.
	want := op.ID + "=700000"
	if got := attributed(); got != want {
		t.Fatalf("after the exec %q, want %q", got, want)
	}
	if _, err := r.rig.core.RheaDismissOp(tCtx, op.ID); err != nil {
		t.Fatal(err)
	}
	if got := attributed(); got != want {
		t.Fatalf("dismissal changed the ledger: %q", got)
	}
}

// runSweepAt executes a sweep into supply whose transfer out and Burrow's
// return land in their own blocks, at the heights given, and resolves it.
func runSweepAt(t *testing.T, r *withdrawRig, hash, amount, used string, out, back uint64) *RheaOp {
	t.Helper()
	s, err := testSweepExecute(r.rig.core, tPW, usdcTokenForTest, nil, "", 0, sweepGasFeeNEAR)
	if err != nil {
		t.Fatal(err)
	}
	r.chain.sweepSupplyMismatchTree(hash, execArgs(t, s.Relayer.SignedRequest), sweepGasFeeNEAR, amount, used)
	setReceiptBlock(r, hash, "call-"+hash, hash+"-out")
	setReceiptBlock(r, hash, "res-"+hash, hash+"-back")
	r.chain.mtx.Lock()
	if r.chain.blockHeights == nil {
		r.chain.blockHeights = make(map[string]uint64)
	}
	r.chain.blockHeights[hash+"-out"], r.chain.blockHeights[hash+"-back"] = out, back
	r.chain.mtx.Unlock()
	r.sub.mtx.Lock()
	r.sub.batches[s.Relayer.BatchID] = []*rhea.BatchRequest{{BatchID: s.Relayer.BatchID, BatchStatus: rhea.BatchComplete,
		Result: &rhea.RequestResult{TxHash: hash}}}
	r.sub.mtx.Unlock()
	if err := r.eng.resolveSubmission(tCtx, r.op(t, s.ID)); err != nil {
		t.Fatal(err)
	}
	if got := r.op(t, s.ID); got.State != db.RheaStateExecuted || len(got.Ledger) != 2 {
		t.Fatalf("sweep %s: %s %+v", hash, got.State, got.Ledger)
	}
	return s
}

// TestRheaLedgerOverlappingSweepsFlow runs two sweeps over one record
// through attribution and dismisses them in either order: what the second
// returned is all that counts, before and after the dismissals.
func TestRheaLedgerOverlappingSweepsFlow(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		r := newSweepRig(t)
		storeStrandedSupply(t, r, "old", "1000000", 100)
		s1 := runSweepAt(t, r, "firstsweep", "1000000", "300000", 200, 201)
		r.setPlainBalance("700000")
		r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
		s2 := runSweepAt(t, r, "secondsweep", "700000", "200000", 300, 301)
		check := func(when string) {
			t.Helper()
			all, _ := r.rig.db.RheaOps()
			if a, ids := attributedStranded(all, rheaTestMCA, usdcTokenForTest, nil); a.String() != "500000" || len(ids) != 1 || ids[0] != s2.ID {
				t.Fatalf("reverse %t, %s: %s %v", reverse, when, a, ids)
			}
		}
		check("before dismissal")
		ids := []string{s1.ID, s2.ID}
		if reverse {
			ids[0], ids[1] = ids[1], ids[0]
		}
		for _, id := range ids {
			if _, err := r.rig.core.RheaDismissOp(tCtx, id); err != nil {
				t.Fatal(err)
			}
		}
		check("after dismissal")
	}
}

// TestRheaLedgerLateEarlierWithdrawal attributes a withdrawal's exec only
// after a later sweep was signed and executed: the withdrawal's transfers
// sit at their own block, below the sweep's, whatever order the two are
// attributed in.
func TestRheaLedgerLateEarlierWithdrawal(t *testing.T) {
	r := newSweepRig(t)
	storeStrandedSupply(t, r, "old", "1000000", 100)
	w, err := testWithdrawExecute(r.rig.core, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750")
	if err != nil {
		t.Fatal(err)
	}
	// The withdrawal's nonce is consumed, its exec not yet found.
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	if err := r.eng.resolveSubmission(tCtx, w); err != nil {
		t.Fatal(err)
	}
	if got := r.op(t, w.ID); got.State != db.RheaStateNonceConsumedUnattributed {
		t.Fatalf("withdrawal %s", got.State)
	}
	r.chain.execTree("earliertx", execArgs(t, w.Relayer.SignedRequest), true, withdrawSteps{fee: "4750", withdrawn: "800000", sent: "1000000"})
	r.chain.mtx.Lock()
	r.chain.blockHeights = map[string]uint64{"b": 150}
	r.chain.mtx.Unlock()
	r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "earliertx")
	acct, err := r.rig.db.RheaAccount(rhea.Mainnet.AccountManager, 1, string(r.id))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.eng.walkNonces(tCtx, acct, 91); err != nil {
		t.Fatal(err)
	}
	r.setPlainBalance("800000")
	// The sweep executes and is attributed first.
	s := runSweepAt(t, r, "latersweeptx", "800000", "300000", 300, 301)
	r.eng.clearAttributionBackoff(w.ID)
	if err := r.eng.resolveSubmission(tCtx, r.op(t, w.ID)); err != nil {
		t.Fatal(err)
	}
	if got := r.op(t, w.ID); got.DrawnFromAccount != "200000" || len(got.Ledger) != 2 || got.Ledger[0].Height != 150 {
		t.Fatalf("withdrawal: drawn %s ledger %+v (%s)", got.DrawnFromAccount, got.Ledger, got.State)
	}
	all, _ := r.rig.db.RheaOps()
	if a, ids := attributedStranded(all, rheaTestMCA, usdcTokenForTest, nil); a.String() != "500000" || len(ids) != 1 || ids[0] != s.ID {
		t.Fatalf("attributed %s %v", a, ids)
	}
	// As of the block before the sweep, the withdrawal's exec had left
	// 800000 in the account.
	if a, _ := attributedStranded(all, rheaTestMCA, usdcTokenForTest, height(299)); a.String() != "800000" {
		t.Fatalf("before the sweep: %s", a)
	}
}

// TestRheaLedgerEventKeys gives each transfer item its own identity: two
// logs in one receipt and two items in one log are four events, a
// transfer that does not touch the MCA, another token's, and one from the
// MCA to itself are none, and a receipt outside the subtree is skipped.
func TestRheaLedgerEventKeys(t *testing.T) {
	r := newWithdrawRig(t)
	two, _ := json.Marshal(map[string]any{"standard": "nep141", "version": "1.0.0", "event": "ft_transfer", "data": []any{
		map[string]any{"old_owner_id": rhea.Mainnet.Burrow, "new_owner_id": rheaTestMCA, "amount": "3"},
		map[string]any{"old_owner_id": rheaTestMCA, "new_owner_id": "someone.near", "amount": "4"},
	}})
	r.chain.synthTx("keystx", rhea.Mainnet.Relayer, rheaTestMCA, "exec", nil, true,
		synthReceipt{id: "x1", parent: "r-keystx", predecessor: rheaTestMCA, receiver: usdcTokenForTest, method: "ft_transfer", logs: []string{
			nep141Log(rheaTestMCA, "someone.near", "1"),
			nep141Log(rhea.Mainnet.Burrow, rheaTestMCA, "2"),
			"EVENT_JSON:" + string(two),
			nep141Log(rhea.Mainnet.Burrow, "someone.near", "9"),
			nep141Log(rheaTestMCA, rheaTestMCA, "9"),
		}},
		synthReceipt{id: "x2", parent: "r-keystx", predecessor: rheaTestMCA, receiver: "usdt.tether-token.near", method: "ft_transfer",
			logs: []string{nep141Log(rheaTestMCA, "someone.near", "9")}},
		synthReceipt{id: "outside", parent: "tx", predecessor: rheaTestMCA, receiver: usdcTokenForTest, method: "ft_transfer",
			logs: []string{nep141Log(rheaTestMCA, "someone.near", "9")}})
	raw, err := r.chain.TxStatus(tCtx, "keystx", rhea.Mainnet.Relayer, "")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := rhea.DecodeTxTree(raw)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := r.eng.ledgerEvents(tCtx, tree, tree.Subtree("r-keystx"), usdcTokenForTest, rheaTestMCA)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range evs {
		got = append(got, fmt.Sprintf("%s %t %s", strings.TrimSuffix(ev.Key, "/"+usdcTokenForTest+"/"+rheaTestMCA), ev.Credit, ev.Amount))
	}
	want := "x1/0/0 false 1,x1/1/0 true 2,x1/2/0 true 3,x1/2/1 false 4"
	if strings.Join(got, ",") != want {
		t.Fatalf("events %v, want %s", got, want)
	}
}

// headerChain answers block header lookups with a chosen hash and counts
// them.
type headerChain struct {
	*fakeRheaChain
	calls  int
	answer string
}

func (c *headerChain) BlockByHash(ctx context.Context, hash string) (*nearrpc.BlockHeader, error) {
	c.calls++
	h, err := c.fakeRheaChain.BlockByHash(ctx, hash)
	if err == nil && c.answer != "" {
		h.Hash = c.answer
	}
	return h, err
}

// TestRheaBlockHeight takes a height only from a header whose hash is the
// one requested, and caches it by hash.
func TestRheaBlockHeight(t *testing.T) {
	r := newWithdrawRig(t)
	c := &headerChain{fakeRheaChain: r.chain, answer: "other"}
	r.eng.chain = c
	if _, err := r.eng.blockHeight(tCtx, "wanted"); err == nil {
		t.Fatal("height taken from another block's header")
	}
	c.answer = ""
	r.chain.blockHeights = map[string]uint64{"wanted": 77}
	for range 3 {
		if h, err := r.eng.blockHeight(tCtx, "wanted"); err != nil || h != 77 {
			t.Fatalf("height %d, %v", h, err)
		}
	}
	if c.calls != 2 {
		t.Fatalf("%d header lookups, want 2 (the refused one, then one cached)", c.calls)
	}
	// A zero height is refused.
	r.chain.blockHeights["zero"] = 0
	if _, err := r.eng.blockHeight(tCtx, "zero"); err == nil {
		t.Fatal("zero height accepted")
	}
}

// TestRheaLedgerConflictFastPath reattributes an EXECUTED sweep whose final
// tree now places Burrow's return in another block, with the same keys,
// amounts and summary: the no-op shortcut compares whole events, so the
// conflict is refused and the ledger is unchanged.
func TestRheaLedgerConflictFastPath(t *testing.T) {
	r := newSweepRig(t)
	op := runSweepAt(t, r, "sweeptx", "1000000", "300000", 100, 101)
	before := r.op(t, op.ID).Ledger
	setReceiptBlock(r, "sweeptx", "res-sweeptx", "changed-return-block")
	r.chain.mtx.Lock()
	r.chain.blockHeights["changed-return-block"] = 102
	r.chain.mtx.Unlock()
	r.eng.clearAttributionBackoff(op.ID)
	err := r.eng.reattributeSweep(tCtx, r.op(t, op.ID))
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflicting final receipt accepted: %v", err)
	}
	if got := r.op(t, op.ID); len(got.Ledger) != len(before) || got.Ledger[1] != before[1] || got.State != db.RheaStateExecuted {
		t.Fatalf("ledger changed: %+v, was %+v", got.Ledger, before)
	}
	// The unchanged tree is still a no-op.
	setReceiptBlock(r, "sweeptx", "res-sweeptx", "sweeptx-back")
	r.eng.clearAttributionBackoff(op.ID)
	if err := r.eng.reattributeSweep(tCtx, r.op(t, op.ID)); err != nil {
		t.Fatalf("unchanged tree: %v", err)
	}
}

// TestRheaLedgerSweepRefund attributes a sweep's refunded 1Click leg: the
// exec's transfer out and the payout's transfer in, each at its block.
func TestRheaLedgerSweepRefund(t *testing.T) {
	r := newSweepRig(t)
	r.chain.blockHeights = map[string]uint64{"b": 100, "payout-block": 200}
	op, err := testSweepExecute(r.rig.core, tPW, usdcTokenForTest, sweepDest(), "", 4950000, sweepOutFee)
	if err != nil {
		t.Fatal(err)
	}
	batchReports(r, "sweeptx")
	r.chain.sweepOutTree("sweeptx", execArgs(t, op.Relayer.SignedRequest), sweepOutFee, "1000000", false)
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != db.RheaStateDelivering || len(got.Ledger) != 1 || got.Ledger[0].Credit {
		t.Fatalf("after the exec %s %+v (%s)", got.State, got.Ledger, got.Notes)
	}
	r.chain.refundTree("refundtx", "700000", "", true)
	setPayoutBlock(r, "refundtx", "payout-block")
	setRefunded(r, "700000", "sweeptx", "refundtx")
	for range 3 {
		r.eng.pollOps(tCtx)
	}
	got := r.op(t, op.ID)
	if got.State != db.RheaStateStranded || len(got.Ledger) != 2 || !got.Ledger[1].Credit || got.Ledger[1].Height != 200 {
		t.Fatalf("sweep refund %s %+v (%s)", got.State, got.Ledger, got.Notes)
	}
	all, _ := r.rig.db.RheaOps()
	if a, _ := attributedStranded(all, rheaTestMCA, usdcTokenForTest, nil); a.String() != "700000" {
		t.Fatalf("refunded sweep: %s attributed", a)
	}
	if a, _ := attributedStranded(all, rheaTestMCA, usdcTokenForTest, height(199)); a.Sign() != 0 {
		t.Fatalf("refund counted before its payout: %s", a)
	}
}

// TestRheaLedgerPreviewClamp never shows more attributed than the balance
// read: a debit outside the wallet's view leaves the ledger above it.
func TestRheaLedgerPreviewClamp(t *testing.T) {
	r := newSweepRig(t)
	storeStrandedSupply(t, r, "big", "1500000", 100)
	pv, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if pv.Balance != "1000000" || pv.Attributed != "1000000" || pv.Recovered != "0" {
		t.Fatalf("preview %+v", pv)
	}
}
