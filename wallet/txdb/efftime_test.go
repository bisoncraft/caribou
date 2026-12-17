// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package txdb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/kvstore/engine"
)

// These tests pin the effective time a transaction is ordered by when it has
// no timestamp: the last effective time it had, or the store time when it is
// new. They run on both engines (-tags mobile).

// setClock makes db's store time sec.
func setClock(db *TxDB, sec int64) {
	db.now = func() time.Time { return time.Unix(sec, 0) }
}

// effTimeOf returns the effective time a stored transaction is ordered by, read
// from its time index entry.
func effTimeOf(t *testing.T, db *TxDB, net uint32, id string) uint64 {
	t.Helper()
	seek, err := db.timeIndex.Seeker(txKey(net, id))
	if err != nil {
		t.Fatalf("Seeker(%s): %v", id, err)
	}
	return binary.BigEndian.Uint64(seek[:8])
}

func mustStore(t *testing.T, db *TxDB, wt *WalletTransaction) {
	t.Helper()
	if err := db.NetworkTxDB(wt.NetworkID).StoreTx(wt); err != nil {
		t.Fatalf("StoreTx(%s): %v", wt.ID, err)
	}
}

func mustStoreTxs(t *testing.T, db *TxDB, net uint32, wts ...*WalletTransaction) {
	t.Helper()
	if err := db.NetworkTxDB(net).StoreTxs(wts); err != nil {
		t.Fatalf("StoreTxs: %v", err)
	}
}

func checkEffTime(t *testing.T, db *TxDB, net uint32, id string, want uint64) {
	t.Helper()
	if got := effTimeOf(t, db, net, id); got != want {
		t.Fatalf("%s is ordered at %d, want %d", id, got, want)
	}
}

// TestUntimedRowKeepsTime stores transactions without a timestamp again at a
// later store time. They keep the time of their first store, whether pending,
// confirmed or rejected, and whether stored alone or in a batch.
func TestUntimedRowKeepsTime(t *testing.T) {
	db := newTestTxDB(t)
	confirmed := tx(netB, "confirmed", 5, 0)
	rejected := tx(netB, "rejected", 0, 0)
	rejected.Rejected = true
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "pending", 0, 0))
	mustStore(t, db, confirmed)
	mustStoreTxs(t, db, netB, rejected, tx(netB, "batched", 0, 0))

	setClock(db, 2000)
	mustStore(t, db, tx(netB, "pending", 0, 0))
	mustStoreTxs(t, db, netB, confirmed, rejected, tx(netB, "batched", 0, 0))
	for _, id := range []string{"pending", "confirmed", "rejected", "batched"} {
		checkEffTime(t, db, netB, id, 1000)
	}

	// A new transaction gets the store time.
	mustStore(t, db, tx(netB, "new", 0, 0))
	checkEffTime(t, db, netB, "new", 2000)
}

// TestUntimedRowReorganized stores a mined transaction, then the same
// transaction without a timestamp, as after a reorganization took it out of
// its block. It keeps its block time until it is mined again.
func TestUntimedRowReorganized(t *testing.T) {
	db := newTestTxDB(t)
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 10, 500))
	setClock(db, 2000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	checkEffTime(t, db, netB, "a", 500)
	mustStore(t, db, tx(netB, "a", 12, 700))
	checkEffTime(t, db, netB, "a", 700)
}

// TestBatchRepeatedIDs stores batches that hold one transaction more than once.
// A copy without a timestamp takes the time an earlier copy in the same batch
// set; the last copy is the one stored.
func TestBatchRepeatedIDs(t *testing.T) {
	tests := []struct {
		name string
		// pre, when set, is stored at time 1000 before the batch.
		pre   *WalletTransaction
		batch []*WalletTransaction
		want  uint64
	}{{
		name:  "timestamped, then untimed",
		batch: []*WalletTransaction{tx(netB, "a", 10, 500), tx(netB, "a", 0, 0)},
		want:  500,
	}, {
		name:  "untimed, then timestamped",
		batch: []*WalletTransaction{tx(netB, "a", 0, 0), tx(netB, "a", 10, 500)},
		want:  500,
	}, {
		name:  "untimed twice, new",
		batch: []*WalletTransaction{tx(netB, "a", 0, 0), tx(netB, "a", 0, 0)},
		want:  3000,
	}, {
		name:  "untimed twice, stored before",
		pre:   tx(netB, "a", 0, 0),
		batch: []*WalletTransaction{tx(netB, "a", 0, 0), tx(netB, "a", 0, 0)},
		want:  1000,
	}, {
		name:  "stored before, timestamped, then untimed",
		pre:   tx(netB, "a", 0, 0),
		batch: []*WalletTransaction{tx(netB, "a", 10, 500), tx(netB, "a", 0, 0)},
		want:  500,
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newTestTxDB(t)
			if tt.pre != nil {
				setClock(db, 1000)
				mustStore(t, db, tt.pre)
			}
			setClock(db, 3000)
			mustStoreTxs(t, db, netB, tt.batch...)
			checkEffTime(t, db, netB, "a", tt.want)
		})
	}
}

// TestRemovedRowGetsNewTime removes a transaction and stores it again: it is new
// again, so it gets the store time, not the time it had before removal.
func TestRemovedRowGetsNewTime(t *testing.T) {
	db := newTestTxDB(t)
	ndb := db.NetworkTxDB(netB)
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	if err := ndb.RemoveTx("a"); err != nil {
		t.Fatalf("RemoveTx: %v", err)
	}
	setClock(db, 2000)
	mustStoreTxs(t, db, netB, tx(netB, "a", 0, 0))
	checkEffTime(t, db, netB, "a", 2000)
}

// TestReopenKeepsTime stores a transaction without a timestamp, reopens the
// database and stores it again: it keeps its time across the restart.
func TestReopenKeepsTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tx.db")
	log := util.NewLogger("T", util.LevelInfo, os.Stdout)
	db, err := New(path, log)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	db, err = New(path, log)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	setClock(db, 2000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	checkEffTime(t, db, netB, "a", 1000)
}

// faultStore wraps the build's engine so a test can make the time lookup or the
// commit of the txs table fail, replace the time index function, or run code
// as the time lookup and each write to the txs table are called.
type faultStore struct {
	Store
	mtx      sync.Mutex
	seekErr  error     // returned by the time index's EntryForKey
	setErr   error     // returned by Set and SetBatch on the txs table
	timeFunc IndexFunc // when set, generates the time index entries
	// onLookup runs after the time index's EntryForKey has read the entry.
	onLookup func()
	// onWrite runs as Set, SetBatch or Delete on the txs table is called,
	// before the write, with the method's name.
	onWrite func(method string)
	// onVisit runs for each entry a time index iteration visits.
	onVisit func()
}

type faultHooks struct {
	seekErr, setErr error
	timeFunc        IndexFunc
	onLookup        func()
	onWrite         func(string)
	onVisit         func()
}

func (s *faultStore) hooks() faultHooks {
	s.mtx.Lock()
	defer s.mtx.Unlock()
	return faultHooks{s.seekErr, s.setErr, s.timeFunc, s.onLookup, s.onWrite, s.onVisit}
}

func (s *faultStore) set(f func(*faultStore)) {
	s.mtx.Lock()
	defer s.mtx.Unlock()
	f(s)
}

func (s *faultStore) Table(name string) (StoreTable, error) {
	tbl, err := s.Store.Table(name)
	if err != nil || name != txsTableName {
		return tbl, err
	}
	return &faultTable{StoreTable: tbl, s: s}, nil
}

type faultTable struct {
	StoreTable
	s *faultStore
}

func (t *faultTable) AddIndex(name string, f IndexFunc) (StoreIndex, error) {
	if name != timeIndexName {
		return t.StoreTable.AddIndex(name, f)
	}
	idx, err := t.StoreTable.AddIndex(name, func(k, v KV) ([]byte, error) {
		if tf := t.s.hooks().timeFunc; tf != nil {
			return tf(k, v)
		}
		return f(k, v)
	})
	if err != nil {
		return nil, err
	}
	return &faultIndex{StoreIndex: idx, s: t.s}, nil
}

func (t *faultTable) write(method string) error {
	h := t.s.hooks()
	if h.onWrite != nil {
		h.onWrite(method)
	}
	if method != "Delete" {
		return h.setErr
	}
	return nil
}

func (t *faultTable) Set(k, v KV, opts ...SetOption) error {
	if err := t.write("Set"); err != nil {
		return err
	}
	return t.StoreTable.Set(k, v, opts...)
}

func (t *faultTable) SetBatch(entries []BatchEntry, opts ...SetOption) error {
	if err := t.write("SetBatch"); err != nil {
		return err
	}
	return t.StoreTable.SetBatch(entries, opts...)
}

func (t *faultTable) Delete(k KV) error {
	if err := t.write("Delete"); err != nil {
		return err
	}
	return t.StoreTable.Delete(k)
}

type faultIndex struct {
	StoreIndex
	s *faultStore
}

func (i *faultIndex) Iterate(prefix KV, f func(StoreIter) error, opts ...IterationOption) error {
	onVisit := i.s.hooks().onVisit
	return i.StoreIndex.Iterate(prefix, func(it StoreIter) error {
		if onVisit != nil {
			onVisit()
		}
		return f(it)
	}, opts...)
}

func (i *faultIndex) EntryForKey(k KV) ([]byte, error) {
	h := i.s.hooks()
	entry, err := i.StoreIndex.EntryForKey(k)
	// The hook runs after the time is read, while the store that asked is
	// between its lookup and its commit.
	if h.onLookup != nil {
		h.onLookup()
	}
	if h.seekErr != nil {
		return nil, h.seekErr
	}
	return entry, err
}

func newFaultTxDB(t *testing.T) (*TxDB, *faultStore) {
	t.Helper()
	log := util.NewLogger("T", util.LevelInfo, os.Stdout)
	store, err := engine.New(filepath.Join(t.TempDir(), "tx.db"), log)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	fs := &faultStore{Store: store}
	db, err := newTxDB(fs, log)
	if err != nil {
		t.Fatalf("newTxDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, fs
}

// TestBadStoredTime stores a transaction whose time entry is wrong: a time
// shorter than 8 bytes, which an engine follows with its intact suffix, or no
// time entry at all. A later store of it without a timestamp must fail rather
// than read a time out of the suffix or treat the row as new, and must leave
// the stored row as it was. A store with a timestamp needs no lookup.
func TestBadStoredTime(t *testing.T) {
	for _, tt := range []struct {
		name string
		f    IndexFunc
	}{
		{"short time", func(KV, KV) ([]byte, error) { return []byte{0, 0, 0, 1}, nil }},
		{"no time entry", func(KV, KV) ([]byte, error) { return nil, ErrNotIndexed }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, fs := newFaultTxDB(t)
			ndb := db.NetworkTxDB(netB)
			setClock(db, 1000)
			fs.set(func(s *faultStore) { s.timeFunc = tt.f })
			mustStore(t, db, tx(netB, "a", 0, 0))
			fs.set(func(s *faultStore) { s.timeFunc = nil })

			changed := tx(netB, "a", 0, 0)
			changed.Amount = 2
			if err := ndb.StoreTx(changed); err == nil {
				t.Error("StoreTx succeeded despite the bad stored time")
			}
			if err := ndb.StoreTxs([]*WalletTransaction{changed}); err == nil {
				t.Error("StoreTxs succeeded despite the bad stored time")
			}
			got, err := ndb.GetTx("a")
			if err != nil || got == nil || got.Amount != 1 {
				t.Fatalf("stored row after failed stores = %+v, %v; want amount 1", got, err)
			}
			timed := tx(netB, "a", 10, 500)
			mustStore(t, db, timed)
			checkEffTime(t, db, netB, "a", 500)
		})
	}
}

// TestTimeLookupFails makes the time lookup fail. A store of a transaction
// without a timestamp must fail and leave the stored row as it was; one with a
// timestamp needs no lookup.
func TestTimeLookupFails(t *testing.T) {
	db, fs := newFaultTxDB(t)
	ndb := db.NetworkTxDB(netB)
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	fs.set(func(s *faultStore) { s.seekErr = errors.New("lookup failed") })

	changed := tx(netB, "a", 0, 0)
	changed.Amount = 2
	if err := ndb.StoreTx(changed); err == nil {
		t.Fatal("StoreTx succeeded despite the failed lookup")
	}
	if err := ndb.StoreTxs([]*WalletTransaction{changed}); err == nil {
		t.Fatal("StoreTxs succeeded despite the failed lookup")
	}
	got, err := ndb.GetTx("a")
	if err != nil || got == nil || got.Amount != 1 {
		t.Fatalf("stored row after failed stores = %+v, %v; want amount 1", got, err)
	}
	mustStore(t, db, tx(netB, "b", 10, 500))
	mustStoreTxs(t, db, netB, tx(netB, "c", 10, 600))
}

// TestFailedCommitKeepsTime makes a commit fail. The next successful store of
// the transaction keeps the time it had before the failure.
func TestFailedCommitKeepsTime(t *testing.T) {
	boom := errors.New("commit failed")
	db, fs := newFaultTxDB(t)
	ndb := db.NetworkTxDB(netB)
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	mustStore(t, db, tx(netB, "b", 0, 0))

	setClock(db, 2000)
	fs.set(func(s *faultStore) { s.setErr = boom })
	if err := ndb.StoreTx(tx(netB, "a", 0, 0)); !errors.Is(err, boom) {
		t.Fatalf("StoreTx = %v, want the commit error", err)
	}
	if err := ndb.StoreTxs([]*WalletTransaction{tx(netB, "b", 0, 0)}); !errors.Is(err, boom) {
		t.Fatalf("StoreTxs = %v, want the commit error", err)
	}
	fs.set(func(s *faultStore) { s.setErr = nil })

	setClock(db, 3000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	mustStoreTxs(t, db, netB, tx(netB, "b", 0, 0))
	checkEffTime(t, db, netB, "a", 1000)
	checkEffTime(t, db, netB, "b", 1000)
}

// TestWritesHoldLock checks, from inside the time lookup and each write to the
// txs table, that the write lock is held: a TryLock that succeeds there means
// another write could have landed between a store's lookup and its commit.
func TestWritesHoldLock(t *testing.T) {
	db, fs := newFaultTxDB(t)
	ndb := db.NetworkTxDB(netB)
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	mustStore(t, db, tx(netB, "b", 0, 0))

	var mtx sync.Mutex
	ran := make(map[string]bool)
	probe := func(where string) {
		mtx.Lock()
		ran[where] = true
		mtx.Unlock()
		if db.writeMtx.TryLock() {
			db.writeMtx.Unlock()
			t.Errorf("%s ran without the write lock", where)
		}
	}
	fs.set(func(s *faultStore) {
		s.onLookup = func() { probe("time lookup") }
		s.onWrite = probe
	})
	mustStore(t, db, tx(netB, "a", 0, 0))
	mustStoreTxs(t, db, netB, tx(netB, "b", 0, 0))
	if err := ndb.RemoveTx("a"); err != nil {
		t.Fatalf("RemoveTx: %v", err)
	}
	for _, where := range []string{"time lookup", "Set", "SetBatch", "Delete"} {
		if !ran[where] {
			t.Errorf("the %s hook never ran", where)
		}
	}
}

// TestRemoveDuringStore removes a transaction while a store of it sits between
// its time lookup and its commit. It is a stress case for the write lock (the
// timing-independent check is TestWritesHoldLock): either the store lands
// first and the removal deletes the row, or the removal lands first and the
// store makes a new row at the store time. The store must not bring the row
// back at the time it read before the removal.
func TestRemoveDuringStore(t *testing.T) {
	db, fs := newFaultTxDB(t)
	ndb := db.NetworkTxDB(netB)
	setClock(db, 1000)
	mustStore(t, db, tx(netB, "a", 0, 0))
	setClock(db, 5000)

	removed := make(chan error, 1)
	var once sync.Once
	hooked := false
	fs.set(func(s *faultStore) {
		s.onLookup = func() {
			once.Do(func() {
				hooked = true
				go func() { removed <- ndb.RemoveTx("a") }()
				// Give the removal the chance to land while the store is
				// between its lookup and its commit.
				time.Sleep(200 * time.Millisecond)
			})
		}
	})
	mustStore(t, db, tx(netB, "a", 0, 0))
	if !hooked {
		t.Fatal("the store did not look up a time")
	}
	if err := <-removed; err != nil {
		t.Fatalf("RemoveTx: %v", err)
	}

	got, err := ndb.GetTx("a")
	if err != nil {
		t.Fatalf("GetTx: %v", err)
	}
	if got != nil && effTimeOf(t, db, netB, "a") == 1000 {
		t.Fatal("the removed row came back at the time it had before removal")
	}
}

// TestConcurrentUniqueValueStores stores many transactions at once on one
// network, each with a different ID and the same value in a unique index, as
// competing sends at one account nonce are. Each store replaces the row
// holding the value, so exactly one row and one index entry must remain.
func TestConcurrentUniqueValueStores(t *testing.T) {
	const rounds, n = 20, 16
	for round := 0; round < rounds; round++ {
		db := newTestTxDB(t)
		ndb := db.NetworkTxDB(netB)
		idx, err := ndb.AddUniqueTxIndex("nonce", nonceIndex)
		if err != nil {
			t.Fatalf("AddUniqueTxIndex: %v", err)
		}
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if err := ndb.StoreTx(tx(netB, fmt.Sprintf("send%02d", i), 0, uint64(1000+i))); err != nil {
					t.Errorf("StoreTx %d: %v", i, err)
				}
			}(i)
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		resp, err := ndb.GetTxs(&TxHistoryRequest{})
		if err != nil {
			t.Fatalf("GetTxs: %v", err)
		}
		var entries int
		if err := idx.Iterate(nil, func(*WalletTransaction) error { entries++; return nil }); err != nil {
			t.Fatalf("Iterate: %v", err)
		}
		if len(resp.Txs) != 1 || entries != 1 {
			t.Fatalf("round %d: %d rows and %d index entries remain, want 1 and 1", round, len(resp.Txs), entries)
		}
	}
}
