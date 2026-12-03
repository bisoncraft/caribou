// Copyright 2026 The Caribou Developers.
// Use of this source code is governed by an ISC license that can be found in
// the LICENSE file.

package masternode

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/bisoncraft/caribou/wallet/utxowallet/electrum"
)

// trackedEnv is an environment whose wallet owns the key of registration A and
// has tracked it.
func trackedEnv(t *testing.T) (*env, *Manager) {
	t.Helper()
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA, 2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), 0); err != nil {
		t.Fatal(err)
	}
	return e, m
}

// A registration the wallet has the transaction of is proven once it is mined,
// without the history of the shared collateral script being read.
func TestTrackRegistration(t *testing.T) {
	e, m := trackedEnv(t)
	if m.StakedAmount() != 0 {
		t.Fatal("staked before the registration is proven")
	}
	if got := e.snapshot().Tracked; len(got) != 1 || got[e.a.ProTxHash] == nil {
		t.Fatalf("tracked %v", got)
	}
	// Tracking a registration of the wallet's moves the owner counter past
	// its key, as saving one does.
	if got := e.snapshot().NextOwner; got != 2 {
		t.Fatalf("next owner %d", got)
	}

	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != e.a.Shares[0].Amount {
		t.Fatalf("staked %d", m.StakedAmount())
	}
	snap := e.snapshot()
	reg := snap.Registrations[e.a.ProTxHash]
	if reg.Height != heightA || reg.Block != e.chain.headers[heightA].BlockHash() || len(snap.Tracked) != 0 {
		t.Fatalf("%+v tracked %d", reg, len(snap.Tracked))
	}
	if e.chain.histCalls != 0 {
		t.Fatalf("the shared script's history was read %d times", e.chain.histCalls)
	}

	// Everything survives a restart.
	if e.manager().StakedAmount() != e.a.Shares[0].Amount {
		t.Fatal("not kept")
	}
}

// A registration that is not the wallet's is not kept, so what is tracked
// stays the wallet's own.
func TestTrackRefusesOthers(t *testing.T) {
	e := newEnv(t)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), 0); !errors.Is(err, ErrNotOurs) {
		t.Fatalf("%v", err)
	}
	for name, raw := range map[string][]byte{
		"garbage":      {1, 2, 3},
		"another type": rawTx(t, specialTx(t, "coinbase")),
	} {
		if err := m.Track(raw, 0); err == nil {
			t.Errorf("%s: tracked", name)
		}
	}
	if snap := e.snapshot(); len(snap.Tracked) != 0 || snap.NextOwner != 0 {
		t.Fatalf("%+v", snap)
	}
}

// A transaction that is not mined yet, or whose block the chain does not hold
// yet, stays tracked, and is proven once it is.
func TestTrackWaitsForTheBlock(t *testing.T) {
	e, m := trackedEnv(t)
	id := e.a.ProTxHash.String()
	block := e.chain.blocks[id]

	delete(e.chain.blocks, id)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != 0 || len(e.snapshot().Tracked) != 1 {
		t.Fatal("an unmined registration was taken")
	}

	// The server names a block the chain has no header for.
	e.chain.blocks[id] = chainhash.Hash{9}.String()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != 0 || len(e.snapshot().Tracked) != 1 {
		t.Fatal("took a registration in a block the chain does not hold")
	}

	e.chain.blocks[id] = block
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != e.a.Shares[0].Amount || len(e.snapshot().Tracked) != 0 {
		t.Fatal("not proven once mined")
	}
}

// The height Track is given saves asking the server which block, and a wrong
// one only costs the request.
func TestTrackHeightHint(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() == 0 || e.chain.verboseCalls != 0 {
		t.Fatalf("staked %d, %d verbose calls", m.StakedAmount(), e.chain.verboseCalls)
	}

	e2 := newEnv(t)
	e2.own(map[uint32][20]byte{1: e2.idA}, 0)
	m2 := e2.manager()
	if err := m2.Track(rawTx(t, e2.txA), heightB); err != nil { // not the block
		t.Fatal(err)
	}
	if err := m2.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m2.StakedAmount() == 0 || e2.chain.verboseCalls != 1 {
		t.Fatalf("a wrong hint: staked %d, %d verbose calls", m2.StakedAmount(), e2.chain.verboseCalls)
	}
}

// A server that has no verbose transaction leaves a registration tracked, and
// the error says so; the height from the wallet proves it without the server.
func TestTrackWithoutVerboseTransactions(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.verboseErr = errors.New("verbose not supported")
	if err := m.Refresh(t.Context()); err == nil || m.StakedAmount() != 0 || len(e.snapshot().Tracked) != 1 {
		t.Fatalf("%v, staked %d", err, m.StakedAmount())
	}
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil || m.StakedAmount() == 0 {
		t.Fatalf("%v, staked %d", err, m.StakedAmount())
	}
}

// The server only says where to look: a block it names that does not hold the
// transaction proves nothing.
func TestTrackRefusesAWrongBlock(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.blocks[e.a.ProTxHash.String()] = e.chain.headers[heightD].BlockHash().String()
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("proved a registration by another block")
	}
	if m.StakedAmount() != 0 || len(e.snapshot().Registrations) != 0 || len(e.snapshot().Tracked) != 1 {
		t.Fatal("kept what was not proven")
	}
}

func TestTrackTxID(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	m := e.manager()
	if err := m.TrackTxID(t.Context(), e.a.ProTxHash); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil || m.StakedAmount() == 0 {
		t.Fatalf("%v, staked %d", err, m.StakedAmount())
	}

	// The bytes must be the transaction with that id, and a server that has
	// none cannot make the wallet track one.
	e2 := newEnv(t)
	e2.own(map[uint32][20]byte{1: e2.idA, 2: e2.idB}, 0) // B's bytes would be taken
	m2 := e2.manager()
	e2.chain.raws[e2.a.ProTxHash.String()] = e2.rawHex(e2.txB)
	if err := m2.TrackTxID(t.Context(), e2.a.ProTxHash); err == nil {
		t.Fatal("tracked the server's other transaction")
	}
	if err := m2.TrackTxID(t.Context(), chainhash.Hash{5}); err == nil {
		t.Fatal("tracked a transaction the server does not have")
	}
	if len(e2.snapshot().Tracked) != 0 {
		t.Fatal("tracked something refused")
	}
}

func TestUntrack(t *testing.T) {
	e, m := trackedEnv(t)
	if err := m.Untrack(e.a.ProTxHash); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != 0 || len(e.snapshot().Tracked) != 0 {
		t.Fatal("untracked, but proven")
	}
}

// A tracked transaction that is stored is dropped from tracking, so tracking
// again what is known does not wait for ever.
func TestTrackOfAKnownTransactionIsUntracked(t *testing.T) {
	e, m := trackedEnv(t)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Track(rawTx(t, e.txA), 0); err != nil {
		t.Fatal(err)
	}
	if len(e.snapshot().Tracked) != 1 {
		t.Fatal("not tracked")
	}
	proofs := e.chain.merkleCalls[e.a.ProTxHash.String()]
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(e.snapshot().Tracked) != 0 || m.StakedAmount() != e.a.Shares[0].Amount {
		t.Fatalf("tracked %d, staked %d", len(e.snapshot().Tracked), m.StakedAmount())
	}
	if got := e.chain.merkleCalls[e.a.ProTxHash.String()]; got != proofs {
		t.Fatalf("a registration that is proven was proven again")
	}

	// The same goes for a dissolution that was found in a refund history.
	e2 := newEnv(t)
	e2.own(map[uint32][20]byte{2: e2.idB}, 0)
	m2 := e2.manager()
	if err := m2.Track(rawTx(t, e2.txB), 0); err != nil {
		t.Fatal(err)
	}
	e2.refundHistory(e2.b, 0, entry(heightD, e2.hashD))
	if err := m2.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m2.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m2.Track(rawTx(t, e2.txD), 0); err != nil {
		t.Fatal(err)
	}
	if err := m2.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(e2.snapshot().Tracked) != 0 {
		t.Fatal("a dissolution that is stored is still tracked")
	}
}

// A block below the headers the chain holds cannot be proven, which a height
// the wallet gave says: it is reported once, with whatever else went wrong, and
// not waited for.
func TestTrackBelowTheHeadersIsReported(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.start = heightA + 1
	delete(e.chain.headers, heightA)
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}

	// Another transaction fails for its own reason in the same Refresh.
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	e.chain.blocks[e.b.ProTxHash.String()] = e.chain.headers[heightD].BlockHash().String()

	err := m.Refresh(t.Context())
	if !errors.Is(err, ErrUnprovable) {
		t.Fatalf("the unprovable one is not reported: %v", err)
	}
	if err == nil || len(err.Error()) == len(ErrUnprovable.Error()) {
		t.Fatalf("the other error is hidden: %v", err)
	}
	snap := e.snapshot()
	if snap.Tracked[e.a.ProTxHash] != nil || snap.Tracked[e.b.ProTxHash] == nil {
		t.Fatalf("tracked %d", len(snap.Tracked))
	}

	delete(e.chain.blocks, e.b.ProTxHash.String())
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("reported again: %v", err)
	}
}

// A server's word that a block is deep does not give a registration up: a
// wallet whose headers are behind the server's has no header for it yet, and
// proves it when they catch up.
func TestTrackIsNotGivenUpOnTheServersWord(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	e.chain.start = heightA - 50
	hdr := e.chain.headers[heightA]
	delete(e.chain.headers, heightA)
	e.chain.tip = heightA - 5
	delete(e.chain.headers, tipHeight)
	e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{1}, e.chain.tip)
	e.chain.confs[e.a.ProTxHash.String()] = 500 // by the server's tip, not the wallet's
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if len(e.snapshot().Tracked) != 1 {
		t.Fatal("the registration was given up on the server's word")
	}

	// The headers catch up.
	e.chain.headers[heightA] = hdr
	e.chain.tip = tipHeight
	e.chain.headers[tipHeight] = synthHeader(chainhash.Hash{2}, tipHeight)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if m.StakedAmount() != e.a.Shares[0].Amount {
		t.Fatalf("not proven once the headers caught up: staked %d", m.StakedAmount())
	}
}

// A transaction the server does not know, one that was dropped or double
// spent, is not an error on every block, and is asked for only now and then.
func TestTrackOfAnUnknownTransactionIsQuiet(t *testing.T) {
	e, m := trackedEnv(t)
	// As ElectrumX passes the daemon's error on, and as the client returns it.
	e.chain.verboseErr = &electrum.RPCError{Code: 2, Message: "daemon error: DaemonError({'code': -5, 'message': 'No such mempool or blockchain transaction. Use gettransaction for wallet transactions.'})"}
	for range 3 {
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatalf("%v", err)
		}
	}
	if e.chain.verboseCalls != 1 {
		t.Fatalf("asked %d times", e.chain.verboseCalls)
	}
	// A failure that is not that is still an error.
	e.chain.verboseErr = errors.New("connection reset")
	e.chain.tip += askAgain
	e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{3}, e.chain.tip)
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("a connection failure was taken for an unknown transaction")
	}
}

// A hint is dropped once it has been used.
func TestTrackHintIsForgottenOnceProven(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(m.hints) != 0 {
		t.Fatalf("%d hints are kept", len(m.hints))
	}
}

// A block above the tip the chain has is not taken: it is read once the chain
// has caught up.
func TestTrackWaitsForAnAdvancedServer(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.tip = heightA - 1
	e.chain.headers[heightA-1] = synthHeader(chainhash.Hash{}, heightA-1)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != 0 || len(e.snapshot().Tracked) != 1 {
		t.Fatal("proved a block above the tip")
	}
}

// What Refresh needs to find a dissolution is the history of the refund
// scripts of the wallet's shares, which Dash Core makes every dissolution but
// the actor's own pay.
func TestRefreshFindsADissolutionInTheRefundHistory(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.StakedAmount(); got != e.b.Shares[0].Amount {
		t.Fatalf("staked %d", got)
	}

	// Its history holds entries that are not the dissolution, and they are
	// read once; the mempool, the headers' future and the time before the
	// registration are not read.
	e.refundHistory(e.b, 0,
		entry(heightB-1, e.hashD),     // before the registration
		entry(heightA, e.a.ProTxHash), // a transaction that spends nothing of B's
		electrum.HistoryEntry{Height: 0, TxHash: e.hashD.String()},
		electrum.HistoryEntry{Height: tipHeight + 100, TxHash: e.hashD.String()},
	)
	for range 3 {
		e.later()
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if m.StakedAmount() != e.b.Shares[0].Amount {
		t.Fatal("dissolved by what is not a dissolution")
	}
	if got := e.chain.rawCalls[e.a.ProTxHash.String()]; got != 1 {
		t.Fatalf("an irrelevant transaction was read %d times", got)
	}
	if got := e.chain.rawCalls[e.hashD.String()]; got != 0 {
		t.Fatalf("an entry that is not mined, or not yet, or earlier, was read %d times", got)
	}

	e.refundHistory(e.b, 0, entry(heightA, e.a.ProTxHash), entry(heightD, e.hashD))
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != 0 {
		t.Fatal("not dissolved")
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("%v", err)
	}
	sp := e.snapshot().Dissolutions[e.b.ProTxHash]
	if sp.Height != heightD || sp.TxID != e.hashD || sp.Block != e.chain.headers[heightD].BlockHash() {
		t.Fatalf("%+v", sp)
	}
	if e.chain.histCalls != 0 {
		t.Fatalf("the shared script's history was read %d times", e.chain.histCalls)
	}

	// A masternode that is dissolved is not watched any more.
	e.chain.histTotal = 0
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.chain.histTotal != 0 {
		t.Fatalf("read %d histories of a dissolved masternode", e.chain.histTotal)
	}
}

// The refund scripts of every share are read every refundEvery blocks, not on
// every block.
func TestRefreshReadsTheRefundScriptsNowAndThen(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.chain.histTotal = 0
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.chain.histTotal != 0 {
		t.Fatalf("read %d histories again at once", e.chain.histTotal)
	}
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.chain.histTotal != len(e.b.Shares) {
		t.Fatalf("read %d histories for %d shares", e.chain.histTotal, len(e.b.Shares))
	}
}

// A dissolution the wallet made as the actor can leave out its own output, so
// the refund history does not show it, and Track adds it.
func TestTrackADissolution(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Track(rawTx(t, e.txD), heightD); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("%v", err)
	}
	if snap := e.snapshot(); len(snap.Tracked) != 0 || snap.Dissolutions[e.b.ProTxHash].TxID != e.hashD {
		t.Fatalf("%+v", snap)
	}
}

// A block that was undone takes what it proved with it, and the transaction is
// proven again by the block it is in now, found by the server or the wallet.
func TestRefreshReorg(t *testing.T) {
	setup := func(t *testing.T) (*env, *Manager) {
		e := newEnv(t)
		e.own(map[uint32][20]byte{1: e.idA, 2: e.idB}, 0)
		m := e.manager()
		for _, tx := range [][]byte{rawTx(t, e.txA), rawTx(t, e.txB)} {
			if err := m.Track(tx, 0); err != nil {
				t.Fatal(err)
			}
		}
		e.refundHistory(e.b, 0, entry(heightD, e.hashD))
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) || m.StakedAmount() != e.a.Shares[0].Amount {
			t.Fatal("setup")
		}
		return e, m
	}

	// A reorg that does not reach a block leaves what it proved, whatever the
	// server says now: it cannot make the wallet forget a masternode or
	// un-dissolve one.
	t.Run("the server forgets", func(t *testing.T) {
		e, m := setup(t)
		e.chain.blocks = map[string]string{}
		e.refundHistory(e.b, 0)
		e.chain.headers[tipHeight] = synthHeader(chainhash.Hash{7}, tipHeight)
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, mm := range []*Manager{m, e.manager()} {
			if mm.StakedAmount() != e.a.Shares[0].Amount {
				t.Fatalf("staked %d", mm.StakedAmount())
			}
			if _, err := mm.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
				t.Fatalf("B: %v", err)
			}
		}
	})
	t.Run("registration moved", func(t *testing.T) {
		e, m := setup(t)
		id := e.a.ProTxHash.String()
		e.chain.headers[heightA] = synthHeader(chainhash.Hash{8}, heightA)
		e.chain.headers[800] = synthHeader(e.a.ProTxHash, 800)
		e.chain.proofs[id] = &electrum.MerkleProof{BlockHeight: 800}
		e.chain.blocks[id] = e.chain.headers[800].BlockHash().String()
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, mm := range []*Manager{m, e.manager()} {
			c, err := mm.SharedMN(t.Context(), e.a.ProTxHash, false)
			if err != nil {
				t.Fatal(err)
			}
			if c.RegisteredHeight != 800 {
				t.Fatalf("height %d", c.RegisteredHeight)
			}
		}
	})
	t.Run("registration's block gone", func(t *testing.T) {
		e, m := setup(t)
		id := e.a.ProTxHash.String()
		e.chain.headers[heightA] = synthHeader(chainhash.Hash{8}, heightA)
		delete(e.chain.blocks, id)
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if m.StakedAmount() != 0 {
			t.Fatal("kept a registration whose block is gone")
		}
		// It is tracked again, and the counter does not go back.
		if got := e.snapshot(); got.Tracked[e.a.ProTxHash] == nil || got.NextOwner != 3 {
			t.Fatalf("tracked %d, next owner %d", len(got.Tracked), got.NextOwner)
		}
		// A new chain has it in another block, which proves it.
		e.chain.headers[heightA] = synthHeader(e.a.ProTxHash, heightA)
		e.chain.proofs[id] = &electrum.MerkleProof{BlockHeight: heightA}
		e.chain.blocks[id] = e.chain.headers[heightA].BlockHash().String()
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if m.StakedAmount() != e.a.Shares[0].Amount {
			t.Fatal("not proven by the new block")
		}
	})
	t.Run("dissolution's block gone", func(t *testing.T) {
		e, m := setup(t)
		e.chain.headers[heightD] = synthHeader(chainhash.Hash{8}, heightD)
		e.refundHistory(e.b, 0)
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(e.snapshot().Dissolutions) != 0 {
			t.Fatal("dissolution kept")
		}
		want := e.a.Shares[0].Amount + e.b.Shares[0].Amount
		if got := m.StakedAmount(); got != want {
			t.Fatalf("staked %d, want %d", got, want)
		}

		// The transaction is mined again, in another block.
		e.chain.headers[heightD] = synthHeader(e.hashD, heightD)
		e.chain.blocks[e.hashD.String()] = e.chain.headers[heightD].BlockHash().String()
		e.refundHistory(e.b, 0, entry(heightD, e.hashD))
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if sp := e.snapshot().Dissolutions[e.b.ProTxHash]; sp.Block != e.chain.headers[heightD].BlockHash() {
			t.Fatalf("%+v", sp)
		}
	})
	t.Run("registration's block gone takes its dissolution", func(t *testing.T) {
		e, m := setup(t)
		e.chain.headers[heightB] = synthHeader(chainhash.Hash{8}, heightB)
		e.chain.blocks = map[string]string{}
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		snap := e.snapshot()
		if len(snap.Registrations) != 1 || len(snap.Dissolutions) != 0 {
			t.Fatalf("%d registrations, %d dissolutions", len(snap.Registrations), len(snap.Dissolutions))
		}
		if snap.Tracked[e.b.ProTxHash] == nil {
			t.Fatal("not tracked again")
		}
	})
}

// A spend below the headers that were proven stays proven: no reorg reaches it.
func TestRefreshKeepsProofBelowStart(t *testing.T) {
	e, m := trackedEnv(t)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.chain.start = heightA + 1
	delete(e.chain.headers, heightA)
	e.chain.headers[tipHeight] = synthHeader(chainhash.Hash{7}, tipHeight)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != e.a.Shares[0].Amount {
		t.Fatal("dropped a registration below the start")
	}
}

// Without the shared script's history, Discover reports why, and Refresh is not
// affected: it never reads it.
func TestDiscoverReportsAServerThatRefuses(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.sharedErr = errors.New("history too large")
	if err := m.Discover(t.Context()); !errors.Is(err, ErrSharedHistory) {
		t.Fatalf("%v", err)
	}
	if e.snapshot().Cursor.Height != 0 {
		t.Fatal("a failed discovery saved its cursor")
	}
	if err := m.Refresh(t.Context()); err != nil || m.StakedAmount() == 0 {
		t.Fatalf("%v, staked %d", err, m.StakedAmount())
	}
}

// A server whose history is ahead of the chain's headers has transactions that
// cannot be proven yet. That Discover must not be taken for one that read them:
// a later one, once the headers have caught up, finds the masternode.
func TestDiscoverWaitsForTheHeaders(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	m := e.manager()
	e.chain.mu.Lock()
	e.chain.history[0].Height = tipHeight + 1
	e.chain.mu.Unlock()
	if err := m.Discover(t.Context()); !errors.Is(err, ErrHeadersBehind) {
		t.Fatalf("%v", err)
	}
	if done, err := m.Discovered(); err != nil || done {
		t.Fatalf("a Discover that skipped history is done: %v %v", done, err)
	}
	if m.StakedAmount() != 0 {
		t.Fatal("staked from a registration above the headers")
	}

	e.chain.mu.Lock()
	e.chain.history[0].Height = heightA
	e.chain.mu.Unlock()
	if err := m.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if done, err := m.Discovered(); err != nil || !done {
		t.Fatalf("%v %v", done, err)
	}
	if m.StakedAmount() == 0 {
		t.Fatal("the masternode was not found once the headers caught up")
	}
}

// A dissolution the wallet tracked, which its refund scripts do not show, is
// proven again by the block it is in after a reorg.
func TestTrackedDissolutionSurvivesAReorg(t *testing.T) {
	setup := func(t *testing.T) (*env, *Manager) {
		e := newEnv(t)
		e.own(map[uint32][20]byte{2: e.idB}, 0)
		m := e.manager()
		for _, tx := range [][]byte{rawTx(t, e.txB), rawTx(t, e.txD)} {
			if err := m.Track(tx, 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
			t.Fatalf("setup: %v", err)
		}
		return e, m
	}
	movedD := func(e *env) {
		e.chain.headers[heightD] = synthHeader(e.hashD, heightD)
		e.chain.headers[heightD].Nonce++
		e.chain.blocks[e.hashD.String()] = e.chain.headers[heightD].BlockHash().String()
	}

	t.Run("its block is replaced", func(t *testing.T) {
		e, m := setup(t)
		movedD(e)
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) || m.StakedAmount() != 0 {
			t.Fatalf("the masternode is live again: %v", err)
		}
		sp := e.snapshot().Dissolutions[e.b.ProTxHash]
		if sp.Block != e.chain.headers[heightD].BlockHash() {
			t.Fatalf("%+v", sp)
		}
	})
	t.Run("its registration's block is replaced", func(t *testing.T) {
		e, m := setup(t)
		e.chain.headers[heightB] = synthHeader(e.b.ProTxHash, heightB)
		e.chain.headers[heightB].Nonce++
		e.chain.blocks[e.b.ProTxHash.String()] = e.chain.headers[heightB].BlockHash().String()
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
			t.Fatalf("the masternode is live again: %v", err)
		}
	})
	t.Run("not mined for now", func(t *testing.T) {
		e, m := setup(t)
		e.chain.headers[heightD] = synthHeader(chainhash.Hash{8}, heightD)
		delete(e.chain.blocks, e.hashD.String())
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if m.StakedAmount() == 0 {
			t.Fatal("dissolved by a spend that is not mined")
		}
		if e.snapshot().Tracked[e.hashD] == nil {
			t.Fatal("the dissolution is not tracked again")
		}
		movedD(e)
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
			t.Fatalf("%v", err)
		}
	})
}

// A transaction in a refund history that dissolves a masternode that is not
// proven yet is not forgotten, so the masternode is dissolved once it is.
func TestRefreshDoesNotForgetADissolutionOfALaterMasternode(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA, 2: e.idB}, 0)
	m := e.manager()
	for _, tx := range [][]byte{rawTx(t, e.txA), rawTx(t, e.txB)} {
		if err := m.Track(tx, 0); err != nil {
			t.Fatal(err)
		}
	}
	// B is not mined yet. D dissolves B and is in A's refund history, listed
	// after A's registration as a dissolution of A's would be.
	delete(e.chain.blocks, e.b.ProTxHash.String())
	e.refundHistory(e.a, 0, entry(heightA+1, e.hashD))
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m.StakedAmount() != e.a.Shares[0].Amount {
		t.Fatalf("staked %d", m.StakedAmount())
	}

	e.chain.blocks[e.b.ProTxHash.String()] = e.chain.headers[heightB].BlockHash().String()
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("B is live: %v", err)
	}
}

// What a server serves for an entry of a history is checked to be that
// transaction: bytes that spend a collateral, paired with the id of a mined
// transaction, would otherwise dissolve a masternode that nothing dissolved.
func TestRefreshRefusesBytesThatAreNotTheTransaction(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Another transaction that spends B's collateral, served for D's id.
	forged := *e.txD
	forged.LockTime++
	if forged.TxHash() == e.hashD || !e.b.SpendsCollateral(&forged) {
		t.Fatal("not a forgery")
	}
	e.chain.raws[e.hashD.String()] = e.rawHex(&forged)
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	e.later()
	if err := m.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "is served as") {
		t.Fatalf("served bytes that are not the transaction: %v", err)
	}
	if m.StakedAmount() == 0 {
		t.Fatal("dissolved by a forgery")
	}
}

// A dissolution found in a refund script's history is proven by the height the
// history gave, so a server that has no verbose transactions still gets it.
func TestRefundHistoryHeightProvesWithoutVerbose(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.chain.verboseErr = errors.New("the server has no verbose transactions")
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("%v", err)
	}
}

// A dissolution that pays nothing to the wallet's share, whose actor it is, is
// in the history of the other shares' refund scripts, which are read now and
// then.
func TestDissolutionIsFoundInTheOtherSharesHistory(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	if len(e.b.Shares) < 2 {
		t.Skip("the masternode has one share")
	}
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	// Not in the history of the wallet's share, only of another's.
	e.refundHistory(e.b, len(e.b.Shares)-1, entry(heightD, e.hashD))
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("%v", err)
	}
}

// One refund script that the server will not give does not hide the others'.
func TestOneRefundHistoryFailureDoesNotHideTheRest(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	if len(e.b.Shares) < 2 {
		t.Skip("the masternode has one share")
	}
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	e.chain.refundErr = map[string]error{scriptHash(e.b.Shares[0].RefundScript): errors.New("history too large")}
	e.refundHistory(e.b, len(e.b.Shares)-1, entry(heightD, e.hashD))
	err := m.Refresh(t.Context())
	if err == nil || !strings.Contains(err.Error(), "history too large") {
		t.Fatalf("the failure is hidden: %v", err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("a failed script hid the others: %v", err)
	}
}

// A tracked dissolution that spends nothing the wallet holds is not waited for
// forever.
func TestIdleTrackedDissolutionIsUntracked(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	m := e.manager()
	// D dissolves B, which the wallet does not hold.
	if err := m.Track(rawTx(t, e.txD), 0); err != nil {
		t.Fatal(err)
	}
	for range idleLimit {
		_ = m.Refresh(t.Context())
	}
	if len(e.snapshot().Tracked) != 1 {
		t.Fatal("untracked early")
	}
	_ = m.Refresh(t.Context())
	if len(e.snapshot().Tracked) != 0 {
		t.Fatal("an idle dissolution is still tracked")
	}
}

// A refund script the server will not give is not asked for on every block, and
// does not make every Refresh read the rest again.
func TestRefundScriptThatFailsIsBackedOff(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	if len(e.b.Shares) < 2 {
		t.Skip("the masternode has one share")
	}
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	bad := scriptHash(e.b.Shares[0].RefundScript)
	e.chain.refundErr = map[string]error{bad: errors.New("history too large")}
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failure is hidden")
	}
	e.chain.histTotal = 0
	for range 5 {
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatalf("%v", err)
		}
	}
	if e.chain.histTotal != 0 {
		t.Fatalf("read %d histories again at the same height", e.chain.histTotal)
	}
	// Only the script that failed waits: the rest are read on the next read.
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if e.chain.histTotal != len(e.b.Shares)-1 {
		t.Fatalf("read %d histories, want %d", e.chain.histTotal, len(e.b.Shares)-1)
	}
}

// A masternode proven after the last read is read at once, not when the next is
// due, so a dissolution that is already mined is not missed for ten blocks.
func TestRefundIsReadAtOnceForANewMasternode(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA, 2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("a dissolution of a masternode proven just now waits: %v", err)
	}
}

// A registration whose block was reorged out and that is never mined again is
// tried at its old height once, not on every block.
func TestReorgedHintIsTriedOnce(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{1: e.idA}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txA), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := e.a.ProTxHash.String()
	// The block is replaced, and the server no longer knows the transaction.
	e.chain.headers[heightA] = synthHeader(chainhash.Hash{9}, heightA)
	e.chain.verboseErr = &electrum.RPCError{Code: 2, Message: "No such mempool or blockchain transaction"}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := e.chain.merkleCalls[id]
	for range 5 {
		if err := m.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.chain.merkleCalls[id]; got != before {
		t.Fatalf("%d more merkle requests for a registration that is not mined", got-before)
	}
}

// A merkle request that fails does not take the wallet's own height away: it
// is the only one a registration gets, and a server without verbose
// transactions cannot say where else to look.
func TestFailedMerkleRequestKeepsTheHint(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.verboseErr = errors.New("verbose not supported")
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}
	id := e.a.ProTxHash.String()
	proof := e.chain.proofs[id]
	delete(e.chain.proofs, id)
	if err := m.Refresh(t.Context()); err != nil {
		t.Logf("refresh: %v", err)
	}
	e.chain.proofs[id] = proof
	for range 3 {
		e.later()
		if err := m.Refresh(t.Context()); err != nil {
			t.Logf("refresh: %v", err)
		}
	}
	if m.StakedAmount() == 0 {
		t.Fatal("the registration is not proven by the wallet's height after a failed request")
	}
}

// A hint that does not prove is asked for again only every askAgain blocks, so
// keeping it does not cost a request on every block.
func TestFailedHintIsNotRetriedEveryBlock(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.verboseErr = errors.New("verbose not supported")
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}
	delete(e.chain.proofs, e.a.ProTxHash.String())
	_ = m.Refresh(t.Context())
	calls := e.chain.merkleCalls[e.a.ProTxHash.String()]
	for range 5 {
		_ = m.Refresh(t.Context())
	}
	if got := e.chain.merkleCalls[e.a.ProTxHash.String()]; got != calls {
		t.Fatalf("%d merkle requests at the same height, want %d", got, calls)
	}
}

// Only a server refusing a script for its size backs it off: a timeout is
// asked again at the next read.
func TestTransientRefundFailureIsNotBackedOff(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	if len(e.b.Shares) < 2 {
		t.Skip("the masternode has one share")
	}
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	bad := scriptHash(e.b.Shares[0].RefundScript)
	e.chain.refundErr = map[string]error{bad: errors.New("connection reset")}
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failure is hidden")
	}
	e.chain.refundErr = nil
	e.chain.histTotal = 0
	e.later()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if e.chain.histTotal != len(e.b.Shares) {
		t.Fatalf("read %d histories, want all %d", e.chain.histTotal, len(e.b.Shares))
	}
}

// What is refused says which masternode it leaves unwatched.
func TestRefusedRefundScriptNamesTheMasternode(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	e.chain.refundErr = map[string]error{scriptHash(e.b.Shares[0].RefundScript): errors.New("history too large")}
	err := m.Refresh(t.Context())
	if err == nil || !strings.Contains(err.Error(), e.b.ProTxHash.String()) {
		t.Fatalf("the masternode is not named: %v", err)
	}
}

// A dissolution found in a history whose transaction could not be fetched is
// looked for again in a few blocks, not when the scripts are next read.
func TestRefundFetchFailureIsReadAgainSoon(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	id := e.hashD.String()
	raw := e.chain.raws[id]
	delete(e.chain.raws, id)
	e.later()
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failed fetch is hidden")
	}
	e.chain.raws[id] = raw
	e.chain.mu.Lock()
	e.chain.tip += refundRetry
	e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{byte(e.chain.tip)}, e.chain.tip)
	e.chain.mu.Unlock()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatalf("%v", err)
	}
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("the dissolution waited for the next read: %v", err)
	}
}

// A dissolution whose proof failed is looked for again in a few blocks too: the
// height a history gave is tried at every read, not on the hint's cadence.
func TestRefundProofFailureIsReadAgainSoon(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.chain.verboseErr = errors.New("verbose not supported")
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	id := e.hashD.String()
	proof := e.chain.proofs[id]
	delete(e.chain.proofs, id)
	e.later()
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failed proof is hidden")
	}
	e.chain.proofs[id] = proof
	e.chain.mu.Lock()
	e.chain.tip += refundRetry
	e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{byte(e.chain.tip)}, e.chain.tip)
	e.chain.mu.Unlock()
	_ = m.Refresh(t.Context())
	if _, err := m.SharedMN(t.Context(), e.b.ProTxHash, false); !errors.Is(err, ErrDissolved) {
		t.Fatalf("the dissolution waited for the next read: %v", err)
	}
}

// An entry that never fetches brings the next read forward once, then the reads
// are refundEvery blocks apart again.
func TestRefundFetchFailureIsBroughtForwardOnce(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	delete(e.chain.raws, e.hashD.String())
	advance := func(n int32) {
		e.chain.mu.Lock()
		e.chain.tip += n
		e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{byte(e.chain.tip)}, e.chain.tip)
		e.chain.mu.Unlock()
	}
	reads := func() int {
		e.chain.histTotal = 0
		_ = m.Refresh(t.Context())
		return e.chain.histTotal
	}
	advance(refundEvery)
	if reads() == 0 {
		t.Fatal("not read at the regular read")
	}
	advance(refundRetry)
	if reads() == 0 {
		t.Fatal("not read again soon")
	}
	advance(refundRetry)
	if reads() != 0 {
		t.Fatal("brought forward a second time")
	}
	advance(refundEvery - refundRetry)
	if reads() == 0 {
		t.Fatal("not read at the regular read after")
	}
}

// A failure that is not a refusal is not said to leave a script unwatched.
func TestTransientRefundFailureIsNotSaidUnwatched(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	e.chain.refundErr = map[string]error{scriptHash(e.b.Shares[0].RefundScript): errors.New("connection reset")}
	err := m.Refresh(t.Context())
	if err == nil || strings.Contains(err.Error(), "not watched") {
		t.Fatalf("%v", err)
	}
}

// A rate limit is not a refusal for size, which would be asked again.
func TestHistoryTooLarge(t *testing.T) {
	for msg, want := range map[string]bool{
		"history too large":                  true,
		"History Too Large":                  true,
		"too many requests":                  false,
		"response too large for the channel": false,
		"connection reset":                   false,
	} {
		if got := historyTooLarge(errors.New(msg)); got != want {
			t.Errorf("%q: %v, want %v", msg, got, want)
		}
	}
}

// A registration the server has not known for a day's blocks was dropped, such
// as by another participant spending their contribution, which the wallet may
// never see. It is not asked for forever.
func TestRegistrationUnknownToTheServerIsUntracked(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.verboseErr = &electrum.RPCError{Code: 2, Message: "daemon error: DaemonError({'code': -5, 'message': 'No such mempool or blockchain transaction. Use gettransaction for wallet transactions.'})"}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	advance := func(n int32) {
		e.chain.tip += n
		e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{3}, e.chain.tip)
	}
	advance(unknownLimit - 1)
	_ = m.Refresh(t.Context())
	if len(e.snapshot().Tracked) != 1 {
		t.Fatal("untracked early")
	}
	advance(1)
	_ = m.Refresh(t.Context())
	if len(e.snapshot().Tracked) != 0 {
		t.Fatal("a registration the server does not know is still tracked")
	}
}

// What a registration that is no longer tracked was asked is forgotten, so the
// maps do not keep an id for the life of the process.
func TestUntrackedRegistrationIsNotRemembered(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.verboseErr = &electrum.RPCError{Code: 2, Message: "daemon error: DaemonError({'code': -5, 'message': 'No such mempool or blockchain transaction. Use gettransaction for wallet transactions.'})"}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.syncMu.Lock()
	n := len(m.asked)
	m.syncMu.Unlock()
	if n != 1 {
		t.Fatalf("setup: %d asked", n)
	}
	for id := range e.snapshot().Tracked {
		if err := m.Untrack(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if len(m.asked) != 0 || len(m.unknownSince) != 0 {
		t.Fatalf("%d asked, %d unknown remembered", len(m.asked), len(m.unknownSince))
	}
}

// The wallet's height is kept with the tracked registration, so a restart does
// not lose the only height a server without verbose transactions can use.
func TestTrackHeightSurvivesARestart(t *testing.T) {
	e, m := trackedEnv(t)
	e.chain.verboseErr = errors.New("verbose not supported")
	if err := m.Track(rawTx(t, e.txA), heightA); err != nil {
		t.Fatal(err)
	}
	id := e.a.ProTxHash.String()
	proof := e.chain.proofs[id]
	delete(e.chain.proofs, id)
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failed proof is hidden")
	}
	e.chain.proofs[id] = proof
	restarted := e.manager()
	if err := restarted.Refresh(t.Context()); err != nil || restarted.StakedAmount() == 0 {
		t.Fatalf("%v, staked %d", err, restarted.StakedAmount())
	}
	if got := e.snapshot().TrackHeights; len(got) != 0 {
		t.Fatalf("the height outlived the tracked entry: %v", got)
	}
}

// A masternode whose every other share's refund script is refused cannot show a
// dissolution by the wallet's own share, so one the server no longer knows is
// said to be maybe dissolved. The server's word never unstakes it.
func TestUnwatchedMasternodeTheServerDoesNotKnow(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	e.chain.refundErr = make(map[string]error)
	for _, sh := range e.b.Shares {
		if sh.KeyIDOwner != e.idB {
			e.chain.refundErr[scriptHash(sh.RefundScript)] = errors.New("history too large")
		}
	}
	e.chain.info = loadInfo(t, "protx_info_shared.json")
	maybe := func() bool {
		t.Helper()
		list := m.List()
		if len(list) != 1 {
			t.Fatalf("%d masternodes", len(list))
		}
		return list[0].MaybeDissolved
	}
	refresh := func(infoErr error) error {
		e.chain.infoErr = infoErr
		e.later()
		return m.Refresh(t.Context())
	}

	_ = refresh(nil)
	if maybe() {
		t.Fatal("a masternode the server knows")
	}
	err := refresh(electrum.ErrProTxNotFound)
	if err == nil || !strings.Contains(err.Error(), "may be dissolved") || !maybe() {
		t.Fatalf("%v, maybe %v", err, maybe())
	}
	if m.StakedAmount() == 0 {
		t.Fatal("unstaked on the server's word")
	}
	// It is said once: the mark carries it from then on.
	if err := refresh(electrum.ErrProTxNotFound); err != nil && strings.Contains(err.Error(), "may be dissolved") || !maybe() {
		t.Fatalf("said again: %v, maybe %v", err, maybe())
	}
	// A server without protx never will answer, so it is not reported.
	if err := refresh(electrum.ErrProTxUnsupported); err != nil && strings.Contains(err.Error(), "protx") || !maybe() {
		t.Fatalf("%v, maybe %v", err, maybe())
	}
	if err := refresh(errors.New("connection reset")); err == nil || !maybe() {
		t.Fatalf("a failed request changed the answer: %v", err)
	}
	_ = refresh(nil)
	if maybe() {
		t.Fatal("not cleared once the server knows it")
	}
}

// Another share's script that can be read would show the dissolution, so the
// server is not asked.
func TestWatchedMasternodeIsNotSaidMaybeDissolved(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	// Only the wallet's own script is refused.
	for _, sh := range e.b.Shares {
		if sh.KeyIDOwner == e.idB {
			e.chain.refundErr = map[string]error{scriptHash(sh.RefundScript): errors.New("history too large")}
		}
	}
	e.chain.infoErr = electrum.ErrProTxNotFound
	_ = m.Refresh(t.Context())
	if len(m.List()) != 1 || e.chain.infoCalls != 0 || m.List()[0].MaybeDissolved {
		t.Fatalf("%d info calls", e.chain.infoCalls)
	}
}

// While reads keep failing they are refundEvery blocks apart: only the first of
// them brings the next one forward.
func TestRefundFailuresDoNotKeepBringingTheReadForward(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.refundHistory(e.b, 0, entry(heightD, e.hashD))
	delete(e.chain.raws, e.hashD.String())
	start := e.chain.tip
	var read []int32
	for n := int32(1); n <= refundEvery*4; n++ {
		e.chain.mu.Lock()
		e.chain.tip = start + n
		e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{byte(n)}, e.chain.tip)
		e.chain.histTotal = 0
		e.chain.mu.Unlock()
		_ = m.Refresh(t.Context())
		if e.chain.histTotal > 0 {
			read = append(read, n)
		}
	}
	first := int32(refundEvery)
	want := []int32{first, first + refundRetry, first + refundRetry + refundEvery, first + refundRetry + 2*refundEvery}
	if !slices.Equal(read, want) {
		t.Fatalf("read at %v, want %v", read, want)
	}
}

// A history that could not be read is read again soon, as a transaction that
// could not be fetched is.
func TestRefundHistoryFailureIsReadAgainSoon(t *testing.T) {
	e := newEnv(t)
	e.own(map[uint32][20]byte{2: e.idB}, 0)
	m := e.manager()
	if err := m.Track(rawTx(t, e.txB), 0); err != nil {
		t.Fatal(err)
	}
	e.chain.refundErr = map[string]error{scriptHash(e.b.Shares[0].RefundScript): errors.New("connection reset")}
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failure is hidden")
	}
	e.chain.refundErr = nil
	e.chain.mu.Lock()
	e.chain.tip += refundRetry
	e.chain.headers[e.chain.tip] = synthHeader(chainhash.Hash{byte(e.chain.tip)}, e.chain.tip)
	e.chain.histTotal = 0
	e.chain.mu.Unlock()
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.chain.histTotal == 0 {
		t.Fatal("waited for the next regular read")
	}
}

// A registration a reorg dropped keeps the height it had across a restart, as
// the block that replaced its own can hold it at the same height.
func TestReorgedHeightSurvivesARestart(t *testing.T) {
	e, m := trackedEnv(t)
	if err := m.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.chain.verboseErr = errors.New("verbose not supported")
	replaced := *e.chain.headers[heightA]
	replaced.Nonce++
	e.chain.headers[heightA] = &replaced
	id := e.a.ProTxHash.String()
	proof := e.chain.proofs[id]
	delete(e.chain.proofs, id)
	if err := m.Refresh(t.Context()); err == nil {
		t.Fatal("the failed proof is hidden")
	}
	e.chain.proofs[id] = proof
	restarted := e.manager()
	if err := restarted.Refresh(t.Context()); err != nil || restarted.StakedAmount() == 0 {
		t.Fatalf("%v, staked %d", err, restarted.StakedAmount())
	}
}
