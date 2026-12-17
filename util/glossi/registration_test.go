// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package glossi

import (
	"fmt"
	"sync"
	"testing"

	"github.com/bisoncraft/caribou/util/kvstore"
	"go.etcd.io/bbolt"
)

// TestIndexRegistrationEntries registers one index again and again and other
// indexes once each, while rows are written. Afterwards the table must list
// each index once, and every row stored after its index was registered must
// carry exactly one entry for it.
func TestIndexRegistrationEntries(t *testing.T) {
	db := newTestDB(t)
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
	err = db.View(func(tx *bbolt.Tx) error {
		data := tx.Bucket(tbl.name).Bucket(dataBucketKey)
		for i := 0; i < rows; i++ {
			_, idxKeys, err := decodeDatum(data.Get([]byte(fmt.Sprintf("k%03d", i))))
			if err != nil {
				return err
			}
			var n int
			for _, ik := range idxKeys {
				if ik[0] == again.id {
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
