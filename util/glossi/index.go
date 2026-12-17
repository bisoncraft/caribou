// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package glossi

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/bisoncraft/caribou/util/kvstore"
	"go.etcd.io/bbolt"
)

const (
	// ErrEndIteration can be returned from an Iterate callback to end iteration
	// without returning an error.
	ErrEndIteration = kvstore.ErrEndIteration
	// ErrNotIndexed can be returned from an index function to indicate that a
	// datum should not be added to the index.
	ErrNotIndexed = kvstore.ErrNotIndexed
)

// Index is a lexicographically-ordered secondary index on a Table. Each datum
// inserted into the Table may generate an entry in the Index, enabling ordered
// iteration and lookup. It mirrors lexi.Index.
//
// Index entries are stored in the table's index bucket as:
//
//	[indexID:1][indexEntry][primaryKey] -> primaryKey
//
// indexID is a 1-byte id assigned (and persisted) per index name. Index
// entries may be variable-length; uniqueness is checked against the exact
// entry value, not by prefix.
type Index struct {
	table  *Table
	name   string
	id     byte
	f      kvstore.IndexFunc
	unique bool

	defaultIterationOptions kvstore.IterationOpts
}

// UseDefaultIterationOptions sets default options for Iterate.
func (idx *Index) UseDefaultIterationOptions(opts ...kvstore.IterationOption) {
	for _, opt := range opts {
		opt(&idx.defaultIterationOptions)
	}
}

// AddIndex adds a non-unique index to the Table. After an index is added, every
// item added with Set generates a corresponding entry. The index function
// receives the caller's original (unparsed) key and value KVs, as with lexi.
func (t *Table) AddIndex(name string, f kvstore.IndexFunc) (kvstore.StoreIndex, error) {
	idx, err := t.addIndex(name, f, false)
	if err != nil {
		return nil, err
	}
	return idx, nil
}

// AddUniqueIndex adds a unique index to the Table. Set will return
// ErrUniqueConflict if an insert would create a duplicate index value, unless
// WithReplace is specified.
func (t *Table) AddUniqueIndex(name string, f kvstore.IndexFunc) (kvstore.StoreIndex, error) {
	idx, err := t.addIndex(name, f, true)
	if err != nil {
		return nil, err
	}
	return idx, nil
}

// addIndex registers an index on the table. Registering a name the table
// already has publishes a new Index with the same stored ID in the old one's
// place, as a wallet that reconnects does; changing its uniqueness is an
// error. The ID is claimed before the registry lock is taken, so no registry
// lock is held across a transaction.
func (t *Table) addIndex(name string, f kvstore.IndexFunc, unique bool) (*Index, error) {
	if _, err := kvstore.IndexRegistryName(string(t.name), name); err != nil {
		return nil, fmt.Errorf("glossi: %w", err)
	}
	idx := &Index{table: t, name: name, f: f, unique: unique}
	err := t.db.Update(func(tx *bbolt.Tx) error {
		tb := tx.Bucket(t.name)
		meta := tb.Bucket(metaBucketKey)
		seqBkt := tb.Bucket(seqBucketKey)
		if existing := meta.Get([]byte(name)); existing != nil {
			idx.id = existing[0]
			return nil
		}
		// Assign the next id from the sequence. The sequence lives in its own
		// sub-bucket so an index name can never collide with it.
		var seq byte
		if s := seqBkt.Get(seqKey); s != nil {
			seq = s[0]
		}
		if seq == 0xff {
			return errors.New("glossi: too many indexes on table")
		}
		idx.id = seq
		if err := meta.Put([]byte(name), []byte{idx.id}); err != nil {
			return err
		}
		return seqBkt.Put(seqKey, []byte{seq + 1})
	})
	if err != nil {
		return nil, err
	}
	if err := t.publishIndex(idx); err != nil {
		return nil, err
	}
	return idx, nil
}

// entryKey returns the full index-bucket key (indexID||indexEntry||primaryKey)
// for the datum (k, v). kB is k's parsed encoding, which is what the entry key
// embeds; k and v themselves are handed to the index function unparsed. It
// returns ErrNotIndexed (from f) if the datum should not be indexed.
func (idx *Index) entryKey(k, v KV, kB []byte) ([]byte, error) {
	idxB, err := idx.f(k, v)
	if err != nil {
		return nil, err
	}
	key := make([]byte, 1+len(idxB)+len(kB))
	key[0] = idx.id
	copy(key[1:], idxB)
	copy(key[1+len(idxB):], kB)
	return key, nil
}

// uniqueConflict returns the primary key of an existing entry that holds this
// unique index's exact value (indexID||indexEntry) but maps to a different
// primary key, or nil if there is no conflict.
//
// The cursor scan matches indexID||indexEntry as a byte prefix, so with
// variable-length index values it also visits entries for longer values that
// begin with this one. An entry holds this exact value only when the bytes
// past the prefix are exactly its stored primary key; anything else belongs
// to a longer, non-conflicting value and must be skipped, or inserting "a"
// would report a conflict with an existing "ab" - and under WithReplace evict
// its row.
func (idx *Index) uniqueConflict(index *bbolt.Bucket, fullKey, k []byte) []byte {
	prefix := fullKey[:len(fullKey)-len(k)] // indexID||indexEntry
	c := index.Cursor()
	for ek, ev := c.Seek(prefix); ek != nil && bytes.HasPrefix(ek, prefix); ek, ev = c.Next() {
		if !bytes.Equal(ek[len(prefix):], ev) {
			continue
		}
		if !bytes.Equal(ev, k) {
			return append([]byte(nil), ev...)
		}
	}
	return nil
}

// Seeker is the bytes to use for setting the start entry (the "seek") for an
// index entry. k is the key associated with the table value. The seek is the
// row's own entry in this index (in index space, ready for WithSeek), so an
// iteration started from it visits that row first in either direction. A key
// with no row, or a row that generated no entry in this index, returns
// ErrKeyNotFound. The seek is copied out of the transaction, so it remains
// valid indefinitely.
func (idx *Index) Seeker(k KV) ([]byte, error) {
	seek, _, err := idx.storedEntry(k)
	if errors.Is(err, ErrNotIndexed) {
		return nil, fmt.Errorf("glossi: no entry for key %v in index %s: %w", k, idx.name, ErrKeyNotFound)
	}
	return seek, err
}

// EntryForKey returns the entry this index's function generated for the row
// at k, without the primary-key suffix, as a copy. A key with no row returns
// ErrKeyNotFound; a row that generated no entry in this index returns
// ErrNotIndexed.
func (idx *Index) EntryForKey(k KV) ([]byte, error) {
	seek, kLen, err := idx.storedEntry(k)
	if err != nil {
		return nil, err
	}
	return seek[:len(seek)-kLen], nil
}

// storedEntry returns the row's entry in this index, in index space with the
// primary-key suffix, copied out of the transaction, and the length of that
// suffix. A key with no row returns ErrKeyNotFound; a row that generated no
// entry in this index returns ErrNotIndexed.
func (idx *Index) storedEntry(k KV) (seek []byte, kLen int, err error) {
	kB, err := kvstore.ParseKV(k)
	if err != nil {
		return nil, 0, fmt.Errorf("glossi: error marshaling key: %w", err)
	}
	err = idx.table.db.View(func(tx *bbolt.Tx) error {
		raw := tx.Bucket(idx.table.name).Bucket(dataBucketKey).Get(kB)
		if raw == nil {
			return ErrKeyNotFound
		}
		_, idxKeys, err := decodeDatum(raw)
		if err != nil {
			return err
		}
		for _, ik := range idxKeys {
			if len(ik) < 1+len(kB) {
				return fmt.Errorf("glossi: malformed index entry of size %d", len(ik))
			}
			if ik[0] == idx.id {
				// The stored entry key is indexID||indexEntry||primaryKey;
				// strip the id so the seek is in index space, then copy out of
				// the transaction's memory.
				seek = append([]byte(nil), ik[1:]...)
				return nil
			}
		}
		return fmt.Errorf("glossi: no entry for key %v in index %s: %w", k, idx.name, ErrNotIndexed)
	})
	return seek, len(kB), err
}

// Iterate iterates the index in entry order. prefix, if non-empty, constrains
// iteration to index entries beginning with it (in index space, i.e. without
// the internal index id). The key and value exposed via the Iter are only valid
// for the duration of the callback.
func (idx *Index) Iterate(prefixI KV, f func(kvstore.StoreIter) error, opts ...kvstore.IterationOption) error {
	prefix, err := kvstore.ParseKV(prefixI)
	if err != nil {
		return fmt.Errorf("glossi: error marshaling prefix: %w", err)
	}
	o := idx.defaultIterationOptions
	for _, opt := range opts {
		opt(&o)
	}
	bound := append([]byte{idx.id}, prefix...)
	var seek []byte
	if len(o.Seek) > 0 {
		seek = append([]byte{idx.id}, o.Seek...)
	}
	var after []byte
	if o.After != nil {
		after = append([]byte{idx.id}, o.After...)
	}
	run := idx.table.db.View
	if o.Update {
		run = idx.table.db.Update
	}
	return run(func(tx *bbolt.Tx) error {
		tb := tx.Bucket(idx.table.name)
		index := tb.Bucket(indexBucketKey)
		data := tb.Bucket(dataBucketKey)
		c := index.Cursor()
		return walk(c, bound, seek, after, o.Reverse, func(entryKey, k []byte) error {
			raw := data.Get(k)
			if raw == nil {
				return fmt.Errorf("dangling index entry for index %q", idx.name)
			}
			value, idxKeys, err := decodeDatum(raw)
			if err != nil {
				return err
			}
			return f(&Iter{
				k:       k,
				v:       value,
				entry:   entryKey,
				kLen:    len(k),
				table:   idx.table,
				idxKeys: idxKeys,
				update:  o.Update,
				index:   index,
				dataBkt: data,
			})
		})
	})
}

// Iter is an entry yielded during iteration of a Table or Index. Iter
// implements kvstore.StoreIter.
type Iter struct {
	k     []byte
	v     []byte
	entry []byte // index entry key (index iteration only); nil for table iteration
	kLen  int
	// table is the Table the entry belongs to, for resolving index names in
	// CrossIndex.
	table *Table
	// idxKeys is the datum's stored index-entry keys
	// (indexID||indexEntry||primaryKey), decoded alongside the value.
	idxKeys [][]byte

	// update records whether the iteration runs in a read-write transaction
	// (WithUpdate), which Delete requires.
	update  bool
	index   *bbolt.Bucket
	dataBkt *bbolt.Bucket
}

// K returns the primary key for the entry. Valid only for the duration of the
// iteration callback.
func (i *Iter) K() ([]byte, error) { return i.k, nil }

// V provides access to the value bytes. The bytes are only valid for the
// duration of f.
func (i *Iter) V(f func(v []byte) error) error { return f(i.v) }

// Entry provides access to the index entry (without the internal index id or the
// trailing primary key) when iterating an Index. When iterating a Table it
// yields the primary key. The bytes are only valid for the duration of f.
func (i *Iter) Entry(f func(idxB []byte) error) error {
	if i.entry == nil {
		return f(i.k)
	}
	if len(i.entry) < 1+i.kLen {
		return fmt.Errorf("glossi: index entry of size %d is shorter than its primary key of %d bytes", len(i.entry), i.kLen)
	}
	return f(i.entry[1 : len(i.entry)-i.kLen])
}

// Position returns a copy of the entry's full position: for an index, the
// entry followed by the primary key, as Seeker returns it; for a table, the
// primary key.
func (i *Iter) Position() []byte {
	if i.entry == nil {
		return append([]byte(nil), i.k...)
	}
	return append([]byte(nil), i.entry[1:]...)
}

// CrossIndex returns the entry another of the table's indexes generated for
// this iteration entry's datum, letting a scan of one index consult a second
// index's value without decoding the datum. The bytes are in that index's
// entry space, the internal index id and primary-key suffix excluded, matching
// Entry, and are only valid for the duration of the iteration callback. A
// datum with no entry in the named index returns ErrKeyNotFound; a name
// matching no index on the table is an error.
func (i *Iter) CrossIndex(name string) ([]byte, error) {
	var target *Index
	for _, idx := range i.table.indexList() {
		if idx.name == name {
			target = idx
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("glossi: table %q has no index named %q", i.table.name, name)
	}
	for _, ik := range i.idxKeys {
		if len(ik) < 1+len(i.k) {
			return nil, fmt.Errorf("glossi: malformed index entry of size %d", len(ik))
		}
		if ik[0] == target.id {
			return ik[1 : len(ik)-len(i.k)], nil
		}
	}
	return nil, fmt.Errorf("glossi: no entry for this datum in index %s: %w", name, ErrKeyNotFound)
}

// Delete removes the datum at the current entry along with all of its index
// entries. The iteration must have been started with WithUpdate.
func (i *Iter) Delete() error {
	if !i.update {
		return errors.New("glossi: Delete requires WithUpdate")
	}
	raw := i.dataBkt.Get(i.k)
	if raw == nil {
		return ErrKeyNotFound
	}
	_, idxKeys, err := decodeDatum(raw)
	if err != nil {
		return err
	}
	for _, ik := range idxKeys {
		if err := i.index.Delete(ik); err != nil {
			return err
		}
	}
	return i.dataBkt.Delete(i.k)
}

// walk iterates a bbolt cursor. bound constrains iteration to keys with that
// prefix. seek, if non-empty, positions the starting point. after, if non-nil,
// starts strictly after that key instead (see afterWalk). For reverse
// iteration the walk proceeds from the greatest matching key downward.
func walk(c *bbolt.Cursor, bound, seek, after []byte, reverse bool, f func(key, val []byte) error) error {
	if after != nil {
		return afterWalk(c, bound, after, reverse, f)
	}
	if reverse {
		return reverseWalk(c, bound, seek, f)
	}
	return forwardWalk(c, bound, seek, f)
}

// afterWalk walks the keys with prefix bound that lie strictly after the key
// after: above it going forward, below it in reverse. after is an exact key,
// not a prefix, and need not exist.
func afterWalk(c *bbolt.Cursor, bound, after []byte, reverse bool, f func(key, val []byte) error) error {
	inBound := len(bound) == 0 || bytes.HasPrefix(after, bound)
	below := !inBound && bytes.Compare(after, bound) < 0 // after sorts before every bound key
	var k, v []byte
	switch {
	case !reverse && below:
		// Every bound key is above after.
		k, v = c.Seek(bound)
	case !reverse:
		// Above bound's range, the prefix guard ends the walk at once.
		if k, v = c.Seek(after); k != nil && bytes.Equal(k, after) {
			k, v = c.Next()
		}
	case below:
		// No bound key is below after.
		return nil
	case !inBound:
		// Every bound key is below after: start at the greatest of them.
		return reverseWalk(c, bound, nil, f)
	default:
		// The last key below after: step back from the first key at or above
		// it, or from the end when there is none.
		if k, _ = c.Seek(after); k == nil {
			k, v = c.Last()
		} else {
			k, v = c.Prev()
		}
	}
	for ; k != nil; k, v = step(c, reverse) {
		if len(bound) > 0 && !bytes.HasPrefix(k, bound) {
			break
		}
		if err := f(k, v); err != nil {
			if errors.Is(err, ErrEndIteration) {
				return nil
			}
			return err
		}
	}
	return nil
}

func step(c *bbolt.Cursor, reverse bool) ([]byte, []byte) {
	if reverse {
		return c.Prev()
	}
	return c.Next()
}

func forwardWalk(c *bbolt.Cursor, bound, seek []byte, f func(key, val []byte) error) error {
	// bound is the scope (where iteration terminates); seek is an optional
	// start-offset within the scope. If seek precedes bound, clamp it up: a
	// pre-bound seek would land outside the prefix and the HasPrefix check
	// would break on the first iteration, silently returning nothing.
	if len(seek) > 0 && len(bound) > 0 && bytes.Compare(seek, bound) < 0 {
		seek = bound
	}
	var k, v []byte
	switch {
	case len(seek) > 0:
		k, v = c.Seek(seek)
	case len(bound) > 0:
		k, v = c.Seek(bound)
	default:
		k, v = c.First()
	}
	for ; k != nil; k, v = c.Next() {
		if len(bound) > 0 && !bytes.HasPrefix(k, bound) {
			break
		}
		if err := f(k, v); err != nil {
			if errors.Is(err, ErrEndIteration) {
				return nil
			}
			return err
		}
	}
	return nil
}

func reverseWalk(c *bbolt.Cursor, bound, seek []byte, f func(key, val []byte) error) error {
	// See the forwardWalk comment: bound is scope, seek is an optional offset
	// inside it. Clamping seek up to bound prevents a pre-bound seek from
	// positioning us below the scope and terminating immediately on the first
	// HasPrefix check.
	if len(seek) > 0 && len(bound) > 0 && bytes.Compare(seek, bound) < 0 {
		seek = bound
	}
	start := bound
	if len(seek) > 0 {
		start = seek
	}
	var k, v []byte
	if ub := prefixUpperBound(start); ub == nil {
		k, v = c.Last()
	} else if k, _ = c.Seek(ub); k == nil {
		// No key >= ub: the greatest key in the DB is our starting point.
		k, v = c.Last()
	} else {
		// Seek landed on the first key >= ub; step back to the last key < ub.
		k, v = c.Prev()
	}
	for ; k != nil; k, v = c.Prev() {
		if len(bound) > 0 && !bytes.HasPrefix(k, bound) {
			break
		}
		if err := f(k, v); err != nil {
			if errors.Is(err, ErrEndIteration) {
				return nil
			}
			return err
		}
	}
	return nil
}

// prefixUpperBound returns the smallest byte slice that is strictly greater than
// every byte slice having p as a prefix. It returns nil if p consists entirely
// of 0xff bytes (no upper bound exists).
func prefixUpperBound(p []byte) []byte {
	ub := append([]byte(nil), p...)
	for i := len(ub) - 1; i >= 0; i-- {
		if ub[i] != 0xff {
			ub[i]++
			return ub[:i+1]
		}
	}
	return nil
}
