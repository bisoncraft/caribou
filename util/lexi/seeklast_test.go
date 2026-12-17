// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package lexi

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/dgraph-io/badger/v4"
)

// TestReverseIteratePrefixEnds checks reverse iteration under prefixes at the
// edges of the key space: one whose increment is itself a stored key, and one
// of only 0xff bytes, which has no increment. Every stored key with the prefix
// is visited, greatest first.
func TestReverseIteratePrefixEnds(t *testing.T) {
	db, _ := newTestDB(t)
	defer db.Close()
	keys := [][]byte{
		{0xf0, 0x01}, {0xf0, 0x01, 0x07}, {0xf0, 0x02}, // 0xf0 0x02 is the increment of 0xf0 0x01
		{0xff, 0xfe, 0x01},
		{0xff, 0xff}, {0xff, 0xff, 0x01}, {0xff, 0xff, 0xff, 0x05},
	}
	if err := db.Update(func(txn *badger.Txn) error {
		for _, k := range keys {
			if err := txn.Set(k, []byte{1}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	for _, tt := range []struct {
		prefix []byte
		want   [][]byte
	}{
		{[]byte{0xf0, 0x01}, [][]byte{{0xf0, 0x01, 0x07}, {0xf0, 0x01}}},
		{[]byte{0xff, 0xff}, [][]byte{{0xff, 0xff, 0xff, 0x05}, {0xff, 0xff, 0x01}, {0xff, 0xff}}},
		{[]byte{0xff}, [][]byte{{0xff, 0xff, 0xff, 0x05}, {0xff, 0xff, 0x01}, {0xff, 0xff}, {0xff, 0xfe, 0x01}}},
	} {
		var got [][]byte
		if err := db.View(func(txn *badger.Txn) error {
			return reverseIteratePrefix(txn, tt.prefix, nil, func(iter *badger.Iterator) error {
				got = append(got, iter.Item().KeyCopy(nil))
				return nil
			})
		}); err != nil {
			t.Fatalf("View: %v", err)
		}
		if fmt.Sprint(got) != fmt.Sprint(tt.want) || len(got) != len(tt.want) {
			t.Fatalf("reverse under %x = %x, want %x", tt.prefix, got, tt.want)
		}
		for i := range got {
			if !bytes.Equal(got[i], tt.want[i]) {
				t.Fatalf("reverse under %x = %x, want %x", tt.prefix, got, tt.want)
			}
		}
	}
}
