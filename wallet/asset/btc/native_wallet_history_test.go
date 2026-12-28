//go:build !harness

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package btc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/txdb"
	"github.com/btcsuite/btcd/wire"
)

// syncedAt is the chain state of a wallet synced at height h after its
// connection's rescan.
func syncedAt(h int32) chainState {
	return chainState{localTip: h, targetTip: h, backendSynced: true, rescanDone: true, syncedTo: h}
}

// testChain feeds a wallet's history gate and SyncStatus a chain state the
// test sets, and counts the reads.
type testChain struct {
	st    atomic.Pointer[chainState]
	reads atomic.Int64
	// refuseOnce makes the next read report the state in it, once.
	refuseOnce atomic.Pointer[chainState]
}

func (c *testChain) set(st chainState) { c.st.Store(&st) }

func (c *testChain) read() (chainState, bool) {
	c.reads.Add(1)
	if once := c.refuseOnce.Swap(nil); once != nil {
		return *once, true
	}
	return *c.st.Load(), true
}

// historyWallet is an offline wallet whose history passes run against its own
// transaction store under a chain state the test controls, with its notes on
// a channel the test reads.
type historyWallet struct {
	*NativeWallet
	db    *snapshotHookDB
	chain *testChain
	notes chan asset.WalletNotification
	// viewHook, when set, runs after each database read, like db.afterView,
	// but can be set while other goroutines read the database.
	viewHook atomic.Pointer[func()]
}

func newHistoryWallet(t *testing.T, st chainState) *historyWallet {
	t.Helper()
	w, db := newScanFloorWallet(t, 0)
	notes := make(chan asset.WalletNotification, 256)
	w.emit = asset.NewWalletEmitter(notes, BipID, tLogger)
	chain := new(testChain)
	chain.set(st)
	w.chainStateFn = chain.read
	hw := &historyWallet{NativeWallet: w, db: db, chain: chain, notes: notes}
	db.afterView = func() {
		if f := hw.viewHook.Load(); f != nil {
			(*f)()
		}
	}
	return hw
}

// connect makes a connection under ctx current, as Connect does.
func (w *historyWallet) connect(ctx context.Context) *walletConn {
	conn := &walletConn{ctx: ctx}
	w.lifeMtx.Lock()
	w.conn = conn
	w.lifeMtx.Unlock()
	return conn
}

// setHistoryIntervals sets the watcher's poll interval and retry cap for the
// test.
func setHistoryIntervals(t *testing.T, poll, retryMax time.Duration) {
	t.Helper()
	oldPoll, oldMax := historyPollInterval, historyRetryMax
	historyPollInterval, historyRetryMax = poll, retryMax
	t.Cleanup(func() { historyPollInterval, historyRetryMax = oldPoll, oldMax })
}

// startWatcher runs the history watcher until the returned stop is called or
// the test ends. stop returns once the watcher has returned.
func (w *historyWallet) startWatcher(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(tCtx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.historyWatcher(ctx)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	t.Cleanup(stop)
	return stop
}

// waitFor polls cond until it holds or five seconds pass.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// drainNotes returns the routes of the notes sent so far, and the transaction
// notes among them.
func (w *historyWallet) drainNotes(t *testing.T) (routes []string, txNotes []*asset.TransactionNote) {
	t.Helper()
	for len(w.notes) > 0 {
		n := <-w.notes
		if tn, ok := n.(*asset.TransactionNote); ok {
			txNotes = append(txNotes, tn)
		}
		b, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		var r struct{ Route string }
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		routes = append(routes, r.Route)
	}
	return routes, txNotes
}

// guardIdle reports whether no history pass holds the guard.
func (w *historyWallet) guardIdle() bool {
	g := &w.txHistorySync
	g.mtx.Lock()
	defer g.mtx.Unlock()
	return !g.busy
}

// onlyHistorySynced fails the test unless the routes are exactly one
// transactionHistorySynced note.
func onlyHistorySynced(t *testing.T, what string, routes []string) {
	t.Helper()
	if len(routes) != 1 || routes[0] != "transactionHistorySynced" {
		t.Fatalf("%s sent %v; want only transactionHistorySynced", what, routes)
	}
}

// blockedView makes the wallet's next database read wait, once it has
// finished, until release is closed. snapped is closed when the read is
// waiting, and done is set when it has stopped waiting.
func (w *historyWallet) blockedView() (snapped, release chan struct{}, done *atomic.Bool) {
	snapped, release, done = make(chan struct{}), make(chan struct{}), new(atomic.Bool)
	var once sync.Once
	w.db.afterView = func() {
		once.Do(func() {
			close(snapped)
			<-release
			done.Store(true)
		})
	}
	return snapped, release, done
}

// TestListSinceBlockRows checks the rows the history import reads: an unmined
// transaction's rows carry no block height, a mined one's carry its height,
// a received output spent later yields only its receive row, and a self-send
// yields its send row before its receive row.
func TestListSinceBlockRows(t *testing.T) {
	w, _ := newScanFloorWallet(t, 0)
	blockTime := time.Unix(1_700_000_000, 0)
	unmined := storeTx(t, w, fundingTx(2, 70_000), 0, blockTime, map[uint32]bool{0: false})
	selfFunding := storeTx(t, w, fundingTx(3, 100_000), 51, blockTime, map[uint32]bool{0: false})
	selfSend := storeTx(t, w, spendingTx(selfFunding,
		&wire.TxOut{Value: 99_500, PkScript: testPkScript(0x79)},
	), 56, blockTime, map[uint32]bool{0: false})

	rows, err := w.btcw.ListSinceBlock(0, -1, 60)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		category string
		height   *int32
	}
	byTx := make(map[string][]row)
	for _, r := range rows {
		byTx[r.TxID] = append(byTx[r.TxID], row{r.Category, r.BlockHeight})
	}
	show := func(rs []row) string {
		var s string
		for _, r := range rs {
			if r.height == nil {
				s += fmt.Sprintf("[%s nil]", r.category)
			} else {
				s += fmt.Sprintf("[%s %d]", r.category, *r.height)
			}
		}
		return s
	}

	if got := byTx[unmined.Hash.String()]; len(got) != 1 || got[0].category != "receive" || got[0].height != nil {
		t.Errorf("unmined receive rows = %s; want one receive with a nil height", show(got))
	}
	type want struct {
		category string
		height   int32
	}
	for _, tt := range []struct {
		what string
		txid string
		want []want
	}{
		{"receive spent by a self-send", selfFunding.Hash.String(), []want{{"receive", 51}}},
		{"self-send", selfSend.Hash.String(), []want{{"send", 56}, {"receive", 56}}},
	} {
		got := byTx[tt.txid]
		ok := len(got) == len(tt.want)
		for i := 0; ok && i < len(got); i++ {
			ok = got[i].category == tt.want[i].category && got[i].height != nil && *got[i].height == tt.want[i].height
		}
		if !ok {
			t.Errorf("%s rows = %s, want %v", tt.what, show(got), tt.want)
		}
	}
}

// TestSyncStatusHistory: SyncStatus reports synced only when the chain is
// processed to the tip after the connection's rescan and the first history
// scan has completed. A wallet with no transaction database is synced with
// the chain alone. Equal heights before the rescan has finished are not
// synced.
func TestSyncStatusHistory(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	ss, err := w.SyncStatus()
	if err != nil || ss.Synced || ss.Blocks != 60 || ss.TargetHeight != 60 {
		t.Fatalf("chain synced, no scan yet: %+v, %v; want not synced at 60", ss, err)
	}

	w.scanNewTransactions(tCtx, 60, 0)
	if ss, _ = w.SyncStatus(); !ss.Synced {
		t.Fatalf("after the first scan: %+v; want synced", ss)
	}

	beforeLatch := syncedAt(60)
	beforeLatch.rescanDone = false
	w.chain.set(beforeLatch)
	if ss, _ = w.SyncStatus(); ss.Synced {
		t.Fatalf("heights equal before the rescan finished: %+v; want not synced", ss)
	}

	w.chain.set(syncedAt(60))
	w.receiveTxLastQuery.Store(0)
	w.txdb = nil
	if ss, _ = w.SyncStatus(); !ss.Synced {
		t.Fatalf("no transaction database: %+v; want synced", ss)
	}
}

// TestHistoryFirstPassWithoutBlock: the watcher runs a connection's first
// pass when the chain gate opens, with no block attached. While the wallet's
// heights are equal but its rescan has not finished, no pass runs. The first
// pass imports the stored history silently, then a later pass for a new block
// announces the transaction it imports, final.
func TestHistoryFirstPassWithoutBlock(t *testing.T) {
	setHistoryIntervals(t, time.Millisecond, 4*time.Millisecond)
	beforeLatch := syncedAt(60)
	beforeLatch.rescanDone = false
	w := newHistoryWallet(t, beforeLatch)
	blockTime := time.Unix(1_700_000_000, 0)
	restored := storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, blockTime, map[uint32]bool{0: false})

	w.resetHistoryForConnect()
	stop := w.startWatcher(t)
	waitFor(t, "the watcher to poll the shut gate", func() bool { return w.chain.reads.Load() >= 10 })
	if n := w.scanStarts.Load(); n != 0 {
		t.Fatalf("%d scans ran before the rescan finished", n)
	}
	if ss, _ := w.SyncStatus(); ss.Synced {
		t.Fatal("synced before the rescan finished")
	}

	w.chain.set(syncedAt(60))
	waitFor(t, "the first pass", func() bool { return w.receiveTxLastQuery.Load() == 60 && !w.historyOwed() })
	stop()
	if ss, _ := w.SyncStatus(); !ss.Synced {
		t.Fatal("not synced after the first pass")
	}
	got := historyRow(t, w.NativeWallet, restored.Hash.String())
	if !got.Confirmed || got.BlockNumber != 50 || got.Timestamp != uint64(blockTime.Unix()) {
		t.Fatalf("restored receive = %+v; want final at 50 with its block time", got)
	}
	routes, _ := w.drainNotes(t)
	onlyHistorySynced(t, "the first pass", routes)

	live := storeTx(t, w.NativeWallet, fundingTx(2, 30_000), 61, blockTime.Add(time.Minute), map[uint32]bool{0: false})
	w.chain.set(syncedAt(61))
	w.syncTxHistory(tCtx) // as blockLoop does for the new block
	_, txNotes := w.drainNotes(t)
	if len(txNotes) != 1 || txNotes[0].Transaction.ID != live.Hash.String() ||
		!txNotes[0].Transaction.Confirmed || txNotes[0].Transaction.BlockNumber != 61 {
		t.Fatalf("live import notes = %+v; want one note for %s, final at 61", txNotes, live.Hash)
	}
}

// TestHistoryPassUsesWalletHeight: a pass takes its tip from the wallet's
// synced height in its own gate check, not from the request. A request from
// handleUnminedTxChange, which used to carry the height it read before the
// gate (here the offline wallet's SyncedTo, 0), stores a row mined at or below
// the wallet's height final, not pending.
func TestHistoryPassUsesWalletHeight(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	mined := storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 55, time.Unix(1_700_000_000, 0), map[uint32]bool{0: false})
	w.handleUnminedTxChange(tCtx)
	got := historyRow(t, w.NativeWallet, mined.Hash.String())
	if !got.Confirmed || got.BlockNumber != 55 {
		t.Fatalf("row = %+v; want final at 55", got)
	}
	if _, pending := w.pendingTxs[mined.Hash]; pending {
		t.Fatal("row mined below the wallet's height is pending")
	}
	if c := w.receiveTxLastQuery.Load(); c != 60 {
		t.Fatalf("cursor = %d, want the wallet's height 60", c)
	}
}

// TestHistoryDebtSurvivesPaidRerun: a debt is marked; the pass that pays it
// takes its snapshot; a late credit then arms the floor at 40 and requests a
// rerun; the pass completes; the rerun meets a shut gate. The pass that
// completed began before the rerun's refusal, so the refusal's debt stays owed
// with the floor still armed, and the watcher's next pass records the late
// credit.
func TestHistoryDebtSurvivesPaidRerun(t *testing.T) {
	setHistoryIntervals(t, time.Millisecond, 4*time.Millisecond)
	w := newHistoryWallet(t, syncedAt(60))
	blockTime := time.Unix(1_700_000_000, 0)
	first := storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, blockTime, map[uint32]bool{0: false})

	w.markOwed()
	if w.histRequested.Load() != 1 {
		t.Fatalf("requested = %d, want 1", w.histRequested.Load())
	}
	var late string
	var hook sync.Once
	w.db.afterView = func() {
		hook.Do(func() {
			late = storeTx(t, w.NativeWallet, fundingTx(2, 40_000), 40, blockTime, map[uint32]bool{0: false}).Hash.String()
			w.armScanFloor(40)
			shut := syncedAt(60)
			shut.syncedTo = 59 // a header arrived before its block was processed
			w.chain.set(shut)
			w.syncTxHistory(tCtx) // the late credit's request, taken as a rerun
		})
	}
	w.syncTxHistory(tCtx)
	w.db.afterView = nil

	if late == "" {
		t.Fatal("the pass took no snapshot")
	}
	if !recorded(w.NativeWallet, first.Hash.String()) || recorded(w.NativeWallet, late) {
		t.Fatalf("after the pass: first recorded = %t, late = %t; want true, false",
			recorded(w.NativeWallet, first.Hash.String()), recorded(w.NativeWallet, late))
	}
	if c, r := w.histCompleted.Load(), w.histRequested.Load(); c != 1 || r != 2 {
		t.Fatalf("completed %d, requested %d; want 1, 2", c, r)
	}
	if !w.historyOwed() {
		t.Fatal("the refused rerun's debt was lost")
	}
	if f := w.scanFloor.Load(); f != 40 {
		t.Fatalf("floor = %d, want 40", f)
	}

	w.chain.set(syncedAt(60))
	stop := w.startWatcher(t)
	waitFor(t, "the late credit to be recorded", func() bool {
		return recorded(w.NativeWallet, late) && !w.historyOwed()
	})
	stop()
	if f := w.scanFloor.Load(); f != 0 {
		t.Fatalf("floor still armed at %d", f)
	}
}

// TestHistoryShortGateRefusal: a block's request that meets the gate shut for
// a single read, far shorter than the poll interval, is still paid. The
// watcher, idle with nothing owed, is woken by the refusal's debt, not by
// polling, which here is an hour apart.
func TestHistoryShortGateRefusal(t *testing.T) {
	setHistoryIntervals(t, time.Hour, time.Hour)
	w := newHistoryWallet(t, syncedAt(60))
	w.resetHistoryForConnect()
	w.syncTxHistory(tCtx) // the connection's first pass, paid before the watcher starts
	if w.receiveTxLastQuery.Load() != 60 || w.historyOwed() {
		t.Fatal("the first pass did not complete")
	}
	w.startWatcher(t)

	blockTime := time.Unix(1_700_000_000, 0)
	newTx := storeTx(t, w.NativeWallet, fundingTx(5, 20_000), 61, blockTime, map[uint32]bool{0: false})
	shut := syncedAt(61)
	shut.syncedTo = 60 // the header of 61 is in, its block not yet processed
	w.chain.refuseOnce.Store(&shut)
	w.chain.set(syncedAt(61))
	reqBefore := w.histRequested.Load()
	w.syncTxHistory(tCtx) // the block's request: refused once
	// The watcher may pay the debt at once; the refusal must have marked it.
	req := w.histRequested.Load()
	if req <= reqBefore {
		t.Fatal("the refusal owes no pass")
	}

	waitFor(t, "the refused request's pass", func() bool {
		return recorded(w.NativeWallet, newTx.Hash.String()) && w.histCompleted.Load() >= req
	})
}

// TestHistoryFailedScanOwes: a block's pass whose read fails while nothing is
// owed records a debt, so the watcher retries it instead of leaving the block
// to the next one.
func TestHistoryFailedScanOwes(t *testing.T) {
	setHistoryIntervals(t, time.Millisecond, 4*time.Millisecond)
	w := newHistoryWallet(t, syncedAt(60))
	w.scanNewTransactions(tCtx, 60, 0)
	if w.historyOwed() {
		t.Fatal("owed after a completed scan with nothing requested")
	}
	newTx := storeTx(t, w.NativeWallet, fundingTx(6, 10_000), 61, time.Unix(1_700_000_000, 0), map[uint32]bool{0: false})
	w.chain.set(syncedAt(61))
	var failed atomic.Bool
	w.db.beforeView = func() error {
		if failed.CompareAndSwap(false, true) {
			return errors.New("test read failure")
		}
		return nil
	}
	if out := w.syncTxHistory(tCtx); out != passReadFailed { // the block's request; its read fails
		t.Fatalf("outcome = %d, want passReadFailed", out)
	}
	if !w.historyOwed() {
		t.Fatal("not owed after a failed read")
	}
	w.startWatcher(t)
	waitFor(t, "the retried pass", func() bool {
		return recorded(w.NativeWallet, newTx.Hash.String()) && !w.historyOwed()
	})
}

// TestHistoryRetryBackoff: a scan whose read keeps failing leaves the debt
// owed and the floor armed, and the watcher retries it with a doubling delay,
// so the number of reads stays small; a flood of refused requests does not
// shorten the delay. Once the watcher is cancelled it reads no more.
func TestHistoryRetryBackoff(t *testing.T) {
	setHistoryIntervals(t, 2*time.Millisecond, 16*time.Millisecond)
	w := newHistoryWallet(t, syncedAt(60))
	var views atomic.Int64
	w.db.beforeView = func() error {
		views.Add(1)
		return errors.New("test read failure")
	}
	w.resetHistoryForConnect()
	w.armScanFloor(40) // as a credit below the cursor would

	start := time.Now()
	stop := w.startWatcher(t)
	var marks int
	flood := func(until func() bool) {
		for !until() {
			w.markOwed() // a refused request, owing a pass and waking the watcher
			marks++
			time.Sleep(100 * time.Microsecond)
		}
	}
	deadline := start.Add(5 * time.Second)
	flood(func() bool { return views.Load() >= 6 || time.Now().After(deadline) })
	flood(func() bool { return time.Since(start) >= 300*time.Millisecond })
	stop()
	elapsed := time.Since(start)
	n := views.Load()
	// Delays of 2, 4 and 8 ms, then 16 ms each, allow about elapsed/16ms + 4
	// reads. Polling at the 2 ms interval would give elapsed/2ms, and a read
	// per mark would give marks.
	if limit := int64(elapsed/(16*time.Millisecond)) + 8; n < 6 || n > limit {
		t.Fatalf("%d reads in %v of failures with %d marks; want 6 to %d", n, elapsed, marks, limit)
	}
	if !w.historyOwed() {
		t.Fatal("debt cleared by failing scans")
	}
	if f := w.scanFloor.Load(); f != 40 {
		t.Fatalf("floor = %d after failing scans, want 40", f)
	}
	time.Sleep(50 * time.Millisecond)
	if after := views.Load(); after != n {
		t.Fatalf("%d reads after the watcher was cancelled", after-n)
	}
}

// TestHistoryGatePollNotShortenedByWakes: while a pass is owed and the gate is
// shut, the watcher checks the gate once per poll interval, however many
// refused requests wake it.
func TestHistoryGatePollNotShortenedByWakes(t *testing.T) {
	setHistoryIntervals(t, 10*time.Millisecond, 10*time.Millisecond)
	shut := syncedAt(60)
	shut.backendSynced = false
	w := newHistoryWallet(t, shut)
	w.resetHistoryForConnect()
	start := time.Now()
	stop := w.startWatcher(t)
	var marks int
	for time.Since(start) < 200*time.Millisecond || w.chain.reads.Load() < 3 {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the watcher did not poll the gate")
		}
		w.markOwed()
		marks++
		time.Sleep(100 * time.Microsecond)
	}
	stop()
	elapsed := time.Since(start)
	n := w.chain.reads.Load()
	if limit := int64(elapsed/(10*time.Millisecond)) + 5; n < 3 || n > limit {
		t.Fatalf("%d gate checks in %v with %d wakes; want 3 to %d, one per poll interval", n, elapsed, marks, limit)
	}
}

// TestHistoryBusyGuardPolls: a request the watcher makes while another pass
// holds the guard is taken as a rerun, which is no failure: the watcher
// retries at the poll interval instead of doubling its delay. When that
// rerun meets a shut gate, the watcher pays the debt soon after the gate
// opens.
func TestHistoryBusyGuardPolls(t *testing.T) {
	setHistoryIntervals(t, 2*time.Millisecond, time.Hour)
	w := newHistoryWallet(t, syncedAt(60))
	w.resetHistoryForConnect()
	snapped, release, _ := w.blockedView()
	var releaseOnce sync.Once
	releasePass := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releasePass) // after the watcher stops, also on failure
	passDone := make(chan struct{})
	go func() {
		defer close(passDone)
		w.syncTxHistory(tCtx) // a block's pass, holding the guard
	}()
	<-snapped

	reads0 := w.chain.reads.Load()
	start := time.Now()
	w.startWatcher(t)
	// One gate check per 2 ms poll reaches 20 in about 40 ms. A delay
	// doubling from 2 ms needs about 35 minutes for 20.
	for w.chain.reads.Load()-reads0 < 20 {
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("%d gate checks in %v with the guard busy; want the poll interval, not a doubling delay",
				w.chain.reads.Load()-reads0, elapsed)
		}
		time.Sleep(time.Millisecond)
	}

	shut := syncedAt(60)
	shut.syncedTo = 59
	w.chain.set(shut) // the rerun meets a shut gate
	releasePass()
	<-passDone
	if !w.historyOwed() {
		t.Fatal("the refused rerun owes no pass")
	}
	w.chain.set(syncedAt(60))
	waitFor(t, "the debt to be paid", func() bool { return !w.historyOwed() })
}

// TestHistoryRetryDroppedOnProgress: a retry delay after a failed read ends
// once the history moves on: another pass completes and pays the debt, or a
// Rescan starts a new generation. A debt renewed after the payment, a debt
// the completed pass did not pay, or the first pass after the Rescan, does not
// wait out the old delay.
func TestHistoryRetryDroppedOnProgress(t *testing.T) {
	for _, tt := range []struct {
		name     string
		progress func(t *testing.T, w *historyWallet)
	}{
		{"paid then renewed", func(t *testing.T, w *historyWallet) {
			if out := w.syncTxHistory(tCtx); out != passCompleted {
				t.Fatalf("paying pass outcome = %d", out)
			}
			if w.historyOwed() {
				t.Fatal("the paying pass left a debt")
			}
			w.markOwed()
		}},
		{"completed with a debt left", func(t *testing.T, w *historyWallet) {
			// A debt marked after this pass began outlives it, and nothing
			// marks another: the completion alone ends the delay.
			var hook sync.Once
			markLate := func() {
				hook.Do(func() {
					w.markOwed()
					// Let the watcher take this wake-up, find no progress
					// and go back to its delay before the pass completes.
					waitFor(t, "the watcher to take the wake-up", func() bool { return len(w.histWake) == 0 })
					time.Sleep(20 * time.Millisecond)
				})
			}
			w.viewHook.Store(&markLate)
			reqBefore := w.histRequested.Load()
			if out := w.syncTxHistory(tCtx); out != passCompleted {
				t.Fatalf("pass outcome = %d", out)
			}
			w.viewHook.Store(nil)
			// The watcher may already have paid the late debt through a
			// rerun; the debt must have been marked past this pass.
			if req, done := w.histRequested.Load(), w.histCompleted.Load(); req <= reqBefore || done < reqBefore {
				t.Fatalf("requested %d, completed %d after the pass; want requested past %d", req, done, reqBefore)
			}
		}},
		{"rescan", func(t *testing.T, w *historyWallet) {
			conn := w.connect(tCtx)
			if err := w.withHistoryReset(conn, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The first retry delay after a failed read is the poll interval.
			setHistoryIntervals(t, time.Hour, time.Hour)
			w := newHistoryWallet(t, syncedAt(60))
			var failed atomic.Bool
			w.db.beforeView = func() error {
				if failed.CompareAndSwap(false, true) {
					return errors.New("test read failure")
				}
				return nil
			}
			w.resetHistoryForConnect()
			w.startWatcher(t)
			waitFor(t, "the watcher's read to fail", failed.Load)
			waitFor(t, "the failed pass to release the guard", w.guardIdle)
			time.Sleep(20 * time.Millisecond) // into the hour's delay

			// Each case leaves a debt that only the watcher's next pass pays.
			tt.progress(t, w)
			waitFor(t, "the watcher's next pass", func() bool {
				return w.receiveTxLastQuery.Load() == 60 && !w.historyOwed()
			})
		})
	}
}

// TestRescanFencesPass: a Rescan that starts while a pass is between its
// snapshot and its cursor store waits for that pass before it restarts the
// wallet, and the pass, overtaken, stores no cursor, sends no history note and
// does not count as completed. Reopening owes a pass, and the watcher's next
// pass is a full one that rediscovers history below the old cursor without a
// note for each row.
func TestRescanFencesPass(t *testing.T) {
	setHistoryIntervals(t, time.Millisecond, 4*time.Millisecond)
	w := newHistoryWallet(t, syncedAt(60))
	conn := w.connect(tCtx)
	blockTime := time.Unix(1_700_000_000, 0)
	storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, blockTime, map[uint32]bool{0: false})
	w.resetHistoryForConnect()
	if out := w.syncTxHistory(tCtx); out != passCompleted {
		t.Fatalf("first pass outcome = %d", out)
	}
	w.drainNotes(t)
	completed := w.histCompleted.Load()

	newTx := storeTx(t, w.NativeWallet, fundingTx(2, 50_000), 61, blockTime, map[uint32]bool{0: false})
	w.chain.set(syncedAt(61))
	snapped, release, hookDone := w.blockedView()
	passDone := make(chan struct{})
	go func() {
		defer close(passDone)
		w.syncTxHistory(tCtx)
	}()
	<-snapped

	var rediscovered string
	restarted := make(chan error, 1)
	resetDone := make(chan error, 1)
	go func() {
		resetDone <- w.withHistoryReset(conn, func() error {
			switch {
			case !hookDone.Load():
				restarted <- errors.New("restart ran with the pass still in its snapshot")
			case w.receiveTxLastQuery.Load() != 0:
				restarted <- errors.New("the overtaken pass stored a cursor")
			case w.histCompleted.Load() != completed:
				restarted <- errors.New("the overtaken pass counted as completed")
			default:
				// History the restarted wallet finds, below the old cursor's
				// lookback.
				rediscovered = storeTx(t, w.NativeWallet, fundingTx(3, 30_000), 30, blockTime, map[uint32]bool{0: false}).Hash.String()
				restarted <- nil
			}
			return nil
		})
	}()
	waitFor(t, "admission to close", func() bool {
		w.histMtx.Lock()
		defer w.histMtx.Unlock()
		return w.histClosed
	})
	close(release)
	if err := <-restarted; err != nil {
		t.Fatal(err)
	}
	if err := <-resetDone; err != nil {
		t.Fatal(err)
	}
	<-passDone
	w.db.afterView = nil
	// The overtaken pass may have recorded and announced the new row before
	// the reset; it sends no history note.
	routes, txNotes := w.drainNotes(t)
	for _, r := range routes {
		if r == "transactionHistorySynced" {
			t.Fatal("the overtaken pass sent the history note")
		}
	}
	for _, n := range txNotes {
		if n.Transaction.ID != newTx.Hash.String() {
			t.Fatalf("the overtaken pass announced %s", n.Transaction.ID)
		}
	}
	if !w.historyOwed() {
		t.Fatal("reopening owes no pass")
	}

	stop := w.startWatcher(t)
	waitFor(t, "the full pass after the reopen", func() bool {
		return w.receiveTxLastQuery.Load() == 61 && !w.historyOwed()
	})
	stop()
	routes, _ = w.drainNotes(t)
	onlyHistorySynced(t, "the pass after the Rescan", routes)
	if !recorded(w.NativeWallet, rediscovered) {
		t.Fatal("the full pass did not record the rediscovered history")
	}
}

// TestRescanReopenMarksFirst: the debt that reopening owes precedes every scan
// of the new generation, so a failed first scan after a Rescan leaves a debt
// one past its own start.
func TestRescanReopenMarksFirst(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	conn := w.connect(tCtx)
	if err := w.withHistoryReset(conn, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if r := w.histRequested.Load(); r != 1 {
		t.Fatalf("requested = %d after the reopen, want 1", r)
	}
	w.db.beforeView = func() error { return errors.New("test read failure") }
	if out := w.syncTxHistory(tCtx); out != passReadFailed {
		t.Fatalf("outcome = %d, want passReadFailed", out)
	}
	if r := w.histRequested.Load(); r < 2 || !w.historyOwed() {
		t.Fatalf("requested = %d, owed = %t after the failed scan; want >= 2, true", r, w.historyOwed())
	}
}

// TestRescanAbandonedOnDisconnect: a connection that ends while Rescan waits
// for a pass is torn down without the restart: the restart never runs, so it
// touches neither the unloaded wallet nor the next connection's. The Rescan
// returns an error, history is not dropped, admission reopens, and the next
// connection owes its full pass.
func TestRescanAbandonedOnDisconnect(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, time.Unix(1_700_000_000, 0), map[uint32]bool{0: false})
	w.resetHistoryForConnect()
	w.syncTxHistory(tCtx)
	ctx1, cancel1 := context.WithCancel(tCtx)
	conn1 := w.connect(ctx1)

	hist := new(sync.WaitGroup)
	snapped, release, _ := w.blockedView()
	hist.Add(1)
	go func() {
		defer hist.Done()
		w.syncTxHistory(ctx1)
	}()
	<-snapped

	var restarts atomic.Int32
	resetDone := make(chan error, 1)
	go func() {
		resetDone <- w.withHistoryReset(conn1, func() error {
			restarts.Add(1)
			return nil
		})
	}()
	waitFor(t, "admission to close", func() bool {
		w.histMtx.Lock()
		defer w.histMtx.Unlock()
		return w.histClosed
	})

	cancel1()
	unloaded := make(chan struct{})
	go w.shutdownAfter(conn1, hist, func() { close(unloaded) })
	close(release)
	if err := <-resetDone; err == nil {
		t.Fatal("Rescan restarted a connection that had ended")
	}
	<-unloaded
	if n := restarts.Load(); n != 0 {
		t.Fatalf("restart ran %d times", n)
	}
	w.histMtx.Lock()
	closed, announce := w.histClosed, w.histAnnounce
	w.histMtx.Unlock()
	if closed {
		t.Fatal("admission still closed")
	}
	if !announce {
		t.Fatal("the abandoned Rescan silenced history it did not drop")
	}

	ctx2, cancel2 := context.WithCancel(tCtx)
	defer cancel2()
	w.resetHistoryForConnect()
	w.connect(ctx2)
	if n := restarts.Load(); n != 0 {
		t.Fatalf("restart ran %d times after the reconnect", n)
	}
	if !w.historyOwed() {
		t.Fatal("the new connection owes no pass")
	}
}

// TestRescanAbandonedOnReplacedConnection: Rescan does not restart a wallet
// whose connection has been replaced while it waited, even with the old
// connection's context still live.
func TestRescanAbandonedOnReplacedConnection(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	conn1 := w.connect(tCtx)
	snapped, release, _ := w.blockedView()
	passDone := make(chan struct{})
	go func() {
		defer close(passDone)
		w.syncTxHistory(tCtx)
	}()
	<-snapped
	var restarts atomic.Int32
	resetDone := make(chan error, 1)
	go func() {
		resetDone <- w.withHistoryReset(conn1, func() error {
			restarts.Add(1)
			return nil
		})
	}()
	waitFor(t, "admission to close", func() bool {
		w.histMtx.Lock()
		defer w.histMtx.Unlock()
		return w.histClosed
	})
	w.connect(tCtx) // a new connection replaces conn1
	close(release)
	<-passDone
	if err := <-resetDone; err == nil {
		t.Fatal("Rescan restarted a replaced connection")
	}
	if n := restarts.Load(); n != 0 {
		t.Fatalf("restart ran %d times", n)
	}
}

// TestRescanRestartHoldsUnload: a teardown that begins while Rescan's restart
// runs waits for the restart before it unloads the wallet.
func TestRescanRestartHoldsUnload(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	ctx, cancel := context.WithCancel(tCtx)
	conn := w.connect(ctx)
	inRestart, finish := make(chan struct{}), make(chan struct{})
	resetDone := make(chan error, 1)
	go func() {
		resetDone <- w.withHistoryReset(conn, func() error {
			close(inRestart)
			<-finish
			return nil
		})
	}()
	<-inRestart
	cancel()
	var restartDone atomic.Bool
	unloaded := make(chan bool, 1)
	go w.shutdownAfter(conn, new(sync.WaitGroup), func() { unloaded <- restartDone.Load() })
	select {
	case <-unloaded:
		t.Fatal("unloaded during the restart")
	case <-time.After(50 * time.Millisecond):
	}
	restartDone.Store(true)
	close(finish)
	if err := <-resetDone; err != nil {
		t.Fatal(err)
	}
	if after := <-unloaded; !after {
		t.Fatal("unloaded before the restart finished")
	}
}

// TestRestartForRescanClearsLatch: the wallet's ChainSynced latch is cleared
// when it restarts for a rescan, so the history gate waits for the restarted
// wallet's own rescan. The offline wallet cannot synchronize, so the restart
// reports that error after clearing the latch.
func TestRestartForRescanClearsLatch(t *testing.T) {
	w, _ := newScanFloorWallet(t, 0)
	w.btcw.SetChainSynced(true)
	t.Cleanup(func() {
		w.btcw.Stop()
		w.btcw.WaitForShutdown()
	})
	if err := w.restartForRescan(); err == nil {
		t.Fatal("offline restart synchronized")
	}
	if w.btcw.ChainSynced() {
		t.Fatal("ChainSynced latch survived the restart")
	}
}

// TestReconnectHistory: a connection's teardown waits for its history passes
// before it unloads the wallet, so a pass still running when the connection
// ends neither reads a closed database nor stores a cursor; and the next
// connection zeroes the cursor and the floor and owes a full pass.
func TestReconnectHistory(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, time.Unix(1_700_000_000, 0), map[uint32]bool{0: false})

	snapped, release, _ := w.blockedView()
	ctx, cancel := context.WithCancel(tCtx)
	conn := w.connect(ctx)
	hist := new(sync.WaitGroup)
	var passReturned atomic.Bool
	hist.Add(1)
	go func() {
		defer hist.Done()
		w.syncTxHistory(ctx)
		passReturned.Store(true)
	}()
	<-snapped

	unloaded := make(chan bool, 1)
	go w.shutdownAfter(conn, hist, func() { unloaded <- passReturned.Load() })
	cancel()
	select {
	case <-unloaded:
		t.Fatal("unloaded with a history pass still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if returned := <-unloaded; !returned {
		t.Fatal("unloaded before the history pass returned")
	}
	if c := w.receiveTxLastQuery.Load(); c != 0 {
		t.Fatalf("the ended connection's pass stored cursor %d", c)
	}
	w.lifeMtx.Lock()
	ended := w.conn == nil
	w.lifeMtx.Unlock()
	if !ended {
		t.Fatal("the teardown left the connection current")
	}

	// State the previous connection could leave behind.
	w.receiveTxLastQuery.Store(60)
	w.armScanFloor(40)
	w.histRequested.Store(w.histCompleted.Load())
	w.resetHistoryForConnect()
	if c, f := w.receiveTxLastQuery.Load(), w.scanFloor.Load(); c != 0 || f != 0 {
		t.Fatalf("after reconnect: cursor %d, floor %d; want 0, 0", c, f)
	}
	if !w.historyOwed() {
		t.Fatal("reconnect owes no pass")
	}
}

// TestReconnectAnnouncesNewRows: once a scan has completed, a reconnect's full
// scan announces each row new to the transaction database and none it already
// holds, and sends the history note for the connection.
func TestReconnectAnnouncesNewRows(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	blockTime := time.Unix(1_700_000_000, 0)
	existing := storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, blockTime, map[uint32]bool{0: false})
	w.resetHistoryForConnect()
	if out := w.syncTxHistory(tCtx); out != passCompleted {
		t.Fatalf("first pass outcome = %d", out)
	}
	routes, _ := w.drainNotes(t)
	onlyHistorySynced(t, "the first pass", routes)

	// Received while disconnected.
	newTx := storeTx(t, w.NativeWallet, fundingTx(2, 25_000), 58, blockTime, map[uint32]bool{0: false})
	w.resetHistoryForConnect()
	if out := w.syncTxHistory(tCtx); out != passCompleted {
		t.Fatalf("reconnect pass outcome = %d", out)
	}
	routes, txNotes := w.drainNotes(t)
	if len(txNotes) != 1 || txNotes[0].Transaction.ID != newTx.Hash.String() {
		t.Fatalf("reconnect notes = %v; want one TransactionNote for %s and none for %s", routes, newTx.Hash, existing.Hash)
	}
	var synced int
	for _, r := range routes {
		if r == "transactionHistorySynced" {
			synced++
		}
	}
	if synced != 1 {
		t.Fatalf("reconnect sent %d history notes, want 1", synced)
	}
}

// TestInterruptedFirstScanStaysSilent: a connection that ends before its first
// scan completes leaves the next connection's first pass silent.
func TestInterruptedFirstScanStaysSilent(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, time.Unix(1_700_000_000, 0), map[uint32]bool{0: false})
	storeTx(t, w.NativeWallet, fundingTx(2, 40_000), 55, time.Unix(1_700_000_000, 0), map[uint32]bool{0: false})
	ctx, cancel := context.WithCancel(tCtx)
	var hook sync.Once
	w.db.afterView = func() { hook.Do(cancel) }
	w.resetHistoryForConnect()
	if out := w.syncTxHistory(ctx); out != passStopped {
		t.Fatalf("interrupted pass outcome = %d, want passStopped", out)
	}
	w.db.afterView = nil
	w.drainNotes(t)

	w.resetHistoryForConnect()
	if out := w.syncTxHistory(tCtx); out != passCompleted {
		t.Fatalf("next connection's pass outcome = %d", out)
	}
	routes, _ := w.drainNotes(t)
	onlyHistorySynced(t, "the next connection's first pass", routes)
}

// TestScanCancelledAfterRead: a scan cancelled after its read, here with no
// rows to record, stores no cursor, completes nothing, sends no note and
// leaves later scans silent; it puts its floor back and owes a pass.
func TestScanCancelledAfterRead(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	ctx, cancel := context.WithCancel(tCtx)
	var hook sync.Once
	w.db.afterView = func() { hook.Do(cancel) }
	w.armScanFloor(40)
	if out := w.scanNewTransactions(ctx, 60, 0); out != passStopped {
		t.Fatalf("outcome = %d, want passStopped", out)
	}
	if c, done := w.receiveTxLastQuery.Load(), w.histCompleted.Load(); c != 0 || done != 0 {
		t.Fatalf("cursor %d, completed %d; want 0, 0", c, done)
	}
	if routes, _ := w.drainNotes(t); len(routes) != 0 {
		t.Fatalf("cancelled scan sent %v", routes)
	}
	if f := w.scanFloor.Load(); f != 40 || !w.historyOwed() {
		t.Fatalf("floor %d, owed %t; want 40, true", f, w.historyOwed())
	}
	w.histMtx.Lock()
	announce := w.histAnnounce
	w.histMtx.Unlock()
	if announce {
		t.Fatal("a cancelled scan ended the silent first pass")
	}
}

// TestRescanStaleConnLeavesHistory: a Rescan for a connection that has been
// replaced, or whose context has ended, is refused before it touches the
// history state: the cursor, the floor, the generation and admission are as
// the current connection left them, and the restart never runs.
func TestRescanStaleConnLeavesHistory(t *testing.T) {
	for _, tt := range []struct {
		name  string
		stale func(w *historyWallet) *walletConn
	}{
		{"replaced", func(w *historyWallet) *walletConn {
			old := w.connect(tCtx)
			w.connect(tCtx)
			return old
		}},
		{"cancelled", func(w *historyWallet) *walletConn {
			ctx, cancel := context.WithCancel(tCtx)
			conn := w.connect(ctx)
			cancel()
			return conn
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newHistoryWallet(t, syncedAt(60))
			stale := tt.stale(w)
			w.resetHistoryForConnect()
			if out := w.syncTxHistory(tCtx); out != passCompleted {
				t.Fatalf("pass outcome = %d", out)
			}
			w.armScanFloor(40)
			w.histMtx.Lock()
			gen := w.histGen
			w.histMtx.Unlock()
			req := w.histRequested.Load()

			var restarts atomic.Int32
			err := w.withHistoryReset(stale, func() error {
				restarts.Add(1)
				return nil
			})
			if !errors.Is(err, errRescanAbandoned) {
				t.Fatalf("err = %v, want errRescanAbandoned", err)
			}
			w.histMtx.Lock()
			gotGen, closed := w.histGen, w.histClosed
			w.histMtx.Unlock()
			if c, f := w.receiveTxLastQuery.Load(), w.scanFloor.Load(); c != 60 || f != 40 {
				t.Fatalf("cursor %d, floor %d; want 60, 40", c, f)
			}
			if gotGen != gen || closed || w.histRequested.Load() != req || restarts.Load() != 0 {
				t.Fatalf("generation %d (was %d), closed %t, requested %d (was %d), restarts %d",
					gotGen, gen, closed, w.histRequested.Load(), req, restarts.Load())
			}
		})
	}
}

// TestReconnectAnnouncesFeeBackfill: a send stored at broadcast with no fee,
// already in the transaction database, gets one TransactionNote when a
// reconnect's full pass fills in its fee.
func TestReconnectAnnouncesFeeBackfill(t *testing.T) {
	w := newHistoryWallet(t, syncedAt(60))
	blockTime := time.Unix(1_700_000_000, 0)
	received := storeTx(t, w.NativeWallet, fundingTx(1, 100_000), 50, blockTime, map[uint32]bool{0: false})
	w.resetHistoryForConnect()
	if out := w.syncTxHistory(tCtx); out != passCompleted {
		t.Fatalf("first pass outcome = %d", out)
	}
	w.drainNotes(t)

	// Broadcast before the disconnect: stored by Send with no fee, then mined
	// while disconnected.
	send := storeTx(t, w.NativeWallet, spendingTx(received,
		&wire.TxOut{Value: 60_000, PkScript: testPkScript(0x77)},
		&wire.TxOut{Value: 39_000, PkScript: testPkScript(0x78)},
	), 58, blockTime, map[uint32]bool{1: true})
	recipient := "recipient"
	if err := w.txdb.StoreTx(&txdb.WalletTransaction{
		NetworkID: w.networkID,
		AssetID:   w.assetID,
		Type:      txdb.Send,
		ID:        send.Hash.String(),
		Amount:    60_000,
		Timestamp: uint64(blockTime.Unix()),
		Confirms:  &txdb.Confirms{Target: confTxFinality},
		Recipient: &recipient,
	}); err != nil {
		t.Fatal(err)
	}

	w.resetHistoryForConnect()
	if out := w.syncTxHistory(tCtx); out != passCompleted {
		t.Fatalf("reconnect pass outcome = %d", out)
	}
	_, txNotes := w.drainNotes(t)
	if len(txNotes) != 1 || txNotes[0].Transaction.ID != send.Hash.String() || txNotes[0].Transaction.Fees != 1_000 {
		t.Fatalf("reconnect notes = %+v; want one note for %s with fee 1000", txNotes, send.Hash)
	}
	if got := historyRow(t, w.NativeWallet, send.Hash.String()); got.Fees != 1_000 {
		t.Fatalf("stored fee = %d, want 1000", got.Fees)
	}
}
