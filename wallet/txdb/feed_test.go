// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package txdb

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// These run on both engines (-tags mobile).

const netC uint32 = 966

func feedTx(net, asset uint32, id string, typ TransactionType, ts uint64) *WalletTransaction {
	wt := tx(net, id, 1, ts)
	wt.AssetID = asset
	wt.Type = typ
	return wt
}

func feedKey(ft *FeedTx) string { return fmt.Sprintf("%d:%s", ft.NetworkID, ft.ID) }

func mustFeed(t *testing.T, db *TxDB, req *FeedRequest) *FeedResponse {
	t.Helper()
	resp, err := db.Feed(req)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	return resp
}

// feedAll pages through the feed n rows at a time and returns every row in
// order, checking that each page with More set moved the cursor.
func feedAll(t *testing.T, db *TxDB, req FeedRequest) []string {
	t.Helper()
	var got []string
	for i := 0; ; i++ {
		if i > 1000 {
			t.Fatal("paging did not end")
		}
		resp := mustFeed(t, db, &req)
		for _, ft := range resp.Txs {
			got = append(got, feedKey(ft))
		}
		if !resp.More {
			return got
		}
		if resp.Cursor == req.Cursor {
			t.Fatalf("page %d set More without moving the cursor", i)
		}
		req.Cursor = resp.Cursor
	}
}

// storeFeedFixture stores rows across three networks, with ties on time and
// IDs that extend one another.
func storeFeedFixture(t *testing.T, db *TxDB) {
	t.Helper()
	mustStoreTxs(t, db, netA,
		feedTx(netA, netA, "a", Send, 500),
		feedTx(netA, netA, "ab", Receive, 500),
		feedTx(netA, netA, "abc", Swap, 500),
		feedTx(netA, netA, "old", Receive, 100),
	)
	mustStoreTxs(t, db, netB,
		feedTx(netB, netB, "a", Send, 500), // same ID and time as netA's "a"
		feedTx(netB, 61001, "tok", Receive, 400),
		feedTx(netB, netB, "b", Swap, 300),
	)
	mustStoreTxs(t, db, netC, feedTx(netC, netC, "c", Send, 600))
}

var feedAssets = []uint32{netA, netB, 61001, netC}

// TestFeedPaging pages through the fixture at every page size. The pages
// together hold every row once, in the order of one large page, newest first,
// and each row carries the time it is ordered by.
func TestFeedPaging(t *testing.T) {
	db := newTestTxDB(t)
	storeFeedFixture(t, db)

	whole := mustFeed(t, db, &FeedRequest{Assets: feedAssets})
	if whole.More || len(whole.Txs) != 8 {
		t.Fatalf("one page = %d rows, more %v; want 8, false", len(whole.Txs), whole.More)
	}
	var want []string
	for i, ft := range whole.Txs {
		want = append(want, feedKey(ft))
		if ft.Time != ft.Timestamp {
			t.Fatalf("%s carries time %d, want its timestamp %d", feedKey(ft), ft.Time, ft.Timestamp)
		}
		if i > 0 && ft.Time > whole.Txs[i-1].Time {
			t.Fatalf("rows out of order at %s", feedKey(ft))
		}
	}
	if whole.CursorTime != 100 {
		t.Fatalf("cursor time = %d, want 100", whole.CursorTime)
	}
	for n := 1; n <= 8; n++ {
		if got := feedAll(t, db, FeedRequest{Assets: feedAssets, N: n}); !slices.Equal(got, want) {
			t.Fatalf("pages of %d = %v, want %v", n, got, want)
		}
	}

	// A row-limited page ends at its last row.
	resp := mustFeed(t, db, &FeedRequest{Assets: feedAssets, N: 3})
	if !resp.More || resp.CursorTime != resp.Txs[2].Time {
		t.Fatalf("page of 3: more %v, cursor time %d; want true, %d", resp.More, resp.CursorTime, resp.Txs[2].Time)
	}
}

// TestFeedFilters checks the asset set and the type list.
func TestFeedFilters(t *testing.T) {
	db := newTestTxDB(t)
	storeFeedFixture(t, db)
	for _, tt := range []struct {
		name string
		req  FeedRequest
		want []string
	}{
		{"no assets", FeedRequest{}, nil},
		{"empty type list", FeedRequest{Assets: feedAssets, Types: []TransactionType{}}, nil},
		{"one asset", FeedRequest{Assets: []uint32{netA}}, []string{"0:a", "0:ab", "0:abc", "0:old"}},
		{"token only", FeedRequest{Assets: []uint32{61001}}, []string{"60:tok"}},
		{"swaps", FeedRequest{Assets: feedAssets, Types: []TransactionType{Swap}}, []string{"0:abc", "60:b"}},
		{"swaps of one asset", FeedRequest{Assets: []uint32{netB}, Types: []TransactionType{Swap}}, []string{"60:b"}},
		{"sends and receives", FeedRequest{Assets: []uint32{netA}, Types: []TransactionType{Send, Receive}}, []string{"0:a", "0:ab", "0:old"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := feedAll(t, db, tt.req)
			// Ties on time order differently on the two engines; compare
			// as sets within the fixture's time groups.
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}

// TestFeedBetweenPages changes the history between two pages. A row stored
// above the cursor is not on later pages, one stored below it is, a pending
// row mined at a time above the cursor leaves the later pages, and removing the
// cursor's own row does not disturb paging.
func TestFeedBetweenPages(t *testing.T) {
	db := newTestTxDB(t)
	setClock(db, 250)
	mustStoreTxs(t, db, netA,
		feedTx(netA, netA, "t400", Send, 400),
		feedTx(netA, netA, "t300", Send, 300),
		feedTx(netA, netA, "pending", Send, 0), // ordered at 250
		feedTx(netA, netA, "t200", Send, 200),
		feedTx(netA, netA, "t100", Send, 100),
	)
	req := FeedRequest{Assets: []uint32{netA}, N: 2}
	first := mustFeed(t, db, &req)
	if got := []string{feedKey(first.Txs[0]), feedKey(first.Txs[1])}; !slices.Equal(got, []string{"0:t400", "0:t300"}) {
		t.Fatalf("first page = %v", got)
	}
	if first.Txs[1].Time != 300 || first.CursorTime != 300 {
		t.Fatalf("cursor time = %d, want 300", first.CursorTime)
	}

	mustStore(t, db, feedTx(netA, netA, "new350", Send, 350))     // above the cursor
	mustStore(t, db, feedTx(netA, netA, "new150", Send, 150))     // below it
	mustStore(t, db, feedTx(netA, netA, "pending", Send, 320))    // mined above it
	if err := db.NetworkTxDB(netA).RemoveTx("t300"); err != nil { // the cursor's row
		t.Fatalf("RemoveTx: %v", err)
	}

	req.Cursor = first.Cursor
	if got, want := feedAll(t, db, req), []string{"0:t200", "0:new150", "0:t100"}; !slices.Equal(got, want) {
		t.Fatalf("later pages = %v, want %v", got, want)
	}

	// A pending row mined at a time below the cursor is returned again by a
	// later page.
	mustStore(t, db, feedTx(netA, netA, "pending", Send, 120))
	if got, want := feedAll(t, db, req), []string{"0:t200", "0:new150", "0:pending", "0:t100"}; !slices.Equal(got, want) {
		t.Fatalf("later pages after a move down = %v, want %v", got, want)
	}

	// A pending row carries the time it is ordered by, not its timestamp.
	mustStore(t, db, feedTx(netA, netA, "pending2", Send, 0))
	resp := mustFeed(t, db, &FeedRequest{Assets: []uint32{netA}})
	i := slices.IndexFunc(resp.Txs, func(ft *FeedTx) bool { return ft.ID == "pending2" })
	if i < 0 || resp.Txs[i].Time != 250 || resp.Txs[i].Timestamp != 0 {
		t.Fatalf("pending2 at index %d, want it ordered at 250 with timestamp 0", i)
	}
}

// newCountingTxDB returns a txdb whose time index counts the entries its
// iterations visit.
func newCountingTxDB(t *testing.T) (*TxDB, *int) {
	t.Helper()
	db, fs := newFaultTxDB(t)
	visited := new(int)
	fs.set(func(s *faultStore) { s.onVisit = func() { *visited++ } })
	return db, visited
}

// TestFeedScanLimit stores a long history with a few rare rows deep in it and
// filters for the rare type. No request checks more than FeedScanLimit
// entries, each request with More set moves the cursor, and paging finds every
// rare row.
func TestFeedScanLimit(t *testing.T) {
	db, visited := newCountingTxDB(t)
	const n = 5000
	wts := make([]*WalletTransaction, 0, n)
	for i := 0; i < n; i++ {
		typ := Send
		if i == 10 || i == 2500 || i == 4990 {
			typ = Swap
		}
		wts = append(wts, feedTx(netA, netA, fmt.Sprintf("tx%05d", i), typ, uint64(10_000+i)))
	}
	mustStoreTxs(t, db, netA, wts...)

	req := FeedRequest{Assets: []uint32{netA}, Types: []TransactionType{Swap}}
	var swaps []string
	var requests int
	for {
		requests++
		*visited = 0
		resp := mustFeed(t, db, &req)
		if *visited > FeedScanLimit {
			t.Fatalf("request %d visited %d entries, limit %d", requests, *visited, FeedScanLimit)
		}
		for _, ft := range resp.Txs {
			swaps = append(swaps, ft.ID)
		}
		if !resp.More {
			break
		}
		if resp.Cursor == req.Cursor {
			t.Fatalf("request %d set More without moving the cursor", requests)
		}
		req.Cursor = resp.Cursor
	}
	if want := []string{"tx04990", "tx02500", "tx00010"}; !slices.Equal(swaps, want) {
		t.Fatalf("swaps = %v, want %v", swaps, want)
	}
	// 5,000 entries at 2,000 a request: three requests, the last one short.
	if requests != 3 {
		t.Fatalf("%d requests, want 3", requests)
	}
}

// TestFeedRowCap asks for more rows than FeedMaxRows and gets the cap.
func TestFeedRowCap(t *testing.T) {
	db := newTestTxDB(t)
	wts := make([]*WalletTransaction, 0, FeedMaxRows+5)
	for i := 0; i < FeedMaxRows+5; i++ {
		wts = append(wts, feedTx(netA, netA, fmt.Sprintf("tx%04d", i), Send, uint64(1000+i)))
	}
	mustStoreTxs(t, db, netA, wts...)
	for _, n := range []int{0, -1, FeedMaxRows + 1, 1 << 30} {
		resp := mustFeed(t, db, &FeedRequest{Assets: []uint32{netA}, N: n})
		if len(resp.Txs) != FeedMaxRows || !resp.More {
			t.Fatalf("N=%d: %d rows, more %v; want %d, true", n, len(resp.Txs), resp.More, FeedMaxRows)
		}
	}
}

// TestFeedManyExtensions resumes after a row whose ID thousands of others on
// the same network and time extend. The request visits none of them.
func TestFeedManyExtensions(t *testing.T) {
	db, visited := newCountingTxDB(t)
	mustStore(t, db, feedTx(netA, netA, "older", Send, 400))
	mustStore(t, db, feedTx(netA, netA, "a", Send, 500))
	wts := make([]*WalletTransaction, 0, 3000)
	for i := 0; i < 3000; i++ {
		wts = append(wts, feedTx(netA, netA, fmt.Sprintf("a%04d", i), Send, 500))
	}
	mustStoreTxs(t, db, netA, wts...)

	pos, err := db.timeIndex.Seeker(txKey(netA, "a"))
	if err != nil {
		t.Fatalf("Seeker: %v", err)
	}
	*visited = 0
	resp := mustFeed(t, db, &FeedRequest{Assets: []uint32{netA}, Cursor: encodeFeedCursor(pos)})
	if len(resp.Txs) != 1 || resp.Txs[0].ID != "older" || resp.More {
		t.Fatalf("after a: %d rows (more %v), want [older]", len(resp.Txs), resp.More)
	}
	if *visited != 1 {
		t.Fatalf("visited %d entries, want 1", *visited)
	}
}

// TestFeedBadCursor rejects cursors it cannot use, before reading anything.
func TestFeedBadCursor(t *testing.T) {
	db := newTestTxDB(t)
	mustStore(t, db, feedTx(netA, netA, "a", Send, 500))
	enc := func(b ...byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	pos, err := db.timeIndex.Seeker(txKey(netA, "a"))
	if err != nil {
		t.Fatalf("Seeker: %v", err)
	}
	for name, cursor := range map[string]string{
		"not base64":      "!!!",
		"version only":    enc(feedCursorVersion),
		"unknown version": enc(append([]byte{9}, pos...)...),
		"time only":       enc(append([]byte{feedCursorVersion}, pos[:8]...)...),
		"truncated time":  enc(feedCursorVersion, 0, 0, 1),
		"too long":        string(make([]byte, maxFeedCursorLen+1)),
	} {
		if _, err := db.Feed(&FeedRequest{Assets: []uint32{netA}, Cursor: cursor}); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%s: err = %v, want ErrBadCursor", name, err)
		}
	}
	// An overlong cursor is refused by its length, before it is decoded,
	// even when it decodes to a well-formed cursor.
	long := encodeFeedCursor(append(pos, make([]byte, maxFeedPosition)...))
	if _, err := db.Feed(&FeedRequest{Assets: []uint32{netA}, Cursor: long}); !errors.Is(err, ErrBadCursor) || !strings.Contains(err.Error(), "characters") {
		t.Fatalf("overlong cursor: err = %v, want the length check", err)
	}

	// A truncated position that still holds a time and a suffix byte is a
	// valid cursor: an exact position that matches no row.
	if _, err := db.Feed(&FeedRequest{Assets: []uint32{netA}, Cursor: encodeFeedCursor(pos[:9])}); err != nil {
		t.Fatalf("truncated position: %v", err)
	}
}

// TestChangeHandler checks that each successful store, batch store and removal
// reports its network once, after the write lock is released, including
// network 0, and that a failed store, an empty batch and the removal of a
// missing row report nothing.
func TestChangeHandler(t *testing.T) {
	db, fs := newFaultTxDB(t)
	var mtx sync.Mutex
	var changes []uint32
	db.SetChangeHandler(func(network uint32) {
		if !db.writeMtx.TryLock() {
			t.Error("change reported with the write lock held")
		} else {
			db.writeMtx.Unlock()
		}
		mtx.Lock()
		changes = append(changes, network)
		mtx.Unlock()
	})
	check := func(what string, want ...uint32) {
		t.Helper()
		mtx.Lock()
		defer mtx.Unlock()
		if !slices.Equal(changes, want) {
			t.Fatalf("after %s: changes %v, want %v", what, changes, want)
		}
	}
	mustStore(t, db, tx(netA, "a", 1, 100))
	check("a store on network 0", netA)
	mustStoreTxs(t, db, netB, tx(netB, "b", 1, 100), tx(netB, "c", 1, 100))
	check("a batch", netA, netB)
	ndb := db.NetworkTxDB(netB)
	if err := ndb.RemoveTx("b"); err != nil {
		t.Fatal(err)
	}
	check("a removal", netA, netB, netB)
	if err := ndb.RemoveTx("missing"); err != nil {
		t.Fatal(err)
	}
	check("removing a missing row", netA, netB, netB)
	if err := ndb.StoreTxs(nil); err != nil {
		t.Fatal(err)
	}
	check("an empty batch", netA, netB, netB)
	fs.set(func(s *faultStore) { s.setErr = errors.New("commit failed") })
	if ndb.StoreTx(tx(netB, "d", 1, 100)) == nil || ndb.StoreTxs([]*WalletTransaction{tx(netB, "e", 1, 100)}) == nil {
		t.Fatal("store succeeded despite the failed commit")
	}
	check("failed stores", netA, netB, netB)
}

// TestFeedBadStoredTime stores one row whose time entry is not exactly a time:
// a short time, which the engine follows with its intact suffix, or a long
// one. The feed must fail on reaching it, whether the row matches the request
// or is filtered out, rather than read a made-up time from the position.
func TestFeedBadStoredTime(t *testing.T) {
	for _, bad := range []struct {
		name  string
		entry []byte
	}{
		{"short time", []byte{0, 0, 0, 1}},
		{"long time", []byte{0, 0, 0, 0, 0, 0, 1, 0x2c, 0xff, 0xff, 0xff, 0xff}},
	} {
		for _, matching := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, matching %v", bad.name, matching), func(t *testing.T) {
				db, fs := newFaultTxDB(t)
				mustStore(t, db, feedTx(netA, netA, "good", Send, 500))
				fs.set(func(s *faultStore) {
					s.timeFunc = func(KV, KV) ([]byte, error) { return bad.entry, nil }
				})
				mustStore(t, db, feedTx(netB, netB, "bad", Send, 300))
				fs.set(func(s *faultStore) { s.timeFunc = nil })

				assets := []uint32{netA, netB}
				if !matching {
					assets = []uint32{netA}
				}
				resp, err := db.Feed(&FeedRequest{Assets: assets})
				if err == nil {
					var times []uint64
					for _, ft := range resp.Txs {
						times = append(times, ft.Time)
					}
					t.Fatalf("Feed succeeded: %d rows at times %v, cursor time %d", len(resp.Txs), times, resp.CursorTime)
				}
			})
		}
	}
}
