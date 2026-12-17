// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package engine

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/bisoncraft/caribou/util/kvstore"
)

// The tests in this file pin how tables and indexes are registered: names
// opened concurrently, indexes registered while other goroutines write and
// read, the same index registered again, and the names a store accepts. Run
// them with -race as well.

// TestConcurrentTableOpenContract opens many new tables at once, as wallets
// connecting in parallel do the first time each uses a name, then checks that
// every table holds only its own row. Two names handed the same storage would
// overwrite each other's rows.
func TestConcurrentTableOpenContract(t *testing.T) {
	const rounds, n = 5, 16
	for round := 0; round < rounds; round++ {
		s := newTestStore(t)
		tbls := make([]kvstore.StoreTable, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				tbl, err := s.Table(fmt.Sprintf("net%d_meta", i))
				if err != nil {
					t.Errorf("Table %d: %v", i, err)
					return
				}
				tbls[i] = tbl
			}(i)
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		for i, tbl := range tbls {
			mustSet(t, tbl, "k", fmt.Sprint(i))
		}
		for i, tbl := range tbls {
			v, err := tbl.Get([]byte("k"))
			if err != nil || string(v) != fmt.Sprint(i) {
				t.Fatalf("round %d: table %d reads %q, err %v; want %q", round, i, v, err, fmt.Sprint(i))
			}
		}
	}
}

// scopedIndex returns an index function that indexes only keys beginning with
// scope, emitting entry for each. Several such indexes on one table mirror the
// per-network wallet indexes on the master transaction table, where each
// network's index covers only its own rows.
func scopedIndex(scope string, entry []byte) kvstore.IndexFunc {
	return func(k, _ kvstore.KV) ([]byte, error) {
		if !bytes.HasPrefix(k.([]byte), []byte(scope)) {
			return nil, kvstore.ErrNotIndexed
		}
		return entry, nil
	}
}

// indexKeys returns the primary keys an index visits.
func indexKeys(t *testing.T, idx kvstore.StoreIndex) []string {
	t.Helper()
	return collectKeys(t, func(f func(kvstore.StoreIter) error) error { return idx.Iterate(nil, f) })
}

// TestConcurrentUniqueIndexRegistrationContract registers a unique index per
// scope on one shared table at once, then stores one row per scope, every row
// with the same index value. Each index is scoped to its own rows, so no row
// conflicts with another. Two indexes handed the same storage would see each
// other's entries as conflicts and delete rows.
func TestConcurrentUniqueIndexRegistrationContract(t *testing.T) {
	const rounds, n = 20, 8
	nonce := []byte{7}
	for round := 0; round < rounds; round++ {
		s := newTestStore(t)
		tbl, err := s.Table("txs")
		if err != nil {
			t.Fatalf("Table: %v", err)
		}
		idxs := make([]kvstore.StoreIndex, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				idx, err := tbl.AddUniqueIndex(fmt.Sprintf("net%d_nonce", i), scopedIndex(fmt.Sprintf("n%d/", i), nonce))
				if err != nil {
					t.Errorf("AddUniqueIndex %d: %v", i, err)
					return
				}
				idxs[i] = idx
			}(i)
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		for i := 0; i < n; i++ {
			mustSet(t, tbl, fmt.Sprintf("n%d/tx", i), "v")
		}
		for i := 0; i < n; i++ {
			k := fmt.Sprintf("n%d/tx", i)
			if _, err := tbl.Get([]byte(k)); err != nil {
				t.Fatalf("round %d: row %s: %v", round, k, err)
			}
			if got := indexKeys(t, idxs[i]); !eq(got, k) {
				t.Fatalf("round %d: index %d visits %v, want [%s]", round, i, got, k)
			}
		}
	}
}

// TestIndexReregistrationContract registers an index under a name the table
// already has. The new registration takes the old one's place: rows get one
// entry, and the handles from both registrations read the same index. A
// registration that changes uniqueness is an error.
func TestIndexReregistrationContract(t *testing.T) {
	tbl, err := newTestStore(t).Table("t")
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	first, err := tbl.AddIndex("byValue", func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil })
	if err != nil {
		t.Fatalf("AddIndex: %v", err)
	}
	mustSet(t, tbl, "a", "1")
	second, err := tbl.AddIndex("byValue", func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil })
	if err != nil {
		t.Fatalf("AddIndex again: %v", err)
	}
	mustSet(t, tbl, "b", "2")
	for name, idx := range map[string]kvstore.StoreIndex{"first": first, "second": second} {
		if got := indexKeys(t, idx); !eq(got, "a", "b") {
			t.Fatalf("%s handle visits %v, want [a b]", name, got)
		}
	}
	if _, err := tbl.AddUniqueIndex("byValue", func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil }); err == nil {
		t.Fatal("registering a non-unique index again as unique succeeded")
	}
	if _, err := tbl.AddUniqueIndex("u", func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil }); err != nil {
		t.Fatalf("AddUniqueIndex: %v", err)
	}
	if _, err := tbl.AddIndex("u", func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil }); err == nil {
		t.Fatal("registering a unique index again as non-unique succeeded")
	}
}

// TestRegistrationDuringWritesContract registers indexes while rows are being
// written in batches and read through CrossIndex. One goroutine registers the
// written scope's index again and again, as a wallet reconnecting does,
// another registers indexes for other scopes. The written scope's index was
// registered before any write, so every row must have exactly one entry in it.
func TestRegistrationDuringWritesContract(t *testing.T) {
	s := newTestStore(t)
	tbl, err := s.Table("txs")
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	entry := func(k, _ kvstore.KV) ([]byte, error) {
		kB := k.([]byte)
		if !bytes.HasPrefix(kB, []byte("a/")) {
			return nil, kvstore.ErrNotIndexed
		}
		return kB[2:], nil
	}
	idx, err := tbl.AddIndex("net0_byKey", entry)
	if err != nil {
		t.Fatalf("AddIndex: %v", err)
	}

	const batches, perBatch = 20, 10
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(4)
	go func() { // writer
		defer wg.Done()
		defer close(done)
		for b := 0; b < batches; b++ {
			entries := make([]kvstore.BatchEntry, perBatch)
			for i := range entries {
				entries[i] = kvstore.BatchEntry{K: []byte(fmt.Sprintf("a/%03d", b*perBatch+i)), V: []byte("v")}
			}
			if err := tbl.SetBatch(entries, kvstore.WithReplace()); err != nil {
				t.Errorf("SetBatch: %v", err)
				return
			}
		}
	}()
	go func() { // the written scope reconnecting
		defer wg.Done()
		for i := 0; i < 50; i++ {
			if _, err := tbl.AddIndex("net0_byKey", entry); err != nil {
				t.Errorf("AddIndex again: %v", err)
				return
			}
		}
	}()
	go func() { // other scopes connecting
		defer wg.Done()
		for i := 1; i <= 20; i++ {
			if _, err := tbl.AddIndex(fmt.Sprintf("net%d_byKey", i), scopedIndex(fmt.Sprintf("n%d/", i), []byte{1})); err != nil {
				t.Errorf("AddIndex %d: %v", i, err)
				return
			}
		}
	}()
	go func() { // reader
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			err := idx.Iterate(nil, func(it kvstore.StoreIter) error {
				_, err := it.CrossIndex("net0_byKey")
				return err
			})
			if err != nil {
				t.Errorf("CrossIndex scan: %v", err)
				return
			}
		}
	}()
	wg.Wait()
	if t.Failed() {
		return
	}

	counts := make(map[string]int)
	for _, k := range indexKeys(t, idx) {
		counts[k]++
	}
	if len(counts) != batches*perBatch {
		t.Fatalf("index holds %d rows, want %d", len(counts), batches*perBatch)
	}
	for k, n := range counts {
		if n != 1 {
			t.Fatalf("row %s has %d entries, want 1", k, n)
		}
	}
}

// TestRegistrationNamesContract pins which names a store accepts, the same on
// both engines. A table or index name may not contain the separator, and a
// table and index name may not form it again where they are joined: index
// "idx__y" on table "x" and index "y" on table "x__idx" would otherwise share
// storage.
func TestRegistrationNamesContract(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Table("x" + kvstore.IndexNameSeparator + "y"); err == nil {
		t.Fatal("table name containing the separator accepted")
	}
	f := func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil }
	x, err := s.Table("x")
	if err != nil {
		t.Fatalf("Table(x): %v", err)
	}
	for _, name := range []string{"idx__y", "_idx__y", "a" + kvstore.IndexNameSeparator + "b"} {
		if _, err := x.AddIndex(name, f); err == nil {
			t.Fatalf("index %q on table x accepted", name)
		}
	}
	for _, table := range []string{"x__idx", "x__idx_"} {
		tbl, err := s.Table(table)
		if err != nil {
			t.Fatalf("Table(%s): %v", table, err)
		}
		if _, err := tbl.AddIndex("y", f); err == nil {
			t.Fatalf("index y on table %q accepted", table)
		}
	}

	// Every name in use today is accepted: the client database, the master
	// transaction database with its per-network names, and util/politeia.
	nets := []uint32{0, 2, 60, 133, 966, 8453, 60001, 966001, 2147483708}
	tables := map[string][]string{
		"app": nil, "wallets": nil, "multisigIndexes": nil, "multisigPubkeys": nil, "rheaAccounts": nil,
		"notes":          {"stamp"},
		"intentsSwaps":   {"intentsStamp", "intentsActive"},
		"rheaOps":        {"rheaStamp", "rheaActive"},
		"proposals":      {"proposalStatus", "proposalTimestamp"},
		"proposals_meta": nil,
		"txs":            {"networkTime", "time", "assetTime", "tickerTime", "pending", "assetPending", "finality", "txType"},
	}
	for _, n := range nets {
		for _, aux := range []string{"meta", "zec"} {
			tables[fmt.Sprintf("net%d_%s", n, aux)] = nil
		}
		for _, idx := range []string{"allAssets", "asset", "bridgeinit", "bridgeinitasset", "bridgecompletion", "pendingid"} {
			tables["txs"] = append(tables["txs"], fmt.Sprintf("net%d_%s", n, idx))
		}
	}
	for table, idxs := range tables {
		tbl, err := s.Table(table)
		if err != nil {
			t.Fatalf("Table(%s): %v", table, err)
		}
		for _, idx := range idxs {
			if _, err := tbl.AddIndex(idx, f); err != nil {
				t.Fatalf("index %s on table %s: %v", idx, table, err)
			}
		}
	}
}
