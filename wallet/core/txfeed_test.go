//go:build !harness && !botlive

package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/txdb"
)

func newFeedTxDB(t *testing.T) *txdb.TxDB {
	t.Helper()
	db, err := txdb.New(filepath.Join(t.TempDir(), "tx.db"), tLogger)
	if err != nil {
		t.Fatalf("txdb.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// historyNotes reads the HistoryChangedNotes from feed, waiting up to wait for
// the first and then taking only what is already there, and returns each
// note's networks.
func historyNotes(feed *NoteFeed, wait time.Duration) [][]uint32 {
	var notes [][]uint32
	timeout := time.After(wait)
	for {
		select {
		case note := <-feed.C:
			if hn, ok := note.(*HistoryChangedNote); ok {
				notes = append(notes, hn.Networks)
			}
			timeout = time.After(10 * time.Millisecond)
		case <-timeout:
			return notes
		}
	}
}

// TestRunHistoryNotes drives the note loop with window ends the test controls.
// The first change is sent at once; the networks changed during a window, two
// of them with repeats, arrive in one sorted note when it ends; a change that
// lands while a note is being sent is in the next one; a window that ends with
// nothing held closes; a signal whose networks were already taken sends
// nothing; and the loop stops with its context. Network 0 is kept.
func TestRunHistoryNotes(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	c := rig.core
	feed := c.NotificationFeed()
	defer feed.ReturnFeed()

	changes := newHistoryChanges()
	windowEnd := make(chan time.Time)
	var mtx sync.Mutex
	windows := 0
	// duringSend runs when the loop opens a window, right after it sent a
	// note, as a change landing during the send would.
	var duringSend func()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.runHistoryNotes(ctx, changes, func() <-chan time.Time {
			mtx.Lock()
			windows++
			f := duringSend
			duringSend = nil
			mtx.Unlock()
			if f != nil {
				f()
			}
			return windowEnd
		})
	}()

	expect := func(what string, want ...[]uint32) {
		t.Helper()
		wait := time.Second
		if len(want) == 0 {
			wait = 50 * time.Millisecond
		}
		if got := historyNotes(feed, wait); fmt.Sprint(got) != fmt.Sprint(want) || len(got) != len(want) {
			t.Fatalf("%s: notes %v, want %v", what, got, want)
		}
	}
	changes.add(0)
	expect("first change", []uint32{0})

	for _, n := range []uint32{60, 0, 60} {
		changes.add(n) // held: the window is open
	}
	expect("changes in the window")
	mtx.Lock()
	duringSend = func() { changes.add(966) }
	mtx.Unlock()
	windowEnd <- time.Time{}
	expect("burst, at the window's end", []uint32{0, 60})
	windowEnd <- time.Time{}
	expect("change during the send, at the next window's end", []uint32{966})
	windowEnd <- time.Time{} // nothing held: the window closes
	expect("window closing")

	changes.signal <- struct{}{} // a signal with nothing to take
	expect("signal with an empty set")
	changes.add(5)
	expect("change after the window closed", []uint32{5})

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("note loop did not stop with its context")
	}
	mtx.Lock()
	defer mtx.Unlock()
	// Opened by the first change, the burst, the change during its send, and
	// the change after the close; not by the empty signal.
	if windows != 4 {
		t.Fatalf("%d windows opened, want 4", windows)
	}
}

// TestHistoryChangesConcurrent adds networks from many goroutines while the
// loop runs with short windows. Every network reaches a note, and no note is
// empty.
func TestHistoryChangesConcurrent(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	c := rig.core
	feed := c.NotificationFeed()
	defer feed.ReturnFeed()
	changes := newHistoryChanges()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.runHistoryNotes(ctx, changes, func() <-chan time.Time { return time.After(time.Millisecond) })

	const writers, perWriter = 8, 200
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				changes.add(uint32(w*perWriter + i))
			}
		}(w)
	}
	wg.Wait()
	seen := make(map[uint32]bool)
	deadline := time.After(10 * time.Second)
	for len(seen) < writers*perWriter {
		select {
		case note := <-feed.C:
			hn, ok := note.(*HistoryChangedNote)
			if !ok {
				continue
			}
			if len(hn.Networks) == 0 {
				t.Fatal("note with no networks")
			}
			for _, n := range hn.Networks {
				seen[n] = true
			}
		case <-deadline:
			t.Fatalf("%d of %d networks reached a note", len(seen), writers*perWriter)
		}
	}
}

// TestHistoryChangedSignal checks that the txdb change handler never blocks a
// store, even with nothing reading the signals, and that a store on network 0
// reaches the user interface as a note naming network 0, in JSON too.
func TestHistoryChangedSignal(t *testing.T) {
	changes := newHistoryChanges()
	stored := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			changes.add(uint32(i % 3))
		}
		close(stored)
	}()
	select {
	case <-stored:
	case <-time.After(5 * time.Second):
		t.Fatal("the change handler blocked with no reader")
	}
	if got := changes.take(); fmt.Sprint(got) != "[0 1 2]" {
		t.Fatalf("taken %v, want [0 1 2]", got)
	}

	rig := newTestRig()
	defer rig.shutdown()
	c := rig.core
	db := newFeedTxDB(t)
	changes = newHistoryChanges()
	db.SetChangeHandler(changes.add)
	feed := c.NotificationFeed()
	defer feed.ReturnFeed()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.runHistoryNotes(ctx, changes, func() <-chan time.Time { return time.After(time.Hour) })

	if err := db.NetworkTxDB(0).StoreTx(&txdb.WalletTransaction{Type: txdb.Send, ID: "a", Timestamp: 100}); err != nil {
		t.Fatalf("StoreTx: %v", err)
	}
	select {
	case note := <-feed.C:
		hn, ok := note.(*HistoryChangedNote)
		if !ok {
			t.Fatalf("note of type %T", note)
		}
		b, err := json.Marshal(hn)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if !strings.Contains(string(b), `"networks":[0]`) || !strings.Contains(string(b), `"type":"history"`) {
			t.Fatalf("note JSON %s, want networks [0] and type history", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no note after a store")
	}
}

// TestTxFeed checks that the feed covers exactly the assets that have a
// wallet, and is empty with none.
func TestTxFeed(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	c := rig.core
	c.txDB = newFeedTxDB(t)
	for _, wt := range []*txdb.WalletTransaction{
		{Type: txdb.Send, ID: "btc", NetworkID: 0, AssetID: 0, Timestamp: 200},
		{Type: txdb.Send, ID: "eth", NetworkID: 60, AssetID: 60, Timestamp: 100},
	} {
		if err := c.txDB.NetworkTxDB(wt.NetworkID).StoreTx(wt); err != nil {
			t.Fatalf("StoreTx: %v", err)
		}
	}

	c.walletMtx.Lock()
	for id := range c.wallets {
		delete(c.wallets, id)
	}
	c.walletMtx.Unlock()
	resp, err := c.TxFeed(nil, "", 0)
	if err != nil || len(resp.Txs) != 0 || resp.More {
		t.Fatalf("no wallets: %+v, %v", resp, err)
	}

	c.walletMtx.Lock()
	c.wallets[60] = &xcWallet{}
	c.walletMtx.Unlock()
	resp, err = c.TxFeed(nil, "", 0)
	if err != nil || len(resp.Txs) != 1 || resp.Txs[0].ID != "eth" {
		t.Fatalf("one wallet: %+v, %v", resp, err)
	}
	if _, err := c.TxFeed(nil, "!!!", 0); err == nil {
		t.Fatal("bad cursor accepted")
	}
}
