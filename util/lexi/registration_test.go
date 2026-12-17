// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package lexi

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/kvstore"
	"github.com/dgraph-io/badger/v4"
)

func openTestDB(t *testing.T, path string) *DB {
	t.Helper()
	db, err := New(&Config{Path: path, Log: util.StdOutLogger("T", util.LevelError)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return db
}

// TestClaimPrefixConflict claims a prefix for two names in two transactions
// that overlap, without prefixMtx. Both work out the same free prefix. The one
// committed second must fail with a conflict rather than give its name the
// prefix the first one took.
func TestClaimPrefixConflict(t *testing.T) {
	db, _ := newTestDB(t)
	defer db.Close()

	txnA := db.NewTransaction(true)
	defer txnA.Discard()
	txnB := db.NewTransaction(true)
	defer txnB.Discard()
	pa, err := db.claimPrefix(txnA, "a")
	if err != nil {
		t.Fatalf("claim a: %v", err)
	}
	pb, err := db.claimPrefix(txnB, "b")
	if err != nil {
		t.Fatalf("claim b: %v", err)
	}
	if pa != pb {
		t.Fatalf("overlapping claims chose %s and %s; the test needs them to collide", pa, pb)
	}
	if err := txnA.Commit(); err != nil {
		t.Fatalf("commit a: %v", err)
	}
	if err := txnB.Commit(); !errors.Is(err, badger.ErrConflict) {
		t.Fatalf("commit b = %v, want badger.ErrConflict", err)
	}

	// A fresh attempt sees the committed claim and takes the next prefix.
	pb, err = db.prefixForName("b")
	if err != nil {
		t.Fatalf("prefixForName(b): %v", err)
	}
	if pb == pa {
		t.Fatalf("b was given a's prefix %s", pa)
	}
	if shares, err := db.SharedPrefixes(); err != nil || len(shares) != 0 {
		t.Fatalf("SharedPrefixes = %v, %v; want none", shares, err)
	}
}

// TestPrefixForNameBurst claims prefixes for many more names at once than
// Update makes attempts. Every claim must succeed, with its own prefix.
func TestPrefixForNameBurst(t *testing.T) {
	db, _ := newTestDB(t)
	defer db.Close()

	const n = 64
	prefixes := make([]keyPrefix, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			prefixes[i], errs[i] = db.prefixForName(fmt.Sprintf("name%d", i))
		}(i)
	}
	wg.Wait()
	seen := make(map[keyPrefix]int)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("name%d: %v", i, err)
		}
		if j, dup := seen[prefixes[i]]; dup {
			t.Fatalf("name%d and name%d share prefix %s", j, i, prefixes[i])
		}
		seen[prefixes[i]] = i
	}
	if shares, err := db.SharedPrefixes(); err != nil || len(shares) != 0 {
		t.Fatalf("SharedPrefixes = %v, %v; want none", shares, err)
	}
}

// TestPrefixSpaceExhausted checks that a claim after the last prefix fails
// instead of wrapping around to the reserved prefixes.
func TestPrefixSpaceExhausted(t *testing.T) {
	db, _ := newTestDB(t)
	defer db.Close()

	last := keyPrefix{0xff, 0xff}
	err := db.DB.Update(func(txn *badger.Txn) error {
		if err := txn.Set(PrefixedKey(nameToPrefixPrefix, []byte("last")), last[:]); err != nil {
			return err
		}
		return txn.Set(PrefixedKey(prefixToNamePrefix, last[:]), []byte("last"))
	})
	if err != nil {
		t.Fatalf("writing the last prefix: %v", err)
	}
	if p, err := db.prefixForName("next"); err == nil {
		t.Fatalf("claim after the last prefix returned %s", p)
	}
	if p, err := db.prefixForName("last"); err != nil || p != last {
		t.Fatalf("existing name = %s, %v; want %s", p, err, last)
	}
}

// TestSharedPrefixes writes a shared mapping the way two overlapping claims
// left one before claims read their prefix: the second name maps to the first
// name's prefix, and the prefix maps back to the second name only. The share
// must be reported after the database is reopened.
func TestSharedPrefixes(t *testing.T) {
	f := func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil }
	idxName := func(table, index string) string {
		n, err := kvstore.IndexRegistryName(table, index)
		if err != nil {
			t.Fatalf("IndexRegistryName: %v", err)
		}
		return n
	}
	table := func(db *DB, name string) kvstore.StoreTable {
		tbl, err := db.Table(name)
		if err != nil {
			t.Fatalf("Table(%s): %v", name, err)
		}
		return tbl
	}
	index := func(tbl kvstore.StoreTable, name string) {
		if _, err := tbl.AddIndex(name, f); err != nil {
			t.Fatalf("AddIndex(%s): %v", name, err)
		}
	}
	tests := []struct {
		name string
		// setup registers names normally, then returns the name whose prefix
		// the others are given, and those other names.
		setup func(db *DB) (owner string, sharers []string)
	}{{
		name: "two tables",
		setup: func(db *DB) (string, []string) {
			table(db, "a")
			table(db, "b")
			return "a", []string{"b"}
		},
	}, {
		name: "two indexes",
		setup: func(db *DB) (string, []string) {
			tbl := table(db, "txs")
			index(tbl, "net1_nonce")
			index(tbl, "net2_nonce")
			return idxName("txs", "net1_nonce"), []string{idxName("txs", "net2_nonce")}
		},
	}, {
		name: "a table and an index",
		setup: func(db *DB) (string, []string) {
			table(db, "net1_meta")
			index(table(db, "txs"), "net2_nonce")
			return "net1_meta", []string{idxName("txs", "net2_nonce")}
		},
	}, {
		name: "three names",
		setup: func(db *DB) (string, []string) {
			table(db, "a")
			table(db, "b")
			index(table(db, "c"), "x")
			return "b", []string{"a", idxName("c", "x")}
		},
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "db")
			db := openTestDB(t, path)
			owner, sharers := tt.setup(db)
			p, err := db.prefixForName(owner)
			if err != nil {
				t.Fatalf("prefixForName(%s): %v", owner, err)
			}
			if shares, err := db.SharedPrefixes(); err != nil || len(shares) != 0 {
				t.Fatalf("before sharing: SharedPrefixes = %v, %v; want none", shares, err)
			}
			err = db.DB.Update(func(txn *badger.Txn) error {
				for _, name := range sharers {
					if err := txn.Set(PrefixedKey(nameToPrefixPrefix, []byte(name)), p[:]); err != nil {
						return err
					}
					if err := txn.Set(PrefixedKey(prefixToNamePrefix, p[:]), []byte(name)); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("writing the shared mapping: %v", err)
			}
			if err := db.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			db = openTestDB(t, path)
			defer db.Close()
			shares, err := db.SharedPrefixes()
			if err != nil {
				t.Fatalf("SharedPrefixes: %v", err)
			}
			names := append([]string{owner}, sharers...)
			slices.Sort(names)
			want := []PrefixShare{{Prefix: p, Names: names}}
			if !reflect.DeepEqual(shares, want) {
				t.Fatalf("SharedPrefixes = %+v, want %+v", shares, want)
			}
		})
	}
}

// TestIndexRegistrationEntries registers one index again and again and other
// indexes once each, while rows are written. Afterwards the table must list
// each index once, and every row stored after its index was registered must
// carry exactly one entry for it.
func TestIndexRegistrationEntries(t *testing.T) {
	db, _ := newTestDB(t)
	defer db.Close()
	tbl, err := db.table("txs")
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	f := func(k, _ kvstore.KV) ([]byte, error) { return k.([]byte), nil }
	if _, err := tbl.AddIndex("again", f); err != nil {
		t.Fatalf("AddIndex: %v", err)
	}

	const rows, others = 100, 10
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < rows; i++ {
			if err := tbl.Set([]byte(fmt.Sprintf("k%03d", i)), []byte("v")); err != nil {
				t.Errorf("Set: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			if _, err := tbl.AddIndex("again", f); err != nil {
				t.Errorf("AddIndex again: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < others; i++ {
			if _, err := tbl.AddIndex(fmt.Sprintf("other%d", i), func(_, _ kvstore.KV) ([]byte, error) { return nil, kvstore.ErrNotIndexed }); err != nil {
				t.Errorf("AddIndex other: %v", err)
				return
			}
		}
	}()
	wg.Wait()
	if t.Failed() {
		return
	}

	indexes := tbl.indexList()
	if len(indexes) != 1+others {
		t.Fatalf("table lists %d indexes, want %d", len(indexes), 1+others)
	}
	again := indexes[0]
	err = db.View(func(txn *badger.Txn) error {
		for i := 0; i < rows; i++ {
			d, err := tbl.get(txn, []byte(fmt.Sprintf("k%03d", i)))
			if err != nil {
				return err
			}
			var n int
			for _, e := range d.indexes {
				if keyPrefix(e[:PrefixSize]) == again.prefix {
					n++
				}
			}
			if n != 1 {
				return fmt.Errorf("row k%03d has %d entries in the index, want 1", i, n)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
