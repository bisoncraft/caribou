// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package lexi

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/bisoncraft/caribou/util/kvstore"
	"github.com/dgraph-io/badger/v4"
)

const (
	// ErrEndIteration can be returned from the function passed to Iterate
	// to end iteration. No error will be returned from Iterate.
	ErrEndIteration = kvstore.ErrEndIteration
	// ErrNotIndexed can be returned from the function passed to AddIndex
	// to indicate that a datum should not be added to the index.
	ErrNotIndexed = kvstore.ErrNotIndexed
)

// Index is just a lexicographically-ordered list of byte slices. An Index is
// associated with a Table, and a datum inserted into a table can put entries
// into the Index. The Index can be iterated to view sorted data in the table.
// Index implements kvstore.StoreIndex.
type Index struct {
	*DB
	name                    string
	table                   *Table
	prefix                  keyPrefix
	f                       kvstore.IndexFunc
	unique                  bool
	defaultIterationOptions kvstore.IterationOpts
}

// addIndex registers an index on the table. Registering a name the table
// already has publishes a new Index with the same stored prefix in the old
// one's place, as a wallet that reconnects does; changing its uniqueness is an
// error. The prefix is claimed before the registry lock is taken, so no
// registry lock is held across a transaction.
func (t *Table) addIndex(name string, f kvstore.IndexFunc, unique bool) (*Index, error) {
	regName, err := kvstore.IndexRegistryName(t.name, name)
	if err != nil {
		return nil, fmt.Errorf("lexi: %w", err)
	}
	p, err := t.prefixForName(regName)
	if err != nil {
		return nil, err
	}
	idx := &Index{
		DB:     t.DB,
		name:   name,
		table:  t,
		prefix: p,
		f:      f,
		unique: unique,
	}
	if err := t.publishIndex(idx); err != nil {
		return nil, err
	}
	return idx, nil
}

// AddIndex adds an index to a Table. After an index is added, every item
// added to the Table with Set will automatically generate a corresponding
// entry in this index.
func (t *Table) AddIndex(name string, f kvstore.IndexFunc) (kvstore.StoreIndex, error) {
	idx, err := t.addIndex(name, f, false)
	if err != nil {
		return nil, err
	}
	return idx, nil
}

// AddUniqueIndex adds a unique index to a Table. After an index is added, every
// item added to the Table with Set will automatically generate a corresponding
// entry in this index. The unique index guarantees that no two entries in the
// index have the same value. If you attempt to add an entry that would create a
// duplicate in the unique index, an error will be returned. However, if Set() is
// called with the WithReplace() option, the existing entry will be overwritten
// instead.
func (t *Table) AddUniqueIndex(name string, f kvstore.IndexFunc) (kvstore.StoreIndex, error) {
	idx, err := t.addIndex(name, f, true)
	if err != nil {
		return nil, err
	}
	return idx, nil
}

// uniqueIndexConflictError is returned when a unique index conflict is encountered.
// The caller should delete the table entry identified by conflictKeyID before adding
// the new entry.
type uniqueIndexConflictError struct {
	indexName     string
	conflictKeyID KeyID
}

func (e uniqueIndexConflictError) Error() string {
	return fmt.Sprintf("unique index conflict on %s", e.indexName)
}

func (idx *Index) checkForIndexConflict(txn *badger.Txn, idxB []byte, updatingKeyID KeyID) error {
	conflictPrefix := PrefixedKey(idx.prefix, idxB)
	// The scan matches conflictPrefix as a byte prefix, so with
	// variable-length index values it also visits entries for longer values
	// that begin with idxB. Only an entry of exactly prefix+value+KeyID
	// length holds this value; anything longer is a different,
	// non-conflicting value and must be skipped, or inserting "a" would
	// report a conflict with an existing "ab" - and under WithReplace evict
	// its row.
	entryLen := len(conflictPrefix) + KeyIDSize

	var conflictKeyID KeyID
	var foundConflict bool

	err := iteratePrefix(txn, conflictPrefix, nil, func(iter *badger.Iterator) error {
		item := iter.Item()
		key := item.Key()

		if len(key) < PrefixSize+KeyIDSize {
			return fmt.Errorf("index entry too small. length = %d", len(key))
		}
		if len(key) != entryLen {
			return nil
		}

		existingKeyID := newKeyIDFromBytes(key[len(key)-KeyIDSize:])

		if existingKeyID != updatingKeyID {
			conflictKeyID = existingKeyID
			foundConflict = true
			return ErrEndIteration
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("error checking for index uniqueness: %w", err)
	}

	if foundConflict {
		return uniqueIndexConflictError{
			indexName:     idx.name,
			conflictKeyID: conflictKeyID,
		}
	}

	return nil
}

// add adds an entry to the index. If this element is not required to be
// indexed, a nil byte slice is returned and no error is returned.
func (idx *Index) add(txn *badger.Txn, k, v KV, keyID KeyID) ([]byte, error) {
	idxB, err := idx.f(k, v)
	if err != nil {
		if errors.Is(err, ErrNotIndexed) {
			return nil, nil
		}
		return nil, fmt.Errorf("error getting index value: %w", err)
	}
	b := PrefixedKey(idx.prefix, append(idxB, keyID[:]...))

	if idx.unique {
		if err := idx.checkForIndexConflict(txn, idxB, keyID); err != nil {
			return nil, err
		}
	}

	if err := txn.Set(b, nil); err != nil {
		return nil, fmt.Errorf("error writing index entry: %w", err)
	}
	return b, nil
}

// UseDefaultIterationOptions sets default options for Iterate.
func (idx *Index) UseDefaultIterationOptions(optss ...kvstore.IterationOption) {
	for i := range optss {
		optss[i](&idx.defaultIterationOptions)
	}
}

// Seeker is the bytes to use for setting the start entry (the "seek") for an
// index entry. k is the key associated with the table value. The seek is the
// row's own entry in this index (in index space, ready for WithSeek), so an
// iteration started from it visits that row first in either direction. A key
// with no row, or a row that generated no entry in this index, returns
// ErrKeyNotFound.
func (idx *Index) Seeker(k KV) ([]byte, error) {
	seek, err := idx.storedEntry(k)
	if errors.Is(err, ErrNotIndexed) {
		return nil, fmt.Errorf("no entry for key %v in index %s: %w", k, idx.name, ErrKeyNotFound)
	}
	return seek, err
}

// EntryForKey returns the entry this index's function generated for the row
// at k, without the KeyID suffix, as a copy. A key with no row returns
// ErrKeyNotFound; a row that generated no entry in this index returns
// ErrNotIndexed.
func (idx *Index) EntryForKey(k KV) ([]byte, error) {
	seek, err := idx.storedEntry(k)
	if err != nil {
		return nil, err
	}
	return CloneBytes(seek[:len(seek)-KeyIDSize]), nil
}

// storedEntry returns the row's entry in this index, in index space with the
// KeyID suffix, as a copy. A key with no row returns ErrKeyNotFound; a row
// that generated no entry in this index returns ErrNotIndexed.
func (idx *Index) storedEntry(k KV) (seek []byte, err error) {
	kB, err := kvstore.ParseKV(k)
	if err != nil {
		return nil, fmt.Errorf("error marshaling key: %w", err)
	}
	err = idx.View(func(txn *badger.Txn) error {
		d, err := idx.table.get(txn, kB)
		if err != nil {
			return err
		}
		for _, idxB := range d.indexes {
			if len(idxB) < PrefixSize+KeyIDSize {
				return fmt.Errorf("malformed index entry of size %d", len(idxB))
			}
			if idx.prefix == keyPrefix(idxB[:PrefixSize]) {
				seek = CloneBytes(idxB[PrefixSize:])
				return nil
			}
		}
		return fmt.Errorf("no entry for key %v in index %s: %w", k, idx.name, ErrNotIndexed)
	})
	return seek, err
}

// Iter is an entry in the Index or Table. The caller can use Iter to access and
// delete data associated with the entry and it's datum. Iter implements
// kvstore.StoreIter.
type Iter struct {
	table   *Table
	isIndex bool
	item    *badger.Item
	txn     *badger.Txn
	// keyID is set during index iteration, where the entry carries it. Table
	// iteration reads it from the datum when it is needed.
	keyID KeyID
	d     *datum
	// update records whether the iteration runs in a read-write transaction
	// (WithUpdate), which Delete requires.
	update bool
	// k is the caller's key, set during table iteration where the row key
	// already carries it. Nil during index iteration, where K resolves it
	// through the KeyID→key map.
	k []byte
}

// V gives access to the datum bytes. The byte slice passed to f is only valid
// for the duration of the function call. The caller should make a copy if they
// intend to use the bytes outside of the scope of f.
func (i *Iter) V(f func(vB []byte) error) error {
	d, err := i.datum()
	if err != nil {
		return err
	}
	return f(d.v)
}

// K is the key for the datum.
func (i *Iter) K() ([]byte, error) {
	if i.k != nil {
		return CloneBytes(i.k), nil
	}
	kB, err := i.table.keyForID(i.txn, i.keyID)
	if err != nil {
		if errors.Is(err, ErrKeyNotFound) {
			return nil, fmt.Errorf("dangling entry for table %q: %w", i.table.name, err)
		}
		return nil, err
	}
	i.k = kB
	return CloneBytes(kB), nil
}

// Entry is the actual index entry when iterating an Index. When iterating a
// Table it yields the primary key. As with V, the byte slice passed to f is
// only valid for the duration of the function call; the caller must copy it
// to use it beyond f's scope.
func (i *Iter) Entry(f func(idxB []byte) error) error {
	if !i.isIndex {
		return f(i.k)
	}
	k := i.item.Key()
	if len(k) < PrefixSize+KeyIDSize {
		return fmt.Errorf("index entry too small. length = %d", len(k))
	}
	return f(k[PrefixSize : len(k)-KeyIDSize])
}

// Position returns a copy of the entry's full position: for an index, the
// entry followed by its KeyID, as Seeker returns it; for a table, the primary
// key.
func (i *Iter) Position() []byte {
	if !i.isIndex {
		return CloneBytes(i.k)
	}
	return CloneBytes(i.item.Key()[PrefixSize:])
}

// CrossIndex returns the entry another of the table's indexes generated for
// this iteration entry's datum, letting a scan of one index consult a second
// index's value without decoding the datum. The bytes are in that index's
// entry space, the KeyID suffix excluded, matching Entry. A datum with no
// entry in the named index returns ErrKeyNotFound; a name matching no index
// on the table is an error.
func (i *Iter) CrossIndex(name string) ([]byte, error) {
	var target *Index
	for _, idx := range i.table.indexList() {
		if idx.name == name {
			target = idx
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("table %q has no index named %q", i.table.name, name)
	}
	d, err := i.datum()
	if err != nil {
		return nil, fmt.Errorf("could not get datum for cross-index: %w", err)
	}
	for _, idxB := range d.indexes {
		if len(idxB) < PrefixSize+KeyIDSize {
			return nil, fmt.Errorf("malformed index entry of size %d", len(idxB))
		}
		if target.prefix == keyPrefix(idxB[:PrefixSize]) {
			return idxB[PrefixSize : len(idxB)-KeyIDSize], nil
		}
	}
	return nil, fmt.Errorf("no entry for this datum in index %s: %w", name, ErrKeyNotFound)
}

func (i *Iter) datum() (_ *datum, err error) {
	if i.d != nil {
		return i.d, nil
	}
	if !i.isIndex {
		// Table iteration sits on the row itself; decode the value in place.
		err = i.item.Value(func(dB []byte) error {
			d, err := decodeDatum(dB)
			if err != nil {
				return fmt.Errorf("error decoding datum: %w", err)
			}
			i.d = d
			return nil
		})
		if err != nil {
			return nil, err
		}
		return i.d, nil
	}
	// Index iteration: resolve the row through the KeyID→key map.
	kB, err := i.K()
	if err != nil {
		return nil, err
	}
	i.d, err = i.table.get(i.txn, kB)
	if err != nil {
		if errors.Is(err, ErrKeyNotFound) {
			return nil, fmt.Errorf("dangling entry for table %q: %w", i.table.name, err)
		}
		return nil, err
	}
	return i.d, nil
}

// Delete deletes the indexed datum and any associated index entries. The
// iteration must have been started with WithUpdate.
func (i *Iter) Delete() error {
	if !i.update {
		return errors.New("lexi: Delete requires WithUpdate")
	}
	d, err := i.datum()
	if err != nil {
		return err
	}
	kB, err := i.K()
	if err != nil {
		return err
	}
	return i.table.deleteDatum(i.txn, kB, d)
}

// Iterate iterates the index, providing access to the index entry, datum, and
// datum key via the Iter.
func (idx *Index) Iterate(prefixI KV, f func(kvstore.StoreIter) error, iterOpts ...kvstore.IterationOption) error {
	return idx.iterate(idx.prefix[:], idx.table, idx.defaultIterationOptions, true, prefixI, f, iterOpts...)
}

// iterate iterates a table or index. base is the byte range the iteration is
// confined to: an index's own prefix, or a table's row prefix. The caller's
// prefix and seek are appended to it, so both are interpreted in the space that
// range is ordered by - index-entry order for an index, user-key order for a
// table.
func (db *DB) iterate(base []byte, table *Table, io kvstore.IterationOpts, isIndex bool, prefixI KV, f func(kvstore.StoreIter) error, iterOpts ...kvstore.IterationOption) error {
	prefix, err := kvstore.ParseKV(prefixI)
	if err != nil {
		return err
	}
	for i := range iterOpts {
		iterOpts[i](&io)
	}
	iterFunc := iteratePrefix
	if io.Reverse {
		iterFunc = reverseIteratePrefix
	}
	if io.After != nil {
		iterFunc = func(txn *badger.Txn, prefix, after []byte, f func(iter *badger.Iterator) error, iterOpts ...badgerIterationOption) error {
			return iterateAfter(txn, prefix, after, io.Reverse, f, iterOpts...)
		}
	}
	viewUpdate := db.View
	if io.Update {
		viewUpdate = db.Update
	}
	joined := func(b []byte) []byte {
		k := make([]byte, len(base)+len(b))
		copy(k, base)
		copy(k[len(base):], b)
		return k
	}
	var seek []byte
	if len(io.Seek) > 0 {
		seek = joined(io.Seek)
	}
	if io.After != nil {
		seek = joined(io.After)
	}
	return viewUpdate(func(txn *badger.Txn) error {
		return iterFunc(txn, joined(prefix), seek, func(iter *badger.Iterator) error {
			item := iter.Item()
			k := item.Key()

			it := &Iter{
				isIndex: isIndex,
				table:   table,
				item:    item,
				txn:     txn,
				update:  io.Update,
			}
			if isIndex {
				if len(k) < PrefixSize+KeyIDSize {
					return fmt.Errorf("invalid index entry length %d", len(k))
				}
				it.keyID = newKeyIDFromBytes(k[len(k)-KeyIDSize:])
				return f(it)
			}
			// Table iteration: the entry is the row itself, so the key past the
			// base is the caller's key and the value is the datum, which
			// Iter.datum decodes on demand.
			if len(k) <= len(base) {
				return fmt.Errorf("invalid table row key length %d", len(k))
			}
			it.k = k[len(base):]
			return f(it)
		})
	})
}

type badgerIterationOption func(opts *badger.IteratorOptions)

func withPrefetchSize(n int) badgerIterationOption {
	return func(opts *badger.IteratorOptions) {
		opts.PrefetchSize = n
	}
}

func iteratePrefix(txn *badger.Txn, prefix, seek []byte, f func(iter *badger.Iterator) error, iterOpts ...badgerIterationOption) error {
	opts := badger.DefaultIteratorOptions
	opts.Prefix = prefix
	for i := range iterOpts {
		iterOpts[i](&opts)
	}
	iter := txn.NewIterator(opts)
	defer iter.Close()

	if len(seek) == 0 {
		iter.Rewind()
	} else {
		iter.Seek(seek)
	}

	for ; iter.Valid(); iter.Next() {
		if err := f(iter); err != nil {
			if errors.Is(err, ErrEndIteration) {
				return nil
			}
			return err
		}
	}
	return nil
}

// maxKeySize is the longest key Badger accepts (badger/v4 txn.go).
const maxKeySize = 65000

// seekLast positions a reverse iterator on the greatest key with the prefix.
// It first seeks to the prefix's increment, which lands on the greatest key
// with the prefix unless a key equal to the increment exists. In that case
// the iterator holds that key but Valid reports false for it, since it lacks
// the prefix, so it cannot be stepped past. The fallback, also used for a
// prefix of only 0xff bytes, which has no increment, seeks to the prefix
// followed by 0xff bytes past Badger's longest key, which sorts above every
// key with the prefix and below every greater key without it.
func seekLast(it *badger.Iterator, prefix []byte) {
	tweaked := make([]byte, len(prefix))
	copy(tweaked, prefix)
	n := len(prefix)
	for n > 0 {
		if tweaked[n-1] == 0xff {
			n -= 1
		} else {
			tweaked[n-1] += 1
			break
		}
	}
	tweaked = tweaked[0:n]
	if n > 0 || len(prefix) == 0 {
		it.Seek(tweaked)
		if it.Valid() || len(prefix) == 0 {
			return
		}
	}
	// A prefix of only 0xff bytes has no increment: an empty seek would land
	// on the prefix itself in reverse and miss every key extending it.
	last := bytes.Repeat([]byte{0xff}, max(maxKeySize+1, len(prefix)+1))
	copy(last, prefix)
	it.Seek(last)
}

// iterateAfter iterates the keys with the prefix that lie strictly after the
// key after: above it going forward, below it in reverse. after is an exact
// key, not a prefix, and need not exist.
func iterateAfter(txn *badger.Txn, prefix, after []byte, reverse bool, f func(iter *badger.Iterator) error, iterOpts ...badgerIterationOption) error {
	inPrefix := bytes.HasPrefix(after, prefix)
	below := !inPrefix && bytes.Compare(after, prefix) < 0 // after sorts before every prefixed key
	if !inPrefix && below == reverse {
		// Forward from above the prefix's range, or in reverse from below it,
		// there is nothing to visit.
		return nil
	}
	opts := badger.DefaultIteratorOptions
	opts.Prefix = prefix
	opts.Reverse = reverse
	for i := range iterOpts {
		iterOpts[i](&opts)
	}
	iter := txn.NewIterator(opts)
	defer iter.Close()

	switch {
	case !inPrefix && reverse:
		// Every prefixed key is below after.
		seekLast(iter, prefix)
	case !inPrefix:
		// Every prefixed key is above after.
		iter.Rewind()
	default:
		// Seek lands on after itself when it exists, which is skipped, or on
		// the nearest key past it in the iteration's direction.
		iter.Seek(after)
		if iter.ValidForPrefix(prefix) && bytes.Equal(iter.Item().Key(), after) {
			iter.Next()
		}
	}
	for ; iter.ValidForPrefix(prefix); iter.Next() {
		if err := f(iter); err != nil {
			if errors.Is(err, ErrEndIteration) {
				return nil
			}
			return err
		}
	}
	return nil
}

func reverseIteratePrefix(txn *badger.Txn, prefix, seek []byte, f func(iter *badger.Iterator) error, iterOpts ...badgerIterationOption) error {
	opts := badger.DefaultIteratorOptions
	opts.Prefix = prefix
	opts.Reverse = true
	for i := range iterOpts {
		iterOpts[i](&opts)
	}
	iter := txn.NewIterator(opts)
	defer iter.Close()

	if len(seek) == 0 {
		seekLast(iter, prefix)
	} else {
		iter.Seek(append(seek, lastKeyID[:]...))
	}

	for ; iter.ValidForPrefix(prefix); iter.Next() {
		if err := f(iter); err != nil {
			if errors.Is(err, ErrEndIteration) {
				return nil
			}
			return err
		}
	}
	return nil
}
