// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package glossi

import (
	"testing"

	"github.com/bisoncraft/caribou/util/kvstore"
	"go.etcd.io/bbolt"
)

// TestEntryShorterThanKey stores a raw index key shorter than the primary key
// it points to, which only corruption produces. Entry reports an error rather
// than slicing out of range.
func TestEntryShorterThanKey(t *testing.T) {
	db := newTestDB(t)
	tbl, err := db.Table("t")
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	idx, err := tbl.AddIndex("i", func(_, v kvstore.KV) ([]byte, error) { return v.([]byte), nil })
	if err != nil {
		t.Fatalf("AddIndex: %v", err)
	}
	const k = "a-long-primary-key"
	if err := tbl.Set([]byte(k), []byte{1}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	gi := idx.(*Index)
	if err := db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(tbl.(*Table).name).Bucket(indexBucketKey).Put([]byte{gi.id, 0}, []byte(k))
	}); err != nil {
		t.Fatalf("raw Put: %v", err)
	}
	var sawErr bool
	err = idx.Iterate(nil, func(it kvstore.StoreIter) error {
		if err := it.Entry(func([]byte) error { return nil }); err != nil {
			sawErr = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Iterate: %v", err)
	}
	if !sawErr {
		t.Fatal("Entry accepted an index key shorter than its primary key")
	}
}
