// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package txdb

import (
	"fmt"
	"sync"
	"testing"
)

// These tests open the master transaction database the way Core does when
// several wallets connect at once: each network opens its own auxiliary tables
// and registers its own indexes on the shared txs table at the same time. Run
// them with -race as well, and under both engines (-tags mobile).

// TestConcurrentNetworkTables opens one auxiliary table per network at once,
// then checks that every network reads back only its own value.
func TestConcurrentNetworkTables(t *testing.T) {
	const rounds, n = 5, 8
	for round := 0; round < rounds; round++ {
		db := newTestTxDB(t)
		tbls := make([]StoreTable, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				tbl, err := db.NetworkTxDB(uint32(i)).Table("meta")
				if err != nil {
					t.Errorf("open %d: %v", i, err)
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
			if err := tbl.Set([]byte("k"), []byte(fmt.Sprint(i)), WithReplace()); err != nil {
				t.Fatalf("set %d: %v", i, err)
			}
		}
		for i, tbl := range tbls {
			v, err := tbl.Get([]byte("k"))
			if err != nil || string(v) != fmt.Sprint(i) {
				t.Fatalf("round %d: network %d reads %q, err %v", round, i, v, err)
			}
		}
	}
}

// nonceIndex is a unique per-network index keyed on a nonce that every test
// transaction shares, as an EVM wallet's account-nonce index is.
func nonceIndex(*WalletTransaction) ([]byte, error) { return []byte{0, 0, 0, 7}, nil }

// TestConcurrentNetworkUniqueIndexes registers a unique nonce index for several
// EVM-like networks at once, then stores one transaction per network at the
// same nonce. Each network's index covers only its own rows, so nothing may be
// replaced: an index sharing storage with another network's would see that
// network's row as a conflict and delete it.
func TestConcurrentNetworkUniqueIndexes(t *testing.T) {
	const rounds = 20
	nets := []uint32{60, 137, 966, 8453, 56}
	for round := 0; round < rounds; round++ {
		db := newTestTxDB(t)
		idxs := make([]TxIndex, len(nets))
		var wg sync.WaitGroup
		for i, n := range nets {
			wg.Add(1)
			go func(i int, n uint32) {
				defer wg.Done()
				ndb := db.NetworkTxDB(n)
				idx, err := ndb.AddUniqueTxIndex("nonce", nonceIndex)
				if err != nil {
					t.Errorf("AddUniqueTxIndex %d: %v", n, err)
					return
				}
				if _, err := ndb.AddTxIndex("bridge", func(wt *WalletTransaction) ([]byte, error) { return []byte(wt.ID), nil }); err != nil {
					t.Errorf("AddTxIndex %d: %v", n, err)
					return
				}
				idxs[i] = idx
			}(i, n)
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		for i, n := range nets {
			if err := db.NetworkTxDB(n).StoreTx(tx(n, fmt.Sprintf("0x%064x", i+1), 0, 0)); err != nil {
				t.Fatalf("round %d: store on network %d: %v", round, n, err)
			}
		}
		for i, n := range nets {
			id := fmt.Sprintf("0x%064x", i+1)
			got, err := db.NetworkTxDB(n).GetTx(id)
			if err != nil || got == nil {
				t.Fatalf("round %d: network %d transaction deleted (err %v)", round, n, err)
			}
			var visited []string
			if err := idxs[i].Iterate(nil, func(wt *WalletTransaction) error {
				visited = append(visited, wt.ID)
				return nil
			}); err != nil {
				t.Fatalf("round %d: iterate network %d: %v", round, n, err)
			}
			if !eq(visited, []string{id}) {
				t.Fatalf("round %d: network %d index visits %v, want [%s]", round, n, visited, id)
			}
		}
	}
}

// TestReconnectDuringStoreTxs registers a network's index again, as a wallet
// reconnecting does, while that network stores transactions in batches, other
// networks register their own indexes, and history reads that filter by type
// (through CrossIndex) run. The index was registered before any store, so
// every transaction must have exactly one entry in it.
func TestReconnectDuringStoreTxs(t *testing.T) {
	db := newTestTxDB(t)
	ndb := db.NetworkTxDB(netB)
	byID := func(wt *WalletTransaction) ([]byte, error) { return []byte(wt.ID), nil }
	idx, err := ndb.AddTxIndex("byID", byID)
	if err != nil {
		t.Fatalf("AddTxIndex: %v", err)
	}

	const batches, perBatch = 20, 10
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(4)
	go func() { // the network's wallet storing history
		defer wg.Done()
		defer close(done)
		for b := 0; b < batches; b++ {
			wts := make([]*WalletTransaction, perBatch)
			for i := range wts {
				n := b*perBatch + i
				wts[i] = tx(netB, fmt.Sprintf("tx%03d", n), uint64(n+1), uint64(1000+n))
			}
			if err := ndb.StoreTxs(wts); err != nil {
				t.Errorf("StoreTxs: %v", err)
				return
			}
		}
	}()
	go func() { // the same wallet reconnecting
		defer wg.Done()
		for i := 0; i < 50; i++ {
			if _, err := ndb.AddTxIndex("byID", byID); err != nil {
				t.Errorf("AddTxIndex again: %v", err)
				return
			}
		}
	}()
	go func() { // other networks connecting
		defer wg.Done()
		for n := uint32(1000); n < 1020; n++ {
			if _, err := db.NetworkTxDB(n).AddUniqueTxIndex("nonce", nonceIndex); err != nil {
				t.Errorf("AddUniqueTxIndex %d: %v", n, err)
				return
			}
		}
	}()
	go func() { // history reads filtering by type
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, err := ndb.GetTxs(&TxHistoryRequest{N: 50, IgnoreTypes: []TransactionType{Receive}}); err != nil {
				t.Errorf("GetTxs: %v", err)
				return
			}
		}
	}()
	wg.Wait()
	if t.Failed() {
		return
	}

	counts := make(map[string]int)
	if err := idx.Iterate(nil, func(wt *WalletTransaction) error {
		counts[wt.ID]++
		return nil
	}); err != nil {
		t.Fatalf("Iterate: %v", err)
	}
	if len(counts) != batches*perBatch {
		t.Fatalf("index holds %d transactions, want %d", len(counts), batches*perBatch)
	}
	for id, n := range counts {
		if n != 1 {
			t.Fatalf("transaction %s has %d entries, want 1", id, n)
		}
	}
	resp, err := ndb.GetTxs(&TxHistoryRequest{IgnoreTypes: []TransactionType{Receive}})
	if err != nil {
		t.Fatalf("GetTxs: %v", err)
	}
	if len(resp.Txs) != batches*perBatch {
		t.Fatalf("history holds %d transactions, want %d", len(resp.Txs), batches*perBatch)
	}
}
