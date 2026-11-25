// Copyright (c) 2024 The Caribou Developers
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package chain

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/utxowallet/bisonwire"
	"github.com/bisoncraft/caribou/wallet/utxowallet/electrum"
	"github.com/bisoncraft/caribou/wallet/utxowallet/netparams"
	"github.com/bisoncraft/caribou/wallet/utxowallet/waddrmgr"
	"github.com/bisoncraft/caribou/wallet/utxowallet/wtxmgr"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"
)

// stubNetwork is a hand-rolled ElectrumNetwork that the tests can drive
// deterministically. It owns its own header chain and notification channels;
// no actual electrumx server is contacted.
type stubNetwork struct {
	lyingMerkle bool
	// startHeight is the first height the stub serves headers for; lower
	// heights exist in the stub's chain but are unknown to HeaderByHeight,
	// modelling a checkpoint-anchored store.
	startHeight int32
	mu          sync.Mutex
	headers     []*wire.BlockHeader
	hashIdx     map[chainhash.Hash]int32
	synced      bool
	subs        map[string]string // scripthash → status
	history     map[string][]electrum.HistoryEntry
	rawTxs      map[string]string // txid → hex
	bcasted     []string
	bcastErr    error

	// subscribeHook, if non-nil, is invoked at the top of each
	// SubscribeScripthash call (under s.mu). The returned error is
	// returned to the caller. count is the 1-based call index. Tests use
	// this to inject failures and to gate ordering of concurrent
	// subscribers.
	subscribeHook func(count int, sh string) error
	subscribeN    int

	// historyHook, if non-nil, is invoked at the top of each GetHistory
	// call (outside s.mu). Tests use it to land events between the status
	// processor's baseline read and its history fetch. historyN counts
	// GetHistory calls (under s.mu).
	historyHook func(sh string)
	historyN    int

	// rawTxHook, if non-nil, is invoked at the top of each
	// GetRawTransaction call (outside s.mu): a point inside the emission of
	// a history that was not fetched (a parked probe).
	rawTxHook func(txid string)

	tipCh        chan *electrum.TipChange
	scripthashCh chan *electrum.ScripthashStatus
	done         chan struct{}
}

// pushConnected enqueues a TipChange with a single Connected height. Tests
// use this in place of the prior "send an int32 height" form.
func (s *stubNetwork) pushConnected(t *testing.T, h int32) {
	t.Helper()
	s.tipCh <- &electrum.TipChange{Connected: []int32{h}}
}

// pushDisconnected enqueues a TipChange with the given disconnected blocks
// (newest-first), driving the chain client's BlockDisconnected emission path.
func (s *stubNetwork) pushDisconnected(t *testing.T, blocks ...electrum.DisconnectedBlock) {
	t.Helper()
	s.tipCh <- &electrum.TipChange{Disconnected: blocks}
}

func newStubNetwork() *stubNetwork {
	return &stubNetwork{
		hashIdx:      map[chainhash.Hash]int32{},
		subs:         map[string]string{},
		history:      map[string][]electrum.HistoryEntry{},
		rawTxs:       map[string]string{},
		tipCh:        make(chan *electrum.TipChange, 8),
		scripthashCh: make(chan *electrum.ScripthashStatus, 8),
		done:         make(chan struct{}),
	}
}

// addBlock appends a header to the stub chain. The header is synthesized so
// that PrevBlock chains correctly.
func (s *stubNetwork) addBlock(t *testing.T, ts time.Time) *wire.BlockHeader {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var prev chainhash.Hash
	if len(s.headers) > 0 {
		prev = s.headers[len(s.headers)-1].BlockHash()
	}
	hdr := &wire.BlockHeader{
		Version:   1,
		PrevBlock: prev,
		Timestamp: ts,
		Bits:      0x207fffff,
		Nonce:     uint32(len(s.headers)),
	}
	s.hashIdx[hdr.BlockHash()] = int32(len(s.headers))
	s.headers = append(s.headers, hdr)
	return hdr
}

// rewindTo drops every header above `height`, modelling a reorg in which the
// server's chain diverges below our tip. After this, Tip() reports `height` and
// the dropped heights are unknown to HeaderByHeight — so the chain client's
// contiguous reconnect path delivers the NEW chain that addBlock appends next.
func (s *stubNetwork) rewindTo(t *testing.T, height int32) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := int(height) + 1; i < len(s.headers); i++ {
		delete(s.hashIdx, s.headers[i].BlockHash())
	}
	s.headers = s.headers[:height+1]
}

func (s *stubNetwork) Start(_ context.Context) error { return nil }
func (s *stubNetwork) Stop()                         { close(s.done) }
func (s *stubNetwork) Done() <-chan struct{}         { return s.done }
func (s *stubNetwork) WaitForShutdown()              { <-s.done }

func (s *stubNetwork) StartHeight() int32 { return s.startHeight }

func (s *stubNetwork) Tip() int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int32(len(s.headers)) - 1
}

func (s *stubNetwork) Synced() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.synced
}

func (s *stubNetwork) setSynced(b bool) {
	s.mu.Lock()
	s.synced = b
	s.mu.Unlock()
}

// TargetTip returns the stub's server-reported tip (same as Tip for the stub,
// since there is no separate notion of "server ahead of local" in tests that
// don't exercise the sync-in-progress scenario).
func (s *stubNetwork) TargetTip() int32 { return s.Tip() }

func (s *stubNetwork) HeaderByHeight(height int32) *wire.BlockHeader {
	s.mu.Lock()
	defer s.mu.Unlock()
	if height < s.startHeight || int(height) >= len(s.headers) {
		return nil
	}
	// Fix the header's merkle root before handing it out, then return a
	// COPY. The real Network serves headers read-only; the stub instead
	// derives each seeded height's root from its leaves. Stamping here — the
	// single choke point every header consumer passes through, including the
	// single-threaded pre-fan-out defer/flush checks and both concurrent
	// fan-out readers — and returning a copy keeps the s.headers mutation
	// entirely under s.mu, so the lock-free header serialization in
	// buildRelevantTx never races a concurrent stamp.
	s.stampMerkleRootLocked(height)
	hdr := *s.headers[height]
	return &hdr
}

// leavesAtHeight returns the distinct txids the stub serves at the given
// height, sorted for determinism. Callers must hold s.mu.
func (s *stubNetwork) leavesAtHeight(height int32) ([]chainhash.Hash, error) {
	seen := map[string]struct{}{}
	var leaves []chainhash.Hash
	for _, entries := range s.history {
		for _, e := range entries {
			if e.Height != height {
				continue
			}
			if _, ok := seen[e.TxHash]; ok {
				continue
			}
			seen[e.TxHash] = struct{}{}
			h, err := chainhash.NewHashFromStr(e.TxHash)
			if err != nil {
				return nil, err
			}
			leaves = append(leaves, *h)
		}
	}
	sort.Slice(leaves, func(i, j int) bool {
		return leaves[i].String() < leaves[j].String()
	})
	return leaves, nil
}

// stampMerkleRootLocked fixes the header at height to the merkle root of the
// tree over that height's leaves, so a GetMerkle proof folds to it. It is a
// no-op for a height with no seeded leaves, preserving any root a test set
// directly. Callers must hold s.mu.
func (s *stubNetwork) stampMerkleRootLocked(height int32) {
	if height < 0 || int(height) >= len(s.headers) {
		return
	}
	leaves, err := s.leavesAtHeight(height)
	if err != nil || len(leaves) == 0 {
		return
	}
	root, _, _, err := stubMerkle(leaves, leaves[0].String())
	if err != nil {
		return
	}
	s.headers[height].MerkleRoot = root
}

func (s *stubNetwork) HeaderByHash(h *chainhash.Hash) (int32, *wire.BlockHeader, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, ok := s.hashIdx[*h]
	if !ok {
		return 0, nil, false
	}
	return idx, s.headers[idx], true
}

func (s *stubNetwork) TipHash() chainhash.Hash {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.headers) == 0 {
		return chainhash.Hash{}
	}
	return s.headers[len(s.headers)-1].BlockHash()
}

func (s *stubNetwork) TipChangeChan() <-chan *electrum.TipChange         { return s.tipCh }
func (s *stubNetwork) ScripthashChan() <-chan *electrum.ScripthashStatus { return s.scripthashCh }

func (s *stubNetwork) SubscribeScripthash(_ context.Context, sh string) (*electrum.ScripthashStatus, error) {
	s.mu.Lock()
	s.subscribeN++
	hook := s.subscribeHook
	n := s.subscribeN
	s.mu.Unlock()
	if hook != nil {
		if err := hook(n, sh); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.subs[sh]
	return &electrum.ScripthashStatus{Scripthash: sh, Status: status}, nil
}

func (s *stubNetwork) UnsubscribeScripthash(context.Context, string) {}

func (s *stubNetwork) GetHistory(_ context.Context, sh string) ([]electrum.HistoryEntry, error) {
	s.mu.Lock()
	hook := s.historyHook
	s.historyN++
	s.mu.Unlock()
	if hook != nil {
		hook(sh)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]electrum.HistoryEntry(nil), s.history[sh]...), nil
}

func (s *stubNetwork) ListUnspent(_ context.Context, _ string) ([]electrum.UnspentEntry, error) {
	return nil, nil
}

// GetMerkle returns a genuine inclusion proof against a real merkle tree the
// stub builds from every txid it serves at the height — so distinct txids in
// one block fold, via distinct branches, to a single shared root. It is a pure
// reader: the header's merkle root is stamped by HeaderByHeight (which every
// verifyInclusion call goes through first), so GetMerkle never mutates a header
// and cannot race the concurrent header serialization in buildRelevantTx. Tests
// exercising a LYING server override stub behavior instead.
func (s *stubNetwork) ProTxInfo(context.Context, chainhash.Hash) (*electrum.ProTxInfo, error) {
	return nil, electrum.ErrProTxUnsupported
}

func (s *stubNetwork) GetMerkle(_ context.Context, txid string, height int32) (*electrum.MerkleProof, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lyingMerkle {
		// Empty branch: the fold yields the txid, deliberately NOT the
		// header root, modeling a server that cannot prove inclusion.
		return &electrum.MerkleProof{BlockHeight: height, Pos: 0}, nil
	}
	if height < 0 || int(height) >= len(s.headers) {
		return nil, fmt.Errorf("stub: no header at %d", height)
	}
	leaves, err := s.leavesAtHeight(height)
	if err != nil {
		return nil, err
	}
	_, branch, pos, err := stubMerkle(leaves, txid)
	if err != nil {
		return nil, err
	}
	sib := make([]string, len(branch))
	for i, b := range branch {
		sib[i] = b.String()
	}
	return &electrum.MerkleProof{BlockHeight: height, Merkle: sib, Pos: pos}, nil
}

// stubMerkle builds a bitcoin-style merkle tree over leaves and returns the
// root plus the inclusion branch and position for target.
func stubMerkle(leaves []chainhash.Hash, target string) (chainhash.Hash, []chainhash.Hash, uint32, error) {
	tgt, err := chainhash.NewHashFromStr(target)
	if err != nil {
		return chainhash.Hash{}, nil, 0, err
	}
	pos := -1
	for i, l := range leaves {
		if l == *tgt {
			pos = i
			break
		}
	}
	if pos < 0 {
		return chainhash.Hash{}, nil, 0, fmt.Errorf("stub: %s not among height leaves", target)
	}
	level := append([]chainhash.Hash(nil), leaves...)
	var branch []chainhash.Hash
	idx := pos
	for len(level) > 1 {
		if len(level)%2 == 1 {
			level = append(level, level[len(level)-1])
		}
		sibIdx := idx ^ 1
		branch = append(branch, level[sibIdx])
		var next []chainhash.Hash
		for i := 0; i < len(level); i += 2 {
			var cat [64]byte
			copy(cat[:32], level[i][:])
			copy(cat[32:], level[i+1][:])
			next = append(next, chainhash.DoubleHashH(cat[:]))
		}
		level = next
		idx /= 2
	}
	return level[0], branch, uint32(pos), nil
}

func (s *stubNetwork) GetRawTransaction(_ context.Context, txid string) (string, error) {
	s.mu.Lock()
	hook := s.rawTxHook
	s.mu.Unlock()
	if hook != nil {
		hook(txid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hex, ok := s.rawTxs[txid]
	if !ok {
		return "", errors.New("no such tx: " + txid)
	}
	return hex, nil
}

func (s *stubNetwork) GetTransactionVerbose(context.Context, string) (*electrum.VerboseTx, error) {
	return nil, errors.New("not implemented in stub")
}

func (s *stubNetwork) Broadcast(_ context.Context, raw string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bcastErr != nil {
		return "", s.bcastErr
	}
	s.bcasted = append(s.bcasted, raw)
	return "", nil
}

func (s *stubNetwork) EstimateFee(context.Context, int32) (int64, error) {
	return 1000, nil
}

// ----------------------------------------------------------------------------

// testParams returns a minimal *netparams.ChainParams suitable for these
// tests. Only the fields the chain package actually touches are populated;
// notably we set Net so BTCDParams() builds a usable *chaincfg.Params that
// txscript.ExtractPkScriptAddrs accepts.
func testParams() *netparams.ChainParams {
	return &netparams.ChainParams{
		Chain:                   "btc",
		Net:                     chaincfg.SimNetParams.Net,
		GenesisBlock:            chaincfg.SimNetParams.GenesisBlock,
		GenesisHash:             chaincfg.SimNetParams.GenesisHash,
		PubKeyHashAddrID:        chaincfg.SimNetParams.PubKeyHashAddrID,
		ScriptHashAddrID:        chaincfg.SimNetParams.ScriptHashAddrID,
		WitnessPubKeyHashAddrID: chaincfg.SimNetParams.WitnessPubKeyHashAddrID,
		WitnessScriptHashAddrID: chaincfg.SimNetParams.WitnessScriptHashAddrID,
		Bech32HRPSegwit:         chaincfg.SimNetParams.Bech32HRPSegwit,
	}
}

// makeClient constructs an ElectrumClient against a stubNetwork seeded with
// n blocks. The returned client has been Started, the initial
// ClientConnected and BlockConnected (mirroring what the real *electrum.Network
// emits at Start time) have already been drained from the notification
// channel, and the caller is responsible only for Stop()/WaitForShutdown.
func makeClient(t *testing.T, blocks int) (*ElectrumClient, *stubNetwork) {
	t.Helper()
	return makeClientAt(t, blocks, 0)
}

// makeClientAt is makeClient with the stub serving headers only from
// startHeight, as a checkpoint-anchored store does.
func makeClientAt(t *testing.T, blocks int, startHeight int32) (*ElectrumClient, *stubNetwork) {
	t.Helper()
	stub := newStubNetwork()
	stub.startHeight = startHeight
	for i := range blocks {
		stub.addBlock(t, time.Unix(int64(1_700_000_000+i*60), 0))
	}
	stub.synced = true

	c, err := NewElectrumClient(testParams(), stub)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	if err := c.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		c.Stop()
		c.WaitForShutdown()
	})
	// ClientConnected is always enqueued by Start; drain it so tests
	// start from a stable baseline.
	drain(t, c, 1, time.Second)
	// These unit tests exercise live tip delivery and reorgs, not the
	// initial-sync rescan gate (covered by the harness). Mark the client live
	// at one block behind the tip — as the first rescan's handoff would — so the
	// initial tip-change below and the tests' subsequent pushes are dispatched.
	c.connMtx.Lock()
	c.liveDelivery = true
	c.lastConnected = stub.Tip() - 1
	c.connMtx.Unlock()
	if blocks > 0 {
		// Mirror network.headersLoop's "initial tip-change after
		// applying the subscription's initial reply" emission, and
		// drain the resulting BlockConnected. This guarantees bs is
		// populated by the time the caller looks at it.
		stub.pushConnected(t, stub.Tip())
		drain(t, c, 1, time.Second)
	}
	return c, stub
}

// drain blocks until n notifications have been read or until timeout.
func drain(t *testing.T, c *ElectrumClient, n int, d time.Duration) []any {
	t.Helper()
	out := make([]any, 0, n)
	timeout := time.After(d)
	for len(out) < n {
		select {
		case ntfn, ok := <-c.Notifications():
			if !ok {
				t.Fatalf("notifications channel closed after %d ntfns", len(out))
			}
			out = append(out, ntfn)
		case <-timeout:
			t.Fatalf("timeout waiting for %d notifications; got %d", n, len(out))
		}
	}
	return out
}

// newGatedClient starts a client in its real initial state: the live-tip gate is
// CLOSED (liveDelivery false), as it is before the first rescan completes. Unlike
// makeClient it does not mark the client live, so tests can exercise tip
// suppression and the rescan->live handoff.
func newGatedClient(t *testing.T, blocks int) (*ElectrumClient, *stubNetwork) {
	t.Helper()
	stub := newStubNetwork()
	for i := range blocks {
		stub.addBlock(t, time.Unix(int64(1_700_000_000+i*60), 0))
	}
	stub.synced = true
	c, err := NewElectrumClient(testParams(), stub)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	if err := c.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		c.Stop()
		c.WaitForShutdown()
	})
	drain(t, c, 1, time.Second) // ClientConnected
	return c, stub
}

// assertNoNtfn fails if any notification arrives within d. Used to assert the
// live-tip gate is suppressing BlockConnected.
func assertNoNtfn(t *testing.T, c *ElectrumClient, d time.Duration) {
	t.Helper()
	select {
	case n, ok := <-c.Notifications():
		if ok {
			t.Fatalf("unexpected notification while gate closed: %#v", n)
		}
	case <-time.After(d):
	}
}

func TestElectrumBackEndAndCapability(t *testing.T) {
	c, _ := makeClient(t, 1)
	if c.BackEnd() != "electrum" {
		t.Fatalf("BackEnd = %q", c.BackEnd())
	}
	if _, ok := any(c).(ElectrumBackend); !ok {
		t.Fatal("ElectrumClient should satisfy ElectrumBackend")
	}
	found := false
	for _, b := range BackEnds() {
		if b == ElectrumBackEnd {
			found = true
		}
	}
	if !found {
		t.Fatal("electrum not in BackEnds()")
	}
}

func TestElectrumGetBestBlock(t *testing.T) {
	c, stub := makeClient(t, 5)
	hash, height, err := c.GetBestBlock()
	if err != nil {
		t.Fatalf("GetBestBlock: %v", err)
	}
	if height != 4 {
		t.Fatalf("height = %d, want 4", height)
	}
	want := stub.headers[4].BlockHash()
	if *hash != want {
		t.Fatalf("hash mismatch: got %s, want %s", hash, want)
	}
}

func TestElectrumGetBlockHashAndHeader(t *testing.T) {
	c, stub := makeClient(t, 3)
	for i := range int64(3) {
		h, err := c.GetBlockHash(i)
		if err != nil {
			t.Fatalf("GetBlockHash(%d): %v", i, err)
		}
		want := stub.headers[i].BlockHash()
		if *h != want {
			t.Fatalf("hash[%d] mismatch", i)
		}
		hdr, err := c.GetBlockHeader(h)
		if err != nil {
			t.Fatalf("GetBlockHeader: %v", err)
		}
		if hdr.BlockHash() != want {
			t.Fatalf("header[%d] hash mismatch", i)
		}
	}
	if _, err := c.GetBlockHash(99); err == nil {
		t.Fatal("expected error for out-of-range height")
	}
	bad := chainhash.Hash{31: 1}
	if _, err := c.GetBlockHeader(&bad); err == nil {
		t.Fatal("expected error for unknown hash")
	}
}

func TestElectrumGetBlockUnimplemented(t *testing.T) {
	c, _ := makeClient(t, 1)
	if _, err := c.GetBlock(&chainhash.Hash{}); !errors.Is(err, ErrUnimplemented) {
		t.Fatalf("expected ErrUnimplemented, got %v", err)
	}
}

func TestElectrumTipChangeBecomesBlockConnected(t *testing.T) {
	c, stub := makeClient(t, 3)
	// makeClient already drained the initial ClientConnected and
	// startup BlockConnected.
	// Add a new block and push a tip-change.
	stub.addBlock(t, time.Unix(1_700_000_999, 0))
	stub.pushConnected(t, 3)
	// Expect a BlockConnected with height 3.
	got := drain(t, c, 1, 2*time.Second)[0]
	bc, ok := got.(BlockConnected)
	if !ok {
		t.Fatalf("ntfn = %T, want BlockConnected", got)
	}
	if bc.Height != 3 {
		t.Fatalf("BlockConnected.Height = %d, want 3", bc.Height)
	}
}

func TestElectrumBlockStamp(t *testing.T) {
	c, stub := makeClient(t, 2)
	// After makeClient, the initial BlockConnected at Tip()==1 has been
	// drained; bs is the resulting block stamp.
	bs, err := c.BlockStamp()
	if err != nil {
		t.Fatalf("BlockStamp: %v", err)
	}
	if bs.Height != 1 {
		t.Fatalf("initial BlockStamp.Height = %d, want 1", bs.Height)
	}

	// Push a tip-change; BlockStamp should advance after we read the
	// BlockConnected notification.
	stub.addBlock(t, time.Unix(1_700_001_000, 0))
	stub.pushConnected(t, 2)
	drain(t, c, 1, time.Second) // consume BlockConnected
	bs, err = c.BlockStamp()
	if err != nil {
		t.Fatalf("BlockStamp after tip: %v", err)
	}
	if bs.Height != 2 {
		t.Fatalf("BlockStamp.Height = %d, want 2", bs.Height)
	}
}

func TestElectrumNotifyReceivedAndRelevantTx(t *testing.T) {
	c, stub := makeClient(t, 3)
	// makeClient already drained initial ClientConnected + BlockConnected.

	addr, sh := newSimnetAddr(t)

	// Pre-seed the stub: subscribe will return empty status, then a
	// status-change notification triggers history fetch + RelevantTx.
	txid, rawHex := synthTx(t)
	stub.history[sh] = []electrum.HistoryEntry{{Height: 2, TxHash: txid}}
	stub.rawTxs[txid] = rawHex

	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}

	// Push a status notification — the client should fetch the history
	// and emit a RelevantTx.
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}

	ntfns := drain(t, c, 1, 2*time.Second)
	rt, ok := ntfns[0].(RelevantTx)
	if !ok {
		t.Fatalf("ntfn = %T, want RelevantTx", ntfns[0])
	}
	if rt.Block == nil || rt.Block.Height != 2 {
		t.Fatalf("RelevantTx.Block = %+v, want height 2", rt.Block)
	}
	if rt.TxRecord == nil {
		t.Fatal("RelevantTx.TxRecord nil")
	}
}

// TestElectrumSubscribeEmitsInitialPendingTx is the regression for review2 #5:
// when a tx is already in the server's history at subscribe time, the wallet
// must see it. Pre-fix, SubscribeScripthash returned the current status
// synchronously, no initial notification was enqueued, and a mempool tx would
// stay invisible until it confirmed.
func TestElectrumSubscribeEmitsInitialPendingTx(t *testing.T) {
	c, stub := makeClient(t, 3)

	addr, sh := newSimnetAddr(t)

	// Pre-seed history with a pending (height=0) tx.
	txid, rawHex := synthTxToAddr(t, addr)
	stub.history[sh] = []electrum.HistoryEntry{{Height: 0, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	// And a non-empty status so subscribeAddress triggers the initial
	// diff path.
	stub.subs[sh] = "initial"

	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}

	// The first emission after subscribe should be a RelevantTx for the
	// pending tx, with no block meta.
	ntfns := drain(t, c, 1, 2*time.Second)
	rt, ok := ntfns[0].(RelevantTx)
	if !ok {
		t.Fatalf("ntfn = %T, want RelevantTx", ntfns[0])
	}
	if rt.Block != nil {
		t.Fatalf("RelevantTx.Block = %+v, want nil for mempool", rt.Block)
	}
	if rt.TxRecord == nil || rt.TxRecord.Hash.String() != txid {
		t.Fatalf("RelevantTx.TxRecord txid = %v, want %s", rt.TxRecord, txid)
	}
}

func TestElectrumNotifyBlocksIsNoop(t *testing.T) {
	c, _ := makeClient(t, 1)
	if err := c.NotifyBlocks(); err != nil {
		t.Fatalf("NotifyBlocks returned %v", err)
	}
}

func TestElectrumSendRawTransaction(t *testing.T) {
	c, stub := makeClient(t, 1)
	tx := wire.NewMsgTx(wire.TxVersion)
	tx.AddTxIn(&wire.TxIn{PreviousOutPoint: wire.OutPoint{Index: 0}})
	tx.AddTxOut(&wire.TxOut{Value: 100, PkScript: []byte{0x51}})
	hash, err := c.SendRawTransaction(&bisonwire.Tx{MsgTx: *tx, Chain: "btc"}, false)
	if err != nil {
		t.Fatalf("SendRawTransaction: %v", err)
	}
	want := tx.TxHash()
	if *hash != want {
		t.Fatal("returned hash mismatch")
	}
	if len(stub.bcasted) != 1 {
		t.Fatalf("expected 1 broadcast, got %d", len(stub.bcasted))
	}
}

// TestElectrumSendRawTransactionErrors guards what a failed send says: only a
// server's reply refuses a transaction. A send that got none, as with no
// server or a request that timed out, is ErrBackendUnavailable, so the wallet
// keeps a transaction that may be in the mempool.
func TestElectrumSendRawTransactionErrors(t *testing.T) {
	tx := wire.NewMsgTx(wire.TxVersion)
	tx.AddTxIn(&wire.TxIn{PreviousOutPoint: wire.OutPoint{Index: 0}})
	tx.AddTxOut(&wire.TxOut{Value: 100, PkScript: []byte{0x51}})
	btx := &bisonwire.Tx{MsgTx: *tx, Chain: "btc"}

	c, stub := makeClient(t, 1)
	stub.bcastErr = context.DeadlineExceeded
	if _, err := c.SendRawTransaction(btx, false); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("a send with no answer: err = %v, want ErrBackendUnavailable", err)
	}
	stub.bcastErr = &electrum.RPCError{Code: 1, Message: "bad-txns-inputs-missingorspent"}
	_, err := c.SendRawTransaction(btx, false)
	if err == nil || errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("a server's refusal: err = %v, want a refusal", err)
	}
}

// TestElectrumSendRawTransactionDashSpecial guards that a Dash special
// transaction is broadcast with its type and extra payload. Without them the
// server sees a different transaction and rejects it.
func TestElectrumSendRawTransactionDashSpecial(t *testing.T) {
	const (
		rawHex = "03000500010000000000000000000000000000000000000000000000000000000000000000ffffffff0403abcdefffffffff010065cd1d000000001976a914111111111111111111111111111111111111111188ac000000000a0102030405060708090a"
		txid   = "fbf8d764239596655ac584f166bd889ef532dbd850778345a30e814d0f11980c"
	)
	raw, err := hex.DecodeString(rawHex)
	if err != nil {
		t.Fatal(err)
	}
	tx := &bisonwire.Tx{Chain: "dash"}
	if err := tx.Deserialize(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}

	c, stub := makeClient(t, 1)
	hash, err := c.SendRawTransaction(tx, false)
	if err != nil {
		t.Fatalf("SendRawTransaction: %v", err)
	}
	if hash.String() != txid {
		t.Errorf("hash = %s, want %s", hash, txid)
	}
	if len(stub.bcasted) != 1 || stub.bcasted[0] != rawHex {
		t.Fatalf("broadcast = %v, want [%s]", stub.bcasted, rawHex)
	}
}

// TestElectrumTipChangeMultiBlock is the regression for review2 #3: a single
// network tip-change event covering N blocks must produce N
// BlockConnected notifications, not just one for the final height.
// waddrmgr.PutSyncedTo chains prev-hash → hash, so a single multi-block
// notification would roll back and leave the wallet stuck at the old tip.
func TestElectrumTipChangeMultiBlock(t *testing.T) {
	c, stub := makeClient(t, 2)
	// Add 3 more blocks; deliver a single TipChange covering all of them.
	for i := range 3 {
		stub.addBlock(t, time.Unix(int64(1_700_000_000+(2+i)*60), 0))
	}
	stub.tipCh <- &electrum.TipChange{Connected: []int32{2, 3, 4}}

	got := drain(t, c, 3, 2*time.Second)
	for i, n := range got {
		bc, ok := n.(BlockConnected)
		if !ok {
			t.Fatalf("ntfn[%d] = %T, want BlockConnected", i, n)
		}
		if want := int32(2 + i); bc.Height != want {
			t.Errorf("ntfn[%d].Height = %d, want %d", i, bc.Height, want)
		}
	}
}

// TestElectrumBlockDisconnectedOnRewind is the regression for review2 #1:
// when the network emits a TipChange with Disconnected entries, the chain
// client must emit a BlockDisconnected for each — otherwise the wallet's
// orphan rollback path (disconnectBlock → TxStore.Rollback) is never
// driven and orphaned txs stay confirmed until the next process restart.
func TestElectrumBlockDisconnectedOnRewind(t *testing.T) {
	c, stub := makeClient(t, 5)

	// A pure rewind with no replacement chain yet: the tip drops to height 1, so
	// the contiguous reconnect path has nothing to re-deliver and we see only
	// the disconnects.
	stub.rewindTo(t, 1)
	disc := []electrum.DisconnectedBlock{
		{Hash: [32]byte{1}, Height: 4, Time: 1_700_001_000},
		{Hash: [32]byte{2}, Height: 3, Time: 1_700_000_940},
		{Hash: [32]byte{3}, Height: 2, Time: 1_700_000_880},
	}
	stub.pushDisconnected(t, disc...)

	got := drain(t, c, 3, 2*time.Second)
	for i, n := range got {
		bd, ok := n.(BlockDisconnected)
		if !ok {
			t.Fatalf("ntfn[%d] = %T, want BlockDisconnected", i, n)
		}
		if bd.Height != disc[i].Height {
			t.Errorf("ntfn[%d].Height = %d, want %d", i, bd.Height, disc[i].Height)
		}
		if bd.Hash != chainhash.Hash(disc[i].Hash) {
			t.Errorf("ntfn[%d].Hash = %s, want %x", i, bd.Hash, disc[i].Hash)
		}
	}
}

// TestElectrumReorgEvent confirms a TipChange carrying BOTH a rewind and a
// replacement connect range produces disconnects first, connects second.
// The wallet's disconnectBlock must run before the new connects so syncedTo
// is on the common ancestor before any new blocks are recorded.
func TestElectrumReorgEvent(t *testing.T) {
	c, stub := makeClient(t, 5)

	// Two existing blocks are being replaced by two new ones.
	stub.addBlock(t, time.Unix(1_700_001_000, 0)) // new height 5
	stub.tipCh <- &electrum.TipChange{
		Disconnected: []electrum.DisconnectedBlock{
			{Hash: [32]byte{0xff}, Height: 4, Time: 1_700_000_960},
			{Hash: [32]byte{0xfe}, Height: 3, Time: 1_700_000_900},
		},
		Connected: []int32{5},
	}

	got := drain(t, c, 5, 2*time.Second)
	if _, ok := got[0].(BlockDisconnected); !ok {
		t.Fatalf("got[0] = %T, want BlockDisconnected", got[0])
	}
	if _, ok := got[1].(BlockDisconnected); !ok {
		t.Fatalf("got[1] = %T, want BlockDisconnected", got[1])
	}
	// After rolling back past the reorg point, the chain reconnects every block
	// from the common ancestor up to the new tip — contiguously, so
	// PutSyncedTo's prev-block chain holds — ending at the new tip (height 5).
	for i, wantHeight := range []int32{3, 4, 5} {
		bc, ok := got[2+i].(BlockConnected)
		if !ok {
			t.Fatalf("got[%d] = %T, want BlockConnected", 2+i, got[2+i])
		}
		if bc.Height != wantHeight {
			t.Fatalf("got[%d] BlockConnected.Height = %d, want %d", 2+i, bc.Height, wantHeight)
		}
	}
}

// TestElectrumRescanLiveHandoff is the regression for the rescan->live sync gap:
// blocks mined DURING the initial rescan must not be dropped. Until the first
// rescan completes the client suppresses live tip changes (the rescan owns
// SyncedTo); at the handoff (goLive) it delivers a contiguous BlockConnected
// catch-up for every block mined during the rescan, so SyncedTo advances to the
// real tip without a gap. Before the fix, a block mined mid-rescan broke
// waddrmgr.PutSyncedTo's prev-block chain and the wallet hung forever.
func TestElectrumRescanLiveHandoff(t *testing.T) {
	c, stub := newGatedClient(t, 6) // heights 0..5, tip=5, gate CLOSED

	// Two blocks are mined "during the rescan", arriving as live tip changes
	// while the gate is still closed. They must be suppressed, not delivered.
	stub.addBlock(t, time.Unix(1_700_001_000, 0)) // tip 6
	stub.addBlock(t, time.Unix(1_700_001_060, 0)) // tip 7
	stub.pushConnected(t, 6)
	stub.pushConnected(t, 7)
	assertNoNtfn(t, c, 300*time.Millisecond)

	// The rescan finished at the tip it froze (5). goLive hands off and must
	// deliver the two blocks mined during the rescan, contiguously from 6.
	c.goLive(5)
	got := drain(t, c, 2, 2*time.Second)
	for i, n := range got {
		bc, ok := n.(BlockConnected)
		if !ok {
			t.Fatalf("handoff ntfn[%d] = %T, want BlockConnected", i, n)
		}
		if want := int32(6 + i); bc.Height != want {
			t.Fatalf("handoff ntfn[%d].Height = %d, want %d", i, bc.Height, want)
		}
	}

	// Now live: a subsequent block is delivered normally and contiguously.
	stub.addBlock(t, time.Unix(1_700_001_120, 0)) // tip 8
	stub.pushConnected(t, 8)
	got = drain(t, c, 1, 2*time.Second)
	if bc, ok := got[0].(BlockConnected); !ok || bc.Height != 8 {
		t.Fatalf("post-handoff ntfn = %#v, want BlockConnected height 8", got[0])
	}
}

// TestElectrumGoLiveIdempotent confirms the handoff happens once: a later
// rescan's goLive (already live, possibly at a lower tip) re-opens nothing and
// re-delivers nothing, so SyncedTo isn't perturbed once the wallet is live.
func TestElectrumGoLiveIdempotent(t *testing.T) {
	c, stub := newGatedClient(t, 4) // heights 0..3, tip=3, gate CLOSED

	stub.addBlock(t, time.Unix(1_700_001_000, 0)) // tip 4
	c.goLive(3)                                   // first handoff: delivers 4
	got := drain(t, c, 1, 2*time.Second)
	if bc, ok := got[0].(BlockConnected); !ok || bc.Height != 4 {
		t.Fatalf("first goLive ntfn = %#v, want BlockConnected height 4", got[0])
	}

	// A later rescan finishes (at the same or a lower height). goLive must be a
	// no-op: it neither resets the delivered watermark nor re-delivers blocks.
	c.goLive(2)
	assertNoNtfn(t, c, 300*time.Millisecond)

	// And live delivery still continues contiguously from where it left off.
	stub.addBlock(t, time.Unix(1_700_001_060, 0)) // tip 5
	stub.pushConnected(t, 5)
	got = drain(t, c, 1, 2*time.Second)
	if bc, ok := got[0].(BlockConnected); !ok || bc.Height != 5 {
		t.Fatalf("post-idempotent ntfn = %#v, want BlockConnected height 5", got[0])
	}
}

// TestElectrumReorgReconnectsNewChain exercises a realistic reorg: the server's
// chain diverges below our tip (headers dropped), so after emitting a
// BlockDisconnected per orphaned block the client must reconnect the WHOLE new
// chain from the fork point up to the new tip — contiguously, so PutSyncedTo's
// prev-block chain holds across the reorg, not just deliver the new tip.
func TestElectrumReorgReconnectsNewChain(t *testing.T) {
	c, stub := makeClient(t, 6) // heights 0..5, tip=5, live, lastConnected=5

	// Reorg: drop 3,4,5 and build a different chain to height 4.
	stub.rewindTo(t, 2)
	stub.addBlock(t, time.Unix(1_700_002_000, 0)) // new height 3
	stub.addBlock(t, time.Unix(1_700_002_060, 0)) // new height 4
	stub.tipCh <- &electrum.TipChange{
		Disconnected: []electrum.DisconnectedBlock{
			{Hash: [32]byte{0x05}, Height: 5, Time: 1_700_001_300},
			{Hash: [32]byte{0x04}, Height: 4, Time: 1_700_001_240},
			{Hash: [32]byte{0x03}, Height: 3, Time: 1_700_001_180},
		},
	}

	// 3 disconnects (5,4,3 newest-first), then a contiguous reconnect of the new
	// chain from the fork point (3,4).
	got := drain(t, c, 5, 2*time.Second)
	for i, wantHeight := range []int32{5, 4, 3} {
		bd, ok := got[i].(BlockDisconnected)
		if !ok {
			t.Fatalf("got[%d] = %T, want BlockDisconnected", i, got[i])
		}
		if bd.Height != wantHeight {
			t.Fatalf("got[%d] BlockDisconnected.Height = %d, want %d", i, bd.Height, wantHeight)
		}
	}
	newTip := stub.Tip()
	for i, wantHeight := range []int32{3, 4} {
		bc, ok := got[3+i].(BlockConnected)
		if !ok {
			t.Fatalf("got[%d] = %T, want BlockConnected", 3+i, got[3+i])
		}
		if bc.Height != wantHeight {
			t.Fatalf("got[%d] BlockConnected.Height = %d, want %d", 3+i, bc.Height, wantHeight)
		}
		// The reconnected blocks must be the NEW chain (from the post-rewind
		// header store), not the orphaned ones.
		if hdr := stub.HeaderByHeight(wantHeight); hdr == nil || bc.Hash != hdr.BlockHash() {
			t.Fatalf("got[%d] reconnect hash != new-chain header at height %d", 3+i, wantHeight)
		}
	}
	if got[4].(BlockConnected).Height != newTip {
		t.Fatalf("final reconnect height = %d, want new tip %d", got[4].(BlockConnected).Height, newTip)
	}
}

// TestElectrumScripthashAheadOfHeaders is the regression for review2 #6:
// when a scripthash status notification reports a tx at a confirmed height
// whose header hasn't been appended locally yet, the chain client must NOT
// emit a RelevantTx with blockMeta=nil (which would record the tx as
// unmined forever, since the next status-diff would treat it as
// already-seen). The tx must be deferred and flushed once the tip catches
// up.
func TestElectrumScripthashAheadOfHeaders(t *testing.T) {
	c, stub := makeClient(t, 2)

	addr, sh := newSimnetAddr(t)
	// Synthesize a tx that the wallet will see as relevant once the
	// header at height=5 lands.
	txid, rawHex := synthTxToAddr(t, addr)
	stub.history[sh] = []electrum.HistoryEntry{{Height: 5, TxHash: txid}}
	stub.rawTxs[txid] = rawHex

	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}

	// Push the scripthash status BEFORE the header arrives. Pre-fix, the
	// chain client would have emitted RelevantTx(blockMeta=nil), persist
	// the tx as unmined, and never self-heal.
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "h5"}

	// Confirm no premature emission within a short window.
	select {
	case n := <-c.Notifications():
		t.Fatalf("unexpected early notification %T while header missing", n)
	case <-time.After(50 * time.Millisecond):
	}

	// Verify the entry parked in pending.
	c.addrCacheMtx.Lock()
	entry := c.addrCache[sh]
	pendCount := 0
	if entry != nil {
		pendCount = len(entry.pending)
	}
	c.addrCacheMtx.Unlock()
	if pendCount != 1 {
		t.Fatalf("expected 1 deferred entry, got %d", pendCount)
	}

	// Now the headers catch up. The tip-change should drive a flush and
	// emit the deferred RelevantTx with proper block meta.
	for i := 2; i <= 5; i++ {
		stub.addBlock(t, time.Unix(int64(1_700_001_000+i*60), 0))
	}
	stub.tipCh <- &electrum.TipChange{Connected: []int32{2, 3, 4, 5}}

	got := drain(t, c, 5, 2*time.Second) // 4 BlockConnected + 1 RelevantTx
	var rt *RelevantTx
	for _, n := range got {
		if r, ok := n.(RelevantTx); ok {
			rt = &r
			break
		}
	}
	if rt == nil {
		t.Fatal("expected a RelevantTx after tip catch-up")
	}
	if rt.Block == nil {
		t.Fatal("RelevantTx.Block = nil; expected confirmed block meta")
	}
	if rt.Block.Height != 5 {
		t.Fatalf("RelevantTx.Block.Height = %d, want 5", rt.Block.Height)
	}
}

// TestElectrumConfirmationsWaitForSync: before the header store is synced, a
// confirmed history entry is held in pending rather than verified against a
// header nothing has authenticated yet, and Rescan, Sweep and verifyInclusion
// refuse. The first tip change after the store syncs releases the entry, even
// while the initial rescan still suppresses connects.
func TestElectrumConfirmationsWaitForSync(t *testing.T) {
	stub := newStubNetwork()
	for i := range 6 {
		stub.addBlock(t, time.Unix(int64(1_700_000_000+i*60), 0))
	}
	c, err := NewElectrumClient(testParams(), stub)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	if err := c.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		c.Stop()
		c.WaitForShutdown()
	})
	drain(t, c, 1, time.Second) // ClientConnected

	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTxToAddr(t, addr)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 3, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "h3"}
	select {
	case n := <-c.Notifications():
		t.Fatalf("notification %T before the header store synced", n)
	case <-time.After(50 * time.Millisecond):
	}
	c.addrCacheMtx.Lock()
	var pending int
	if entry := c.addrCache[sh]; entry != nil {
		pending = len(entry.pending)
	}
	c.addrCacheMtx.Unlock()
	if pending != 1 {
		t.Fatalf("%d pending entries before sync, want 1", pending)
	}
	if err := c.verifyInclusion(txid, 3); err == nil {
		t.Fatal("verifyInclusion succeeded before the header store synced")
	}
	if err := c.Rescan(nil, nil, nil); err == nil || !strings.Contains(err.Error(), "before initial header sync") {
		t.Fatalf("Rescan before sync: got %v", err)
	}
	if _, _, err := c.Sweep(nil); err == nil || !strings.Contains(err.Error(), "before initial header sync") {
		t.Fatalf("Sweep before sync: got %v", err)
	}

	// The network marks the store synced, then publishes the baseline tip
	// change. liveDelivery is still false (no rescan has finished), so no
	// BlockConnected is delivered, but the pending entry is.
	stub.setSynced(true)
	stub.pushConnected(t, stub.Tip())
	got := drain(t, c, 1, 2*time.Second)
	rt, ok := got[0].(RelevantTx)
	if !ok {
		t.Fatalf("got %T after sync, want RelevantTx", got[0])
	}
	if rt.Block == nil || rt.Block.Height != 3 {
		t.Fatalf("RelevantTx block %+v, want height 3", rt.Block)
	}
}

// pauseSyncedNetwork pauses the first Synced call made while armed, after
// reading the stub's value and before returning it, so a test can complete
// the sync transition between that read and the caller acting on it.
type pauseSyncedNetwork struct {
	*stubNetwork
	armed   atomic.Bool
	entered chan struct{}
	resume  chan struct{}
}

func (s *pauseSyncedNetwork) Synced() bool {
	synced := s.stubNetwork.Synced()
	if s.armed.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.resume
	}
	return synced
}

// TestElectrumSyncFlushLateCommit: a status diff that reads Synced false,
// decides to defer a confirmed entry, and commits it to pending only after the
// one-time sync flush has run (and skipped the entry, whose pending was still
// empty) must still emit it. The client is not started, so the status diff
// is the only Synced reader while the pause is armed.
func TestElectrumSyncFlushLateCommit(t *testing.T) {
	stub := newStubNetwork()
	for i := range 6 {
		stub.addBlock(t, time.Unix(int64(1_700_000_000+i*60), 0))
	}
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTxToAddr(t, addr)
	stub.history[sh] = []electrum.HistoryEntry{{Height: 3, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	net := &pauseSyncedNetwork{stubNetwork: stub, entered: make(chan struct{}), resume: make(chan struct{})}

	c, err := NewElectrumClient(testParams(), net)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	c.ctx = t.Context()
	c.quit = make(chan struct{})
	c.enqueueNotification = make(chan any, 8)
	entry := &scripthashEntry{}
	c.addrCacheMtx.Lock()
	c.addrCache[sh] = entry
	c.addrCacheMtx.Unlock()

	net.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		entry.proc.Lock()
		defer entry.proc.Unlock()
		_, _, err := c.refetchEntry(sh, entry, func() ([]electrum.HistoryEntry, error) {
			return stub.GetHistory(t.Context(), sh)
		}, "status")
		done <- err
	}()

	// The status diff has read Synced false. Complete the sync and run the
	// one-time flush before it commits.
	<-net.entered
	stub.setSynced(true)
	c.dispatchTipChange(&electrum.TipChange{Connected: []int32{stub.Tip()}})
	if !c.flushedOnSync {
		t.Fatal("test setup: the sync flush did not run")
	}
	close(net.resume)
	if err := <-done; err != nil {
		t.Fatalf("refetchEntry: %v", err)
	}

	c.addrCacheMtx.Lock()
	pending := len(entry.pending)
	c.addrCacheMtx.Unlock()
	if pending != 0 {
		t.Fatalf("%d deferred entries left pending on a synced store", pending)
	}
	select {
	case n := <-c.enqueueNotification:
		rt, ok := n.(RelevantTx)
		if !ok || rt.Block == nil || rt.Block.Height != 3 {
			t.Fatalf("got %#v, want a RelevantTx at height 3", n)
		}
	default:
		t.Fatal("no RelevantTx emitted for the late-committed entry")
	}
}

// TestElectrumLateCommitFlushSkipsFailedFetch: the flush refetchEntry runs
// after a late commit releases only the entries deferred for their headers.
// An entry whose raw-tx fetch failed in the same pass stays pending without
// a second fetch, and the next tip change retries it.
func TestElectrumLateCommitFlushSkipsFailedFetch(t *testing.T) {
	stub := newStubNetwork()
	for i := range 6 {
		stub.addBlock(t, time.Unix(int64(1_700_000_000+i*60), 0))
	}
	addr, sh := newSimnetAddr(t)
	confTxid, confRaw := synthTxToAddr(t, addr)
	memTxid, memRaw := synthTxToAddr(t, addr)
	// The mempool transaction's raw bytes are not served yet, so its fetch
	// fails.
	stub.history[sh] = []electrum.HistoryEntry{{Height: 3, TxHash: confTxid}, {Height: 0, TxHash: memTxid}}
	stub.rawTxs[confTxid] = confRaw
	var memFetches atomic.Int32
	stub.rawTxHook = func(txid string) {
		if txid == memTxid {
			memFetches.Add(1)
		}
	}
	net := &pauseSyncedNetwork{stubNetwork: stub, entered: make(chan struct{}), resume: make(chan struct{})}

	c, err := NewElectrumClient(testParams(), net)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	c.ctx = t.Context()
	c.quit = make(chan struct{})
	c.enqueueNotification = make(chan any, 8)
	entry := &scripthashEntry{}
	c.addrCacheMtx.Lock()
	c.addrCache[sh] = entry
	c.addrCacheMtx.Unlock()

	// The status diff reads Synced false for the confirmed entry and defers
	// it; the sync flush runs before the diff commits.
	net.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		entry.proc.Lock()
		defer entry.proc.Unlock()
		_, _, err := c.refetchEntry(sh, entry, func() ([]electrum.HistoryEntry, error) {
			return stub.GetHistory(t.Context(), sh)
		}, "status")
		done <- err
	}()
	<-net.entered
	stub.setSynced(true)
	c.dispatchTipChange(&electrum.TipChange{Connected: []int32{stub.Tip()}})
	if !c.flushedOnSync {
		t.Fatal("test setup: the sync flush did not run")
	}
	close(net.resume)
	if err := <-done; err != nil {
		t.Fatalf("refetchEntry: %v", err)
	}

	if n := memFetches.Load(); n != 1 {
		t.Fatalf("failed mempool transaction fetched %d times in one pass, want 1", n)
	}
	c.addrCacheMtx.Lock()
	pending := append([]electrum.HistoryEntry(nil), entry.pending...)
	c.addrCacheMtx.Unlock()
	if len(pending) != 1 || pending[0].TxHash != memTxid {
		t.Fatalf("pending %+v, want only the failed mempool transaction", pending)
	}
	select {
	case n := <-c.enqueueNotification:
		rt, ok := n.(RelevantTx)
		if !ok || rt.Block == nil || rt.Block.Height != 3 || rt.TxRecord == nil || rt.TxRecord.Hash.String() != confTxid {
			t.Fatalf("got %#v, want the header-deferred RelevantTx at height 3", n)
		}
	default:
		t.Fatal("the header-deferred entry was not flushed after the late commit")
	}
	select {
	case n := <-c.enqueueNotification:
		t.Fatalf("unexpected notification %#v in the same pass", n)
	default:
	}

	// The server recovers; the next tip change's flush retries the entry.
	stub.mu.Lock()
	stub.rawTxs[memTxid] = memRaw
	stub.mu.Unlock()
	c.flushPending()
	if n := memFetches.Load(); n != 2 {
		t.Fatalf("mempool transaction fetched %d times after the tip-change flush, want 2", n)
	}
	select {
	case n := <-c.enqueueNotification:
		rt, ok := n.(RelevantTx)
		if !ok || rt.Block != nil || rt.TxRecord == nil || rt.TxRecord.Hash.String() != memTxid {
			t.Fatalf("got %#v, want the retried mempool RelevantTx", n)
		}
	default:
		t.Fatal("the tip-change flush did not retry the failed entry")
	}
}

// TestElectrumDuplicateHistoryEntryAcrossReadinessChange: a history reply
// that lists the same (txid, height) twice, with the store becoming synced
// between the diff's readiness checks of the two copies, fetches the
// transaction once in the pass. The copies are judged as one entry, deferred
// for its header and flushed after the commit, rather than one deferred and
// one emitted or failed.
func TestElectrumDuplicateHistoryEntryAcrossReadinessChange(t *testing.T) {
	for _, serve := range []bool{false, true} {
		name := "fetch fails"
		if serve {
			name = "fetch succeeds"
		}
		t.Run(name, func(t *testing.T) {
			stub := newStubNetwork()
			for i := range 6 {
				stub.addBlock(t, time.Unix(int64(1_700_000_000+i*60), 0))
			}
			addr, sh := newSimnetAddr(t)
			txid, rawHex := synthTxToAddr(t, addr)
			stub.history[sh] = []electrum.HistoryEntry{{Height: 3, TxHash: txid}, {Height: 3, TxHash: txid}}
			if serve {
				stub.rawTxs[txid] = rawHex
			}
			var fetches atomic.Int32
			stub.rawTxHook = func(string) { fetches.Add(1) }
			net := &pauseSyncedNetwork{stubNetwork: stub, entered: make(chan struct{}), resume: make(chan struct{})}

			c, err := NewElectrumClient(testParams(), net)
			if err != nil {
				t.Fatalf("NewElectrumClient: %v", err)
			}
			c.ctx = t.Context()
			c.quit = make(chan struct{})
			c.enqueueNotification = make(chan any, 8)
			entry := &scripthashEntry{}
			c.addrCacheMtx.Lock()
			c.addrCache[sh] = entry
			c.addrCacheMtx.Unlock()

			// The first copy's readiness check reads Synced false; the store
			// is synced before the diff checks the second.
			net.armed.Store(true)
			done := make(chan error, 1)
			go func() {
				entry.proc.Lock()
				defer entry.proc.Unlock()
				_, _, err := c.refetchEntry(sh, entry, func() ([]electrum.HistoryEntry, error) {
					return stub.GetHistory(t.Context(), sh)
				}, "status")
				done <- err
			}()
			<-net.entered
			stub.setSynced(true)
			close(net.resume)
			if err := <-done; err != nil {
				t.Fatalf("refetchEntry: %v", err)
			}

			if n := fetches.Load(); n != 1 {
				t.Fatalf("transaction fetched %d times in one pass, want 1", n)
			}
			c.addrCacheMtx.Lock()
			pending := append([]electrum.HistoryEntry(nil), entry.pending...)
			seen := append([]electrum.HistoryEntry(nil), entry.lastHistory...)
			c.addrCacheMtx.Unlock()
			var notes []any
			for len(c.enqueueNotification) > 0 {
				notes = append(notes, <-c.enqueueNotification)
			}
			if !serve {
				if len(pending) != 1 || pending[0].TxHash != txid || len(seen) != 0 || len(notes) != 0 {
					t.Fatalf("pending %+v, baseline %+v, notifications %d; want the entry pending alone",
						pending, seen, len(notes))
				}
				return
			}
			if len(pending) != 0 || len(seen) != 1 || seen[0].TxHash != txid {
				t.Fatalf("pending %+v, baseline %+v; want the entry in the baseline once", pending, seen)
			}
			if len(notes) != 1 {
				t.Fatalf("%d notifications, want one RelevantTx", len(notes))
			}
			rt, ok := notes[0].(RelevantTx)
			if !ok || rt.Block == nil || rt.Block.Height != 3 || rt.TxRecord == nil || rt.TxRecord.Hash.String() != txid {
				t.Fatalf("got %#v, want a RelevantTx at height 3", notes[0])
			}
		})
	}
}

// TestElectrumNotificationHandlerSurvivesNoInitialTip is the regression for
// review2 #4: the handler used to call GetBestBlock at startup and tear the
// whole client down (close dequeue + go Stop()) if it failed. The wallet's
// chain-notification loop then exits silently and the wallet never syncs.
// The fix is to never call GetBestBlock here and to populate bs from the
// first enqueued BlockConnected instead.
func TestElectrumNotificationHandlerSurvivesNoInitialTip(t *testing.T) {
	stub := newStubNetwork()
	// No blocks: stub.Tip() returns -1 so GetBestBlock would fail.
	stub.synced = true

	c, err := NewElectrumClient(testParams(), stub)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	if err := c.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		c.Stop()
		c.WaitForShutdown()
	})

	// Mark the client live (as the first rescan's handoff would) so the
	// tip-change below is dispatched. No blocks yet, so lastConnected is -1.
	c.connMtx.Lock()
	c.liveDelivery = true
	c.lastConnected = stub.Tip()
	c.connMtx.Unlock()

	// ClientConnected must be deliverable: the handler is alive.
	got := drain(t, c, 1, 2*time.Second)
	if _, ok := got[0].(ClientConnected); !ok {
		t.Fatalf("first ntfn = %T, want ClientConnected", got[0])
	}

	// Now feed the first BlockConnected via a tip change. BlockStamp
	// should subsequently return non-blocking with that height.
	stub.addBlock(t, time.Unix(1_700_000_000, 0))
	stub.pushConnected(t, 0)
	drain(t, c, 1, 2*time.Second) // BlockConnected

	bs, err := c.BlockStamp()
	if err != nil {
		t.Fatalf("BlockStamp: %v", err)
	}
	if bs.Height != 0 {
		t.Fatalf("BlockStamp.Height = %d, want 0", bs.Height)
	}
}

// TestElectrumRescanOnStoppedClient is the regression for M2: Rescan on a
// client whose Stop has already run should return an error rather than
// silently no-op.
func TestElectrumRescanOnStoppedClient(t *testing.T) {
	c, _ := makeClient(t, 1)
	c.Stop()
	c.WaitForShutdown()
	err := c.Rescan(nil, nil, nil)
	if err == nil {
		t.Fatal("expected error from Rescan on stopped client, got nil")
	}
}

// TestElectrumScripthashStatusRace exercises H1: concurrent scripthash
// status notifications and a Rescan that writes the same entry's
// lastHistory. Race-detector runs would have caught the original bug.
func TestElectrumScripthashStatusRace(t *testing.T) {
	c, stub := makeClient(t, 3)
	// makeClient already drained initial ClientConnected + BlockConnected.

	addr, sh := newSimnetAddr(t)
	// Pre-seed enough history that GetHistory/get_raw paths see real data.
	for i := range 6 {
		txid, rawHex := synthTxToAddr(t, addr)
		stub.history[sh] = append(stub.history[sh], electrum.HistoryEntry{
			Height: int32(1 + i%2), TxHash: txid,
		})
		stub.rawTxs[txid] = rawHex
	}
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}

	// Drive concurrent status notifications and Rescan calls so the
	// addrCache is read and written from multiple goroutines.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 50 {
			stub.scripthashCh <- &electrum.ScripthashStatus{
				Scripthash: sh, Status: "v" + string(rune('a'+i%26)),
			}
		}
	}()
	go func() {
		defer wg.Done()
		hash := stub.headers[0].BlockHash()
		for range 5 {
			if err := c.Rescan(&hash, []btcutil.Address{addr}, nil); err != nil {
				t.Errorf("Rescan: %v", err)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	wg.Wait()

	// Drain any leftover notifications so test cleanup doesn't deadlock
	// the notification handler. The exact count isn't important here;
	// we're testing for races, not message contents.
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case <-c.Notifications():
		case <-deadline:
			return
		}
	}
}

// TestElectrumSubscribeAddressConcurrentFailure is the regression for the
// review-flagged Medium bug: when the first caller's SubscribeScripthash RPC
// fails, concurrent waiters that observed the in-flight entry must NOT
// silently return nil (which would leave the wallet layer believing the
// address was subscribed). They must either retry and observe a real
// subscription, or surface the error.
func TestElectrumSubscribeAddressConcurrentFailure(t *testing.T) {
	c, stub := makeClient(t, 1)
	// makeClient already drained initial ClientConnected + BlockConnected.

	addr, sh := newSimnetAddr(t)

	// Gate the first SubscribeScripthash call so the second caller is
	// guaranteed to enqueue while the first is still in flight, then fail
	// it. Subsequent calls succeed normally.
	release := make(chan struct{})
	enqueued := make(chan struct{}, 1)
	stub.mu.Lock()
	stub.subscribeHook = func(n int, _ string) error {
		if n == 1 {
			// Tell the test the first call has entered; then
			// block until the test releases it.
			enqueued <- struct{}{}
			<-release
			return errors.New("injected subscribe failure")
		}
		return nil
	}
	stub.mu.Unlock()

	type result struct {
		who string
		err error
	}
	results := make(chan result, 2)

	go func() {
		err := c.NotifyReceived([]btcutil.Address{addr})
		results <- result{"A", err}
	}()

	// Wait until A is inside the SubscribeScripthash RPC so B's entry
	// will observe the in-flight ready channel rather than racing past
	// it.
	select {
	case <-enqueued:
	case <-time.After(2 * time.Second):
		t.Fatal("first subscribe never reached the server")
	}

	go func() {
		err := c.NotifyReceived([]btcutil.Address{addr})
		results <- result{"B", err}
	}()

	// Give B a moment to enter trySubscribeAddress and start waiting on
	// ready before we unblock A.
	time.Sleep(20 * time.Millisecond)
	close(release)

	// Both calls must complete; neither should leave the address
	// unsubscribed and report success.
	deadline := time.After(5 * time.Second)
	for range 2 {
		select {
		case r := <-results:
			if r.err != nil {
				// Surfacing the error is an acceptable outcome
				// (caller knows the address isn't subscribed).
				continue
			}
			// Success is only acceptable if the address is actually
			// subscribed in the cache after the call returned.
			c.addrCacheMtx.Lock()
			_, ok := c.addrCache[sh]
			c.addrCacheMtx.Unlock()
			if !ok {
				t.Fatalf("caller %s returned nil but address %s was not subscribed (the bug)", r.who, addr)
			}
		case <-deadline:
			t.Fatal("subscribe calls did not return")
		}
	}
}

func TestElectrumMapRPCErr(t *testing.T) {
	c, _ := makeClient(t, 1)
	cases := []struct {
		in   string
		want error
	}{
		{"electrum: code 1: \"transaction already in block chain\"", ErrTxAlreadyConfirmed},
		{"electrum: code 1: \"missing inputs\"", ErrMissingInputs},
		{"electrum: code 1: \"txn-mempool-conflict\"", ErrMempoolConflict},
		{"completely unrelated message", ErrUndefined},
	}
	for _, tc := range cases {
		got := c.MapRPCErr(errors.New(tc.in))
		if !errors.Is(got, tc.want) {
			t.Fatalf("MapRPCErr(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if err := c.MapRPCErr(nil); err != nil {
		t.Fatal("MapRPCErr(nil) should return nil")
	}
}

func TestElectrumRescanEmitsBlocksAndFilteredAndFinished(t *testing.T) {
	c, stub := makeClient(t, 5)
	// makeClient already drained initial ClientConnected + BlockConnected.

	addr, sh := newSimnetAddr(t)
	// Place a tx at height 2.
	txid, rawHex := synthTx(t)
	stub.history[sh] = []electrum.HistoryEntry{{Height: 2, TxHash: txid}}
	stub.rawTxs[txid] = rawHex

	startHash := stub.headers[0].BlockHash()
	// Rescan is async: it returns nil immediately and emits notifications
	// from a goroutine.
	if err := c.Rescan(&startHash, []btcutil.Address{addr}, nil); err != nil {
		t.Fatalf("Rescan: %v", err)
	}

	// Review2 #11: empty blocks no longer produce BlockConnected. The
	// only notifications from a 5-block walk with a single match at
	// height 2 are FilteredBlockConnected(2) + RescanFinished.
	got := drain(t, c, 2, 5*time.Second)

	wantTypes := []string{
		"chain.FilteredBlockConnected",
		"*chain.RescanFinished",
	}
	for i, n := range got {
		typ := typeName(n)
		if typ != wantTypes[i] {
			t.Errorf("ntfn[%d] = %s, want %s", i, typ, wantTypes[i])
		}
	}

	fbc := got[0].(FilteredBlockConnected)
	if fbc.Block.Height != 2 {
		t.Fatalf("FilteredBlockConnected.Block.Height = %d", fbc.Block.Height)
	}
	if len(fbc.RelevantTxs) != 1 {
		t.Fatalf("FilteredBlockConnected.RelevantTxs = %d, want 1", len(fbc.RelevantTxs))
	}

	rf := got[1].(*RescanFinished)
	if rf.Height != 4 {
		t.Fatalf("RescanFinished.Height = %d, want 4", rf.Height)
	}
}

// TestElectrumHistoryBelowAnchor covers history confirmed below the header
// store's start, which a checkpoint-anchored store cannot serve a header
// for. Such entries are pre-birthday by construction: the live path marks
// them seen without parking them, a sweep neither fails nor emits them, and
// a zero-hash rescan walks from the store's start rather than genesis.
func TestElectrumHistoryBelowAnchor(t *testing.T) {
	const start = 3
	seed := func(t *testing.T, stub *stubNetwork, n byte) (btcutil.Address, string) {
		t.Helper()
		addr, sh := newSimnetAddrN(t, n)
		below, belowHex := synthTxWithScript(t, []byte{0x51, n})
		above, aboveHex := synthTxWithScript(t, []byte{0x52, n})
		stub.history[sh] = []electrum.HistoryEntry{
			{Height: start - 2, TxHash: below},
			{Height: start + 1, TxHash: above},
		}
		stub.rawTxs[below] = belowHex
		stub.rawTxs[above] = aboveHex
		return addr, sh
	}

	t.Run("live path marks seen", func(t *testing.T) {
		c, stub := makeClientAt(t, 6, start)
		addr, sh := seed(t, stub, 0)
		if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
			t.Fatalf("NotifyReceived: %v", err)
		}
		stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
		ntfns := drain(t, c, 1, 2*time.Second)
		rt, ok := ntfns[0].(RelevantTx)
		if !ok || rt.Block == nil || rt.Block.Height != start+1 {
			t.Fatalf("ntfn = %T %+v, want RelevantTx at %d", ntfns[0], ntfns[0], start+1)
		}
		assertNoNtfn(t, c, 200*time.Millisecond)
		// The below-start entry joined the baseline rather than pending,
		// where it would otherwise wait for a header that never arrives.
		c.addrCacheMtx.Lock()
		pending := len(c.addrCache[sh].pending)
		c.addrCacheMtx.Unlock()
		if pending != 0 {
			t.Fatalf("%d entries pending, want none", pending)
		}
	})

	t.Run("sweep skips", func(t *testing.T) {
		c, stub := makeClientAt(t, 6, start)
		addr, sh := seed(t, stub, 1)
		// A server with history reports a non-empty status; the sweep's
		// re-subscribe commits the parked reply against it.
		stub.subs[sh] = statusFromHistory(stub.history[sh])
		type sweepResult struct {
			hits, failed []btcutil.Address
			err          error
		}
		done := make(chan sweepResult, 1)
		go func() {
			hits, failed, err := c.Sweep([]SweepEntry{{Addr: addr, FromHeight: 0}})
			done <- sweepResult{hits, failed, err}
		}()
		var res sweepResult
		select {
		case res = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Sweep did not return")
		}
		if res.err != nil {
			t.Fatalf("Sweep: %v", res.err)
		}
		if len(res.hits) != 1 || len(res.failed) != 0 {
			t.Fatalf("hits %v, failed %v; want one hit, none failed", res.hits, res.failed)
		}
		ntfns := drain(t, c, 1, 2*time.Second)
		fbc, ok := ntfns[0].(FilteredBlockConnected)
		if !ok || fbc.Block.Height != start+1 || len(fbc.RelevantTxs) != 1 {
			t.Fatalf("ntfn = %T %+v, want FilteredBlockConnected at %d with 1 tx",
				ntfns[0], ntfns[0], start+1)
		}
		assertNoNtfn(t, c, 200*time.Millisecond)
	})

	t.Run("GetBlockHash below the store", func(t *testing.T) {
		c, _ := makeClientAt(t, 6, start)
		if _, err := c.GetBlockHash(start - 1); !errors.Is(err, ErrBeforeAnchor) {
			t.Fatalf("GetBlockHash(%d) err = %v, want ErrBeforeAnchor", start-1, err)
		}
		if _, err := c.GetBlockHash(start); err != nil {
			t.Fatalf("GetBlockHash(%d): %v", start, err)
		}
	})

	t.Run("zero-hash rescan starts at the store", func(t *testing.T) {
		c, stub := makeClientAt(t, 6, start)
		addr, _ := seed(t, stub, 2)
		if err := c.Rescan(&chainhash.Hash{}, []btcutil.Address{addr}, nil); err != nil {
			t.Fatalf("Rescan: %v", err)
		}
		ntfns := drain(t, c, 2, 5*time.Second)
		fbc, ok := ntfns[0].(FilteredBlockConnected)
		if !ok || fbc.Block.Height != start+1 || len(fbc.RelevantTxs) != 1 {
			t.Fatalf("ntfn[0] = %T %+v, want FilteredBlockConnected at %d with 1 tx",
				ntfns[0], ntfns[0], start+1)
		}
		rf, ok := ntfns[1].(*RescanFinished)
		if !ok || rf.Height != 5 {
			t.Fatalf("ntfn[1] = %T %+v, want RescanFinished at 5", ntfns[1], ntfns[1])
		}
		if got := c.rescanFloor.Load(); got != start {
			t.Fatalf("rescanFloor = %d, want %d", got, start)
		}
	})
}

// ----------------------------------------------------------------------------
// helpers
// ----------------------------------------------------------------------------

func typeName(v any) string {
	switch v.(type) {
	case ClientConnected:
		return "chain.ClientConnected"
	case BlockConnected:
		return "chain.BlockConnected"
	case BlockDisconnected:
		return "chain.BlockDisconnected"
	case FilteredBlockConnected:
		return "chain.FilteredBlockConnected"
	case RelevantTx:
		return "chain.RelevantTx"
	case *RescanProgress:
		return "*chain.RescanProgress"
	case *RescanFinished:
		return "*chain.RescanFinished"
	}
	return "unknown"
}

// newSimnetAddr returns a synthetic P2PKH address on btcd's simnet params
// plus its electrum scripthash.
func newSimnetAddr(t *testing.T) (btcutil.Address, string) {
	t.Helper()
	return newSimnetAddrN(t, 0)
}

// newSimnetAddrN is newSimnetAddr with the pubkey hash varied by n, for tests
// that need several distinct addresses.
func newSimnetAddrN(t *testing.T, n byte) (btcutil.Address, string) {
	t.Helper()
	// 20-byte pubkey hash; the bytes don't matter for these tests.
	pkh := []byte{
		0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a,
		0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14 + n,
	}
	addr, err := btcutil.NewAddressPubKeyHash(pkh, &chaincfg.SimNetParams)
	if err != nil {
		t.Fatalf("NewAddressPubKeyHash: %v", err)
	}
	sh, err := addrScripthash(addr)
	if err != nil {
		t.Fatalf("addrScripthash: %v", err)
	}
	return addr, sh
}

func TestElectrumFilterBlocks(t *testing.T) {
	c, stub := makeClient(t, 6)

	addr, sh := newSimnetAddr(t)
	// The tx must actually pay to addr so the in-tree BlockFilterer
	// recognises it as "relevant" — FilterBlocks doesn't trust the
	// server's history blindly.
	txid, rawHex := synthTxToAddr(t, addr)
	stub.history[sh] = []electrum.HistoryEntry{{Height: 3, TxHash: txid}}
	stub.rawTxs[txid] = rawHex

	scopedIdx := waddrmgr.ScopedIndex{Scope: waddrmgr.KeyScope{Purpose: 84, Coin: 0}}
	req := &FilterBlocksRequest{
		ExternalAddrs: map[waddrmgr.ScopedIndex]btcutil.Address{scopedIdx: addr},
	}
	for h, hdr := range stub.headers {
		req.Blocks = append(req.Blocks, wtxmgr.BlockMeta{
			Block: wtxmgr.Block{Hash: hdr.BlockHash(), Height: int32(h)},
			Time:  hdr.Timestamp,
		})
	}

	resp, err := c.FilterBlocks(req)
	if err != nil {
		t.Fatalf("FilterBlocks: %v", err)
	}
	if resp == nil {
		t.Fatal("expected a response for a block with activity, got nil")
	}
	if resp.BlockMeta.Height != 3 {
		t.Fatalf("matched block height = %d, want 3", resp.BlockMeta.Height)
	}
	if len(resp.RelevantTxns) != 1 {
		t.Fatalf("RelevantTxns = %d, want 1", len(resp.RelevantTxns))
	}

	// And a miss case: no addresses, no hits.
	miss, err := c.FilterBlocks(&FilterBlocksRequest{
		Blocks:        req.Blocks,
		ExternalAddrs: map[waddrmgr.ScopedIndex]btcutil.Address{},
	})
	if err != nil {
		t.Fatalf("FilterBlocks miss: %v", err)
	}
	if miss != nil {
		t.Fatalf("expected nil response for empty addr list, got %+v", miss)
	}
}

// TestElectrumFilterBlocksSurfacesWatchedOutPointSpends is the regression
// for the Codex P1: a transaction that spends a wallet-owned outpoint but
// does not also pay one of the current lookahead addresses must still be
// fetched and surfaced by FilterBlocks. Pre-fix, the candidate scripthash
// set was built only from ExternalAddrs and InternalAddrs, so spend-only
// txs at watched outpoints went undiscovered and the wallet balance went
// stale.
func TestElectrumFilterBlocksSurfacesWatchedOutPointSpends(t *testing.T) {
	c, stub := makeClient(t, 6)

	owner, sh := newSimnetAddr(t)

	// Synthesize a tx that SPENDS a watched outpoint (an input whose
	// PreviousOutPoint maps to owner via WatchedOutPoints). The tx pays
	// to OP_TRUE — owner is NOT in the output set, so without the fix
	// this tx would not be on owner's scripthash watch path and the
	// spend would never reach BlockFilterer.FilterTx.
	prevHash := chainhash.Hash{31: 0xaa}
	watchedOutpoint := wire.OutPoint{Hash: prevHash, Index: 0}
	tx := wire.NewMsgTx(wire.TxVersion)
	tx.AddTxIn(&wire.TxIn{
		PreviousOutPoint: watchedOutpoint,
		SignatureScript:  []byte{0x51},
		Sequence:         wire.MaxTxInSequenceNum,
	})
	tx.AddTxOut(&wire.TxOut{Value: 1234, PkScript: []byte{0x51}}) // OP_TRUE
	var buf bytes.Buffer
	if err := tx.Serialize(&buf); err != nil {
		t.Fatalf("Serialize: %v", err)
	}
	rawHex := hex.EncodeToString(buf.Bytes())
	txid := tx.TxHash().String()

	// Electrumx returns history for owner's scripthash because the
	// spend's input references an output paying that scripthash —
	// scripthash histories cover both directions of address activity.
	stub.history[sh] = []electrum.HistoryEntry{{Height: 4, TxHash: txid}}
	stub.rawTxs[txid] = rawHex

	req := &FilterBlocksRequest{
		// Crucially, no lookahead addresses — the only signal that
		// this tx is relevant is the watched outpoint.
		ExternalAddrs: map[waddrmgr.ScopedIndex]btcutil.Address{},
		InternalAddrs: map[waddrmgr.ScopedIndex]btcutil.Address{},
		WatchedOutPoints: map[wire.OutPoint]btcutil.Address{
			watchedOutpoint: owner,
		},
	}
	for h, hdr := range stub.headers {
		req.Blocks = append(req.Blocks, wtxmgr.BlockMeta{
			Block: wtxmgr.Block{Hash: hdr.BlockHash(), Height: int32(h)},
			Time:  hdr.Timestamp,
		})
	}

	resp, err := c.FilterBlocks(req)
	if err != nil {
		t.Fatalf("FilterBlocks: %v", err)
	}
	if resp == nil {
		t.Fatal("expected a response: the spend-only tx should have been surfaced via WatchedOutPoints")
	}
	if resp.BlockMeta.Height != 4 {
		t.Fatalf("matched block height = %d, want 4", resp.BlockMeta.Height)
	}
	if len(resp.RelevantTxns) != 1 {
		t.Fatalf("RelevantTxns = %d, want 1", len(resp.RelevantTxns))
	}
	// Verify the relevant tx actually spends the watched outpoint —
	// otherwise we'd be passing for the wrong reason.
	got := resp.RelevantTxns[0]
	if len(got.TxIn) == 0 || got.TxIn[0].PreviousOutPoint != watchedOutpoint {
		t.Fatalf("relevant tx does not spend the watched outpoint; got input %+v",
			got.TxIn[0].PreviousOutPoint)
	}
}

// TestElectrumFilterBlocksSameBlockParentChild is the regression for review
// #2: when a wallet receives funds and re-spends them within the same block,
// the child tx is only recognized as relevant if its same-block parent was
// filtered first (so the parent's outpoint is in FoundOutPoints). electrumx
// history is not in block order, so FilterBlocks must topologically order the
// fetched txs. We deliberately feed the child ahead of the parent in history
// to exercise the ordering; without orderTxsByDependency the child's spend is
// missed and only one relevant tx is returned.
func TestElectrumFilterBlocksSameBlockParentChild(t *testing.T) {
	c, stub := makeClient(t, 6)

	addr, sh := newSimnetAddr(t)
	payScript, err := txscript.PayToAddrScript(addr)
	if err != nil {
		t.Fatalf("PayToAddrScript: %v", err)
	}

	// Parent pays our address (relevant via output) and creates outpoint 0.
	parent := wire.NewMsgTx(wire.TxVersion)
	parent.AddTxIn(&wire.TxIn{
		PreviousOutPoint: wire.OutPoint{Hash: chainhash.Hash{31: 0xc1}, Index: 0},
		SignatureScript:  []byte{0x51},
		Sequence:         wire.MaxTxInSequenceNum,
	})
	parent.AddTxOut(&wire.TxOut{Value: 5000, PkScript: payScript})
	parentTxid := parent.TxHash().String()

	// Child spends the parent's output 0 and pays OP_TRUE (not our address),
	// so the ONLY thing making it relevant is the same-block spend.
	child := wire.NewMsgTx(wire.TxVersion)
	child.AddTxIn(&wire.TxIn{
		PreviousOutPoint: wire.OutPoint{Hash: parent.TxHash(), Index: 0},
		SignatureScript:  []byte{0x51},
		Sequence:         wire.MaxTxInSequenceNum,
	})
	child.AddTxOut(&wire.TxOut{Value: 4000, PkScript: []byte{0x51}})
	childTxid := child.TxHash().String()

	serialize := func(tx *wire.MsgTx) string {
		var buf bytes.Buffer
		if err := tx.Serialize(&buf); err != nil {
			t.Fatalf("Serialize: %v", err)
		}
		return hex.EncodeToString(buf.Bytes())
	}
	stub.rawTxs[parentTxid] = serialize(parent)
	stub.rawTxs[childTxid] = serialize(child)

	// Both appear in our scripthash history at the same height. Child is
	// listed FIRST to force the out-of-order case.
	stub.history[sh] = []electrum.HistoryEntry{
		{Height: 3, TxHash: childTxid},
		{Height: 3, TxHash: parentTxid},
	}

	scopedIdx := waddrmgr.ScopedIndex{Scope: waddrmgr.KeyScope{Purpose: 84, Coin: 0}}
	req := &FilterBlocksRequest{
		ExternalAddrs: map[waddrmgr.ScopedIndex]btcutil.Address{scopedIdx: addr},
	}
	for h, hdr := range stub.headers {
		req.Blocks = append(req.Blocks, wtxmgr.BlockMeta{
			Block: wtxmgr.Block{Hash: hdr.BlockHash(), Height: int32(h)},
			Time:  hdr.Timestamp,
		})
	}

	resp, err := c.FilterBlocks(req)
	if err != nil {
		t.Fatalf("FilterBlocks: %v", err)
	}
	if resp == nil {
		t.Fatal("expected a response for the block with activity")
	}
	// Both parent (pays us) and child (spends our same-block output) must be
	// surfaced. Pre-fix, the child filtered first sees an empty
	// FoundOutPoints and is dropped, yielding only the parent.
	if len(resp.RelevantTxns) != 2 {
		t.Fatalf("RelevantTxns = %d, want 2 (parent + same-block child)", len(resp.RelevantTxns))
	}
	// Assert the CHILD specifically is present — that's the spend that gets
	// missed without the topological ordering. Checking only the count could
	// pass for the wrong reason if a future refactor changed which tx survives.
	var sawChild bool
	for _, rt := range resp.RelevantTxns {
		if rt.TxHash().String() == childTxid {
			sawChild = true
		}
	}
	if !sawChild {
		t.Fatal("same-block child spend not surfaced in RelevantTxns")
	}
	// And the parent's outpoint must be recorded as found/spent.
	parentOutpoint := wire.OutPoint{Hash: parent.TxHash(), Index: 0}
	if _, ok := resp.FoundOutPoints[parentOutpoint]; !ok {
		t.Fatal("parent outpoint not in FoundOutPoints")
	}
}

// synthTxNonce makes each synthTx return a distinct transaction so successive
// calls in the same test (or shared fixtures) don't produce colliding txids.
var synthTxNonce atomic.Uint32

// synthTx returns a minimally-valid wire tx, its txid hex, and its raw hex
// serialization. The tx pays to OP_TRUE; use synthTxToAddr when the caller
// needs the output to belong to a specific address.
func synthTx(t *testing.T) (txid, rawHex string) {
	t.Helper()
	script, err := txscript.NewScriptBuilder().AddOp(txscript.OP_TRUE).Script()
	if err != nil {
		t.Fatalf("scriptBuilder: %v", err)
	}
	return synthTxWithScript(t, script)
}

// synthTxToAddr returns a minimally-valid wire tx that pays its single output
// to addr, plus the txid and hex serialization. Use this when the test needs
// the tx to be filterable as "relevant" to addr.
func synthTxToAddr(t *testing.T, addr btcutil.Address) (txid, rawHex string) {
	t.Helper()
	script, err := txscript.PayToAddrScript(addr)
	if err != nil {
		t.Fatalf("PayToAddrScript: %v", err)
	}
	return synthTxWithScript(t, script)
}

func synthTxWithScript(t *testing.T, pkScript []byte) (txid, rawHex string) {
	t.Helper()
	nonce := synthTxNonce.Add(1)
	tx := wire.NewMsgTx(wire.TxVersion)
	tx.AddTxIn(&wire.TxIn{
		PreviousOutPoint: wire.OutPoint{Hash: chainhash.Hash{31: byte(nonce)}, Index: 0},
		SignatureScript:  []byte{0x51},
		Sequence:         wire.MaxTxInSequenceNum,
	})
	tx.AddTxOut(&wire.TxOut{Value: 1000 + int64(nonce), PkScript: pkScript})
	var buf bytes.Buffer
	if err := tx.Serialize(&buf); err != nil {
		t.Fatalf("Serialize: %v", err)
	}
	return tx.TxHash().String(), hex.EncodeToString(buf.Bytes())
}

// TestVerifyInclusionRejectsFabrication covers rotation plan R7: a proof that
// does not fold to the validated local header's merkle root is refused, so a
// server cannot inject a confirmed transaction that was never mined.
func TestVerifyInclusionRejectsFabrication(t *testing.T) {
	stub := newStubNetwork()
	// Two real headers; height 1 carries a known merkle root.
	genesis := &wire.BlockHeader{}
	realRoot := chainhash.DoubleHashH([]byte("real-block"))
	blk1 := &wire.BlockHeader{PrevBlock: genesis.BlockHash(), MerkleRoot: realRoot}
	stub.headers = []*wire.BlockHeader{genesis, blk1}
	stub.hashIdx = map[chainhash.Hash]int32{
		genesis.BlockHash(): 0, blk1.BlockHash(): 1,
	}

	stub.synced = true
	c, err := NewElectrumClient(testParams(), stub)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	if err := c.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(c.Stop)

	// A tx whose (empty-branch) proof folds to txid != realRoot must be
	// refused. lyingMerkle returns an empty branch for any txid, so the
	// fold yields the txid, which cannot equal realRoot.
	stub.lyingMerkle = true
	fake := chainhash.DoubleHashH([]byte("never-mined")).String()
	if err := c.verifyInclusion(fake, 1); err == nil {
		t.Fatal("fabricated transaction accepted")
	}

	// The honest single-tx case: set the header root to the txid so the
	// empty-branch proof folds cleanly.
	honest := chainhash.DoubleHashH([]byte("mined")).String()
	h, _ := chainhash.NewHashFromStr(honest)
	blk1.MerkleRoot = *h
	if err := c.verifyInclusion(honest, 1); err != nil {
		t.Fatalf("honest inclusion rejected: %v", err)
	}
}

// TestBuildRelevantTxBindsTxid covers SEC-1: a server that returns raw bytes
// whose hash differs from the requested (merkle-proven) txid is refused, so
// the merkle authentication cannot be bypassed at the fetch hop.
func TestBuildRelevantTxBindsTxid(t *testing.T) {
	stub := newStubNetwork()
	stub.synced = true
	c, err := NewElectrumClient(testParams(), stub)
	if err != nil {
		t.Fatalf("NewElectrumClient: %v", err)
	}
	if err := c.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(c.Stop)

	// A real transaction the stub will serve.
	realTx := wire.NewMsgTx(2)
	realTx.AddTxIn(wire.NewTxIn(&wire.OutPoint{Index: 3}, nil, nil))
	realTx.AddTxOut(wire.NewTxOut(1e8, []byte{0x51}))
	var buf bytes.Buffer
	if err := realTx.Serialize(&buf); err != nil {
		t.Fatal(err)
	}
	realHex := hex.EncodeToString(buf.Bytes())

	// The server answers get_raw for the WRONG txid with realTx's bytes.
	wanted := chainhash.DoubleHashH([]byte("some-other-txid")).String()
	stub.mu.Lock()
	stub.rawTxs[wanted] = realHex
	stub.mu.Unlock()

	if _, err := c.buildRelevantTx(electrum.HistoryEntry{TxHash: wanted, Height: 1}); err == nil {
		t.Fatal("accepted raw bytes whose hash differs from the requested txid")
	}

	// Sanity: the correct txid for those bytes is accepted.
	stub.mu.Lock()
	stub.rawTxs[realTx.TxHash().String()] = realHex
	stub.mu.Unlock()
	if _, err := c.buildRelevantTx(electrum.HistoryEntry{
		TxHash: realTx.TxHash().String(), Height: 1,
	}); err != nil {
		t.Fatalf("rejected the correct bytes: %v", err)
	}
}

// TestElectrumReorgReconfirmsTxs: a transaction confirmed in a block that is
// reorged out and re-mined in the replacement block at the same height must
// be re-emitted with the new block. The wallet unconfirms everything from the
// fork height on BlockDisconnected, and nothing else would re-confirm it: the
// server's scripthash status hashes txid:height pairs, which are unchanged,
// so no notification arrives — and the seen baseline would suppress the entry
// if one did.
func TestElectrumReorgReconfirmsTxs(t *testing.T) {
	c, stub := makeClient(t, 6) // heights 0..5
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 4, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
	first, ok := drain(t, c, 1, 2*time.Second)[0].(RelevantTx)
	if !ok || first.Block == nil || first.Block.Height != 4 {
		t.Fatalf("initial ntfn = %#v, want RelevantTx at height 4", first)
	}
	oldHash4 := first.Block.Hash
	oldHash5 := stub.HeaderByHeight(5).BlockHash()

	// Reorg: blocks 4 and 5 are replaced, and the tx is re-mined in the
	// new block 4 (the history is unchanged).
	stub.rewindTo(t, 3)
	stub.addBlock(t, time.Unix(1_700_002_000, 0)) // new 4
	stub.addBlock(t, time.Unix(1_700_002_060, 0)) // new 5
	stub.tipCh <- &electrum.TipChange{
		Disconnected: []electrum.DisconnectedBlock{
			{Hash: oldHash5, Height: 5, Time: 1_700_000_300},
			{Hash: oldHash4, Height: 4, Time: 1_700_000_240},
		},
	}

	got := drain(t, c, 5, 2*time.Second)
	for i, want := range []int32{5, 4} {
		if bd, ok := got[i].(BlockDisconnected); !ok || bd.Height != want {
			t.Fatalf("got[%d] = %#v, want BlockDisconnected %d", i, got[i], want)
		}
	}
	for i, want := range []int32{4, 5} {
		if bc, ok := got[2+i].(BlockConnected); !ok || bc.Height != want {
			t.Fatalf("got[%d] = %#v, want BlockConnected %d", 2+i, got[2+i], want)
		}
	}
	rt, ok := got[4].(RelevantTx)
	if !ok {
		t.Fatalf("got[4] = %T, want the re-confirmed RelevantTx", got[4])
	}
	newHdr := stub.HeaderByHeight(4)
	if rt.Block == nil || rt.Block.Height != 4 || rt.Block.Hash != newHdr.BlockHash() {
		t.Fatalf("re-emitted RelevantTx.Block = %+v, want the new block at 4 (%s)",
			rt.Block, newHdr.BlockHash())
	}
	if rt.Block.Hash == oldHash4 {
		t.Fatal("re-emitted RelevantTx bound to the orphaned block")
	}

	// The refreshed baseline suppresses a duplicate on the next status diff.
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed again"}
	assertNoNtfn(t, c, 300*time.Millisecond)
}

// TestElectrumReorgUnconfirmsDroppedTx: a transaction whose block is reorged
// out and which returns to the mempool is re-emitted unconfirmed.
func TestElectrumReorgUnconfirmsDroppedTx(t *testing.T) {
	c, stub := makeClient(t, 6)
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 5, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
	first, ok := drain(t, c, 1, 2*time.Second)[0].(RelevantTx)
	if !ok || first.Block == nil || first.Block.Height != 5 {
		t.Fatalf("initial ntfn = %#v, want RelevantTx at height 5", first)
	}
	oldHash5 := first.Block.Hash

	// The replacement block 5 does not carry the tx; it is back in the
	// mempool.
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 0, TxHash: txid}}
	stub.mu.Unlock()
	stub.rewindTo(t, 4)
	stub.addBlock(t, time.Unix(1_700_002_000, 0)) // new 5
	stub.tipCh <- &electrum.TipChange{
		Disconnected: []electrum.DisconnectedBlock{{Hash: oldHash5, Height: 5, Time: 1_700_000_300}},
	}

	got := drain(t, c, 3, 2*time.Second)
	if bd, ok := got[0].(BlockDisconnected); !ok || bd.Height != 5 {
		t.Fatalf("got[0] = %#v, want BlockDisconnected 5", got[0])
	}
	if bc, ok := got[1].(BlockConnected); !ok || bc.Height != 5 {
		t.Fatalf("got[1] = %#v, want BlockConnected 5", got[1])
	}
	rt, ok := got[2].(RelevantTx)
	if !ok || rt.Block != nil || rt.TxRecord == nil || rt.TxRecord.Hash.String() != txid {
		t.Fatalf("got[2] = %#v, want the tx re-emitted unconfirmed", got[2])
	}
}

// TestElectrumTwoSwapInvalidation: a tip change from a catch-up that swapped
// branches twice lists the first swap's disconnects (down to the deep fork)
// before the second's (down to a shallower fork). A transaction confirmed
// between the two fork heights was orphaned by the first swap, so it must be
// invalidated and refreshed, although the last disconnect lies above it.
func TestElectrumTwoSwapInvalidation(t *testing.T) {
	c, stub := makeClient(t, 15) // heights 0..14
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 8, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
	if rt, ok := drain(t, c, 1, 2*time.Second)[0].(RelevantTx); !ok || rt.Block == nil || rt.Block.Height != 8 {
		t.Fatal("tx not confirmed at height 8")
	}

	// The first swap replaced 5-14 (fork 4); the second replaced the
	// intermediate branch's 12-14 (fork 11). On the final chain the tx is
	// back in the mempool.
	var disc []electrum.DisconnectedBlock
	for h := int32(14); h >= 5; h-- {
		disc = append(disc, electrum.DisconnectedBlock{
			Hash: stub.HeaderByHeight(h).BlockHash(), Height: h, Time: 1_700_000_000})
	}
	for h := int32(14); h >= 12; h-- {
		disc = append(disc, electrum.DisconnectedBlock{
			Hash: chainhash.Hash{byte(h), 0xb}, Height: h, Time: 1_700_000_000})
	}
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 0, TxHash: txid}}
	stub.mu.Unlock()
	stub.rewindTo(t, 4)
	for i := range 10 {
		stub.addBlock(t, time.Unix(int64(1_700_005_000+i*60), 0))
	}
	stub.tipCh <- &electrum.TipChange{Disconnected: disc}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case n := <-c.Notifications():
			if rt, ok := n.(RelevantTx); ok && rt.TxRecord != nil && rt.TxRecord.Hash.String() == txid {
				if rt.Block != nil {
					t.Fatalf("tx re-emitted confirmed at %d, want unconfirmed", rt.Block.Height)
				}
				return
			}
		case <-deadline:
			t.Fatal("tx orphaned between the two fork heights was never refreshed")
		}
	}
}

// TestElectrumReorgOvertakesStatusFetch: a reorg that lands while the status
// processor is between its baseline read and its history fetch must not let
// the processor commit a baseline built against the replaced headers. The
// processor was holding the entry's lock across the fetch, so the reorg
// invalidation could not touch the entry, and its post-fork commit then
// suppressed the re-mined transaction forever.
func TestElectrumReorgOvertakesStatusFetch(t *testing.T) {
	c, stub := makeClient(t, 6) // heights 0..5
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 4, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	oldHash4 := stub.HeaderByHeight(4).BlockHash()
	oldHash5 := stub.HeaderByHeight(5).BlockHash()

	// On the processor's first fetch, reorg blocks 4 and 5 (the tx is
	// re-mined in the new 4) and wait until the client has registered the
	// reorg before letting the fetch proceed.
	var once sync.Once
	stub.mu.Lock()
	stub.historyHook = func(string) {
		once.Do(func() {
			stub.rewindTo(t, 3)
			stub.addBlock(t, time.Unix(1_700_002_000, 0)) // new 4
			stub.addBlock(t, time.Unix(1_700_002_060, 0)) // new 5
			stub.tipCh <- &electrum.TipChange{
				Disconnected: []electrum.DisconnectedBlock{
					{Hash: oldHash5, Height: 5, Time: 1_700_000_300},
					{Hash: oldHash4, Height: 4, Time: 1_700_000_240},
				},
			}
			deadline := time.After(2 * time.Second)
			for c.reorgGen.Load() == 0 {
				select {
				case <-deadline:
					t.Error("reorg not registered")
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		})
	}
	stub.mu.Unlock()
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}

	// Two disconnects, two connects, then the tx — bound to the NEW block
	// 4. The overtaken pass may emit it a second time; both must be bound
	// to the new block.
	got := drain(t, c, 5, 3*time.Second)
	newHash4 := stub.HeaderByHeight(4).BlockHash()
	var relevant int
	for i, n := range got {
		switch v := n.(type) {
		case BlockDisconnected, BlockConnected:
			if i >= 4 {
				t.Fatalf("got[%d] = %T, want RelevantTx", i, n)
			}
		case RelevantTx:
			relevant++
			if v.Block == nil || v.Block.Height != 4 || v.Block.Hash != newHash4 {
				t.Fatalf("got[%d] RelevantTx.Block = %+v, want the new block 4 (%s)",
					i, v.Block, newHash4)
			}
		default:
			t.Fatalf("got[%d] = %T", i, n)
		}
	}
	if relevant != 1 {
		t.Fatalf("%d RelevantTx among the first 5 notifications, want 1", relevant)
	}

	// The committed baseline must carry the tx at height 4 so the next
	// status diff does not re-emit it, and must not have lost it.
	waitFor := time.After(2 * time.Second)
	for {
		c.addrCacheMtx.Lock()
		entry := c.addrCache[sh]
		seen := entry != nil && alreadySeen(entry.lastHistory, txid, 4) && entry.lastStatus != ""
		c.addrCacheMtx.Unlock()
		if seen {
			break
		}
		select {
		case <-waitFor:
			t.Fatal("baseline never settled with the tx at height 4")
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Drain any duplicate emission from the re-fetch, then confirm a new
	// status with unchanged history emits nothing.
	for {
		select {
		case n := <-c.Notifications():
			if _, ok := n.(RelevantTx); !ok {
				t.Fatalf("unexpected %T after settle", n)
			}
			continue
		case <-time.After(200 * time.Millisecond):
		}
		break
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed again"}
	assertNoNtfn(t, c, 300*time.Millisecond)
}

// TestElectrumFailedEmitRetried: a history entry whose emission fails (the
// raw-tx fetch errors) is parked for retry on the next tip change instead of
// being dropped until the server's status next changes — which, for a
// transient failure during a rotation, could be never.
func TestElectrumFailedEmitRetried(t *testing.T) {
	c, stub := makeClient(t, 4) // heights 0..3
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 2, TxHash: txid}}
	// No raw tx registered: the fetch fails.
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
	assertNoNtfn(t, c, 300*time.Millisecond)

	// The server recovers; the next tip change flushes the parked entry.
	stub.mu.Lock()
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	stub.addBlock(t, time.Unix(1_700_001_000, 0)) // 4
	stub.pushConnected(t, 4)
	got := drain(t, c, 2, 2*time.Second)
	if bc, ok := got[0].(BlockConnected); !ok || bc.Height != 4 {
		t.Fatalf("got[0] = %#v, want BlockConnected 4", got[0])
	}
	rt, ok := got[1].(RelevantTx)
	if !ok || rt.Block == nil || rt.Block.Height != 2 {
		t.Fatalf("got[1] = %#v, want the retried RelevantTx at height 2", got[1])
	}
}

// TestElectrumReorgRefreshDoesNotBlockTips: the reorg refresh fetches history
// for every affected scripthash. It runs on the scripthash processor, so a
// slow fan-out must not delay the tip-change loop's delivery of the next
// connected block.
func TestElectrumReorgRefreshDoesNotBlockTips(t *testing.T) {
	c, stub := makeClient(t, 6) // heights 0..5
	const n = 3
	var addrs []btcutil.Address
	var shs []string
	stub.mu.Lock()
	for i := range n {
		addr, sh := newSimnetAddrN(t, byte(i))
		txid, rawHex := synthTxToAddr(t, addr) // distinct per address
		stub.history[sh] = []electrum.HistoryEntry{{Height: 4, TxHash: txid}}
		stub.rawTxs[txid] = rawHex
		addrs = append(addrs, addr)
		shs = append(shs, sh)
	}
	stub.mu.Unlock()
	if err := c.NotifyReceived(addrs); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	for _, sh := range shs {
		stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
	}
	for _, ntfn := range drain(t, c, n, 2*time.Second) {
		if rt, ok := ntfn.(RelevantTx); !ok || rt.Block == nil || rt.Block.Height != 4 {
			t.Fatalf("initial ntfn = %#v, want RelevantTx at height 4", ntfn)
		}
	}
	oldHash4 := stub.HeaderByHeight(4).BlockHash()
	oldHash5 := stub.HeaderByHeight(5).BlockHash()

	// Every refresh fetch parks on the gate.
	gate := make(chan struct{})
	stub.mu.Lock()
	stub.historyHook = func(string) {
		select {
		case <-gate:
		case <-time.After(5 * time.Second):
			t.Error("refresh fetch never released")
		}
	}
	stub.mu.Unlock()

	// Reorg: blocks 4 and 5 are replaced; the txs are re-mined in the new 4.
	stub.rewindTo(t, 3)
	stub.addBlock(t, time.Unix(1_700_002_000, 0)) // new 4
	stub.addBlock(t, time.Unix(1_700_002_060, 0)) // new 5
	stub.tipCh <- &electrum.TipChange{
		Disconnected: []electrum.DisconnectedBlock{
			{Hash: oldHash5, Height: 5, Time: 1_700_000_300},
			{Hash: oldHash4, Height: 4, Time: 1_700_000_240},
		},
	}
	got := drain(t, c, 4, 2*time.Second)
	for i, want := range []int32{5, 4} {
		if bd, ok := got[i].(BlockDisconnected); !ok || bd.Height != want {
			t.Fatalf("got[%d] = %#v, want BlockDisconnected %d", i, got[i], want)
		}
	}
	for i, want := range []int32{4, 5} {
		if bc, ok := got[2+i].(BlockConnected); !ok || bc.Height != want {
			t.Fatalf("got[%d] = %#v, want BlockConnected %d", 2+i, got[2+i], want)
		}
	}

	// With the refresh parked, the next block must still arrive.
	stub.addBlock(t, time.Unix(1_700_002_120, 0)) // 6
	stub.pushConnected(t, 6)
	if bc, ok := drain(t, c, 1, time.Second)[0].(BlockConnected); !ok || bc.Height != 6 {
		t.Fatal("BlockConnected 6 not delivered while the reorg refresh was parked")
	}

	close(gate)
	newHash4 := stub.HeaderByHeight(4).BlockHash()
	for _, ntfn := range drain(t, c, n, 2*time.Second) {
		rt, ok := ntfn.(RelevantTx)
		if !ok || rt.Block == nil || rt.Block.Hash != newHash4 {
			t.Fatalf("post-reorg ntfn = %#v, want RelevantTx in the new block 4", ntfn)
		}
	}
	waitFor := time.After(2 * time.Second)
	for {
		c.reorgMtx.Lock()
		queued := len(c.reorged)
		c.reorgMtx.Unlock()
		if queued == 0 {
			break
		}
		select {
		case <-waitFor:
			t.Fatalf("%d scripthashes still queued for refresh", queued)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestElectrumReorgOvertakesRefresh: a reorg that lands while the reorg
// refresh is fetching a scripthash's history must not let the refresh commit
// a baseline built against the replaced headers, and must leave the
// scripthash queued so the settled chain is what gets refreshed.
func TestElectrumReorgOvertakesRefresh(t *testing.T) {
	c, stub := makeClient(t, 6) // heights 0..5
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	stub.mu.Lock()
	stub.history[sh] = []electrum.HistoryEntry{{Height: 4, TxHash: txid}}
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed"}
	if rt, ok := drain(t, c, 1, 2*time.Second)[0].(RelevantTx); !ok || rt.Block == nil || rt.Block.Height != 4 {
		t.Fatal("initial RelevantTx at height 4 not delivered")
	}

	reorg := func(seed int64) []electrum.DisconnectedBlock {
		t.Helper()
		old4, old5 := stub.HeaderByHeight(4), stub.HeaderByHeight(5)
		stub.rewindTo(t, 3)
		stub.addBlock(t, time.Unix(seed, 0))
		stub.addBlock(t, time.Unix(seed+60, 0))
		return []electrum.DisconnectedBlock{
			{Hash: old5.BlockHash(), Height: 5, Time: old5.Timestamp.Unix()},
			{Hash: old4.BlockHash(), Height: 4, Time: old4.Timestamp.Unix()},
		}
	}

	// The refresh's fetch is where the second reorg lands; the hook holds
	// the fetch until the client has registered it.
	var once sync.Once
	stub.mu.Lock()
	stub.historyHook = func(string) {
		once.Do(func() {
			disconnected := reorg(1_700_003_000)
			stub.tipCh <- &electrum.TipChange{Disconnected: disconnected}
			deadline := time.After(2 * time.Second)
			for c.reorgGen.Load() < 2 {
				select {
				case <-deadline:
					t.Error("second reorg not registered")
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		})
	}
	stub.mu.Unlock()
	stub.tipCh <- &electrum.TipChange{Disconnected: reorg(1_700_002_000)}

	// Two reorgs' worth of disconnects and connects, then the tx bound to
	// the FINAL block 4. The overtaken refresh may emit it once more; every
	// emission must be bound to that block.
	got := drain(t, c, 9, 3*time.Second)
	finalHash4 := stub.HeaderByHeight(4).BlockHash()
	var relevant int
	for i, ntfn := range got {
		switch v := ntfn.(type) {
		case BlockDisconnected, BlockConnected:
			if i >= 8 {
				t.Fatalf("got[%d] = %T, want RelevantTx", i, ntfn)
			}
		case RelevantTx:
			relevant++
			if v.Block == nil || v.Block.Height != 4 || v.Block.Hash != finalHash4 {
				t.Fatalf("got[%d] RelevantTx.Block = %+v, want the final block 4 (%s)",
					i, v.Block, finalHash4)
			}
		default:
			t.Fatalf("got[%d] = %T", i, ntfn)
		}
	}
	if relevant != 1 {
		t.Fatalf("%d RelevantTx among the first 9 notifications, want 1", relevant)
	}

	// The queue drains once the settled chain has been refreshed, with the
	// tx at height 4 in the baseline.
	waitFor := time.After(2 * time.Second)
	for {
		c.reorgMtx.Lock()
		queued := len(c.reorged)
		c.reorgMtx.Unlock()
		c.addrCacheMtx.Lock()
		entry := c.addrCache[sh]
		seen := entry != nil && alreadySeen(entry.lastHistory, txid, 4) && entry.lastStatus != ""
		c.addrCacheMtx.Unlock()
		if queued == 0 && seen {
			break
		}
		select {
		case <-waitFor:
			t.Fatalf("refresh never settled: queued=%d seen=%v", queued, seen)
		case <-time.After(10 * time.Millisecond):
		}
	}
	for {
		select {
		case n := <-c.Notifications():
			if rt, ok := n.(RelevantTx); !ok || rt.Block == nil || rt.Block.Hash != finalHash4 {
				t.Fatalf("unexpected %#v after settle", n)
			}
			continue
		case <-time.After(200 * time.Millisecond):
		}
		break
	}
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: "changed again"}
	assertNoNtfn(t, c, 300*time.Millisecond)
}

// TestHistoryBelow pins the trim used by reorg invalidation: confirmed
// entries below the fork survive, mempool entries (0 and -1) survive any
// positive fork, and a fork at or below zero, the conservative "everything"
// invalidation, keeps nothing.
func TestHistoryBelow(t *testing.T) {
	entries := []electrum.HistoryEntry{
		{TxHash: "a", Height: -1},
		{TxHash: "b", Height: 0},
		{TxHash: "c", Height: 1},
		{TxHash: "d", Height: 5},
	}
	tests := []struct {
		height int32
		want   []string
	}{
		{height: 5, want: []string{"a", "b", "c"}},
		{height: 1, want: []string{"a", "b"}},
		{height: 0, want: nil},
		{height: -1, want: nil},
	}
	for _, tt := range tests {
		var got []string
		for _, e := range historyBelow(entries, tt.height) {
			got = append(got, e.TxHash)
		}
		if fmt.Sprint(got) != fmt.Sprint(tt.want) {
			t.Errorf("historyBelow(_, %d) = %v, want %v", tt.height, got, tt.want)
		}
	}
	if kept := historyBelow(entries, 5); len(kept) > 0 && &kept[0] == &entries[0] {
		t.Error("historyBelow aliases its input")
	}
}

// TestElectrumReorgRetrySkipsProbe: a status handler that served its first
// attempt from a parked discovery probe, and was then overtaken by a reorg,
// must fetch from the server on the retry. The probe is not consumed by
// reuse, and its status still matches the server-reported one, so without
// the guard the retry would commit the same parked reply again.
func TestElectrumReorgRetrySkipsProbe(t *testing.T) {
	c, stub := makeClient(t, 6) // heights 0..5
	addr, sh := newSimnetAddr(t)
	txid, rawHex := synthTx(t)
	hist := []electrum.HistoryEntry{{Height: 4, TxHash: txid}}
	stub.mu.Lock()
	stub.history[sh] = hist
	stub.rawTxs[txid] = rawHex
	stub.mu.Unlock()
	if err := c.NotifyReceived([]btcutil.Address{addr}); err != nil {
		t.Fatalf("NotifyReceived: %v", err)
	}
	status := statusFromHistory(hist)
	c.probeMtx.Lock()
	c.probeCache[sh] = &probeHistory{status: status, hist: hist}
	c.probeMtx.Unlock()
	oldHash4 := stub.HeaderByHeight(4).BlockHash()
	oldHash5 := stub.HeaderByHeight(5).BlockHash()

	// The probe-served attempt reaches the server only for the raw tx;
	// the reorg lands there, and the tx is re-mined in the new block 4.
	var once sync.Once
	stub.mu.Lock()
	stub.rawTxHook = func(string) {
		once.Do(func() {
			stub.rewindTo(t, 3)
			stub.addBlock(t, time.Unix(1_700_002_000, 0)) // new 4
			stub.addBlock(t, time.Unix(1_700_002_060, 0)) // new 5
			stub.tipCh <- &electrum.TipChange{
				Disconnected: []electrum.DisconnectedBlock{
					{Hash: oldHash5, Height: 5, Time: 1_700_000_300},
					{Hash: oldHash4, Height: 4, Time: 1_700_000_240},
				},
			}
			deadline := time.After(2 * time.Second)
			for c.reorgGen.Load() == 0 {
				select {
				case <-deadline:
					t.Error("reorg not registered")
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		})
	}
	stub.mu.Unlock()
	stub.scripthashCh <- &electrum.ScripthashStatus{Scripthash: sh, Status: status}

	waitFor := time.After(3 * time.Second)
	for {
		c.addrCacheMtx.Lock()
		entry := c.addrCache[sh]
		seen := entry != nil && alreadySeen(entry.lastHistory, txid, 4) && entry.lastStatus != ""
		c.addrCacheMtx.Unlock()
		if seen {
			break
		}
		select {
		case <-waitFor:
			t.Fatal("baseline never settled with the tx at height 4")
		case <-time.After(10 * time.Millisecond):
		}
	}
	stub.mu.Lock()
	fetched := stub.historyN
	stub.mu.Unlock()
	if fetched == 0 {
		t.Fatal("retry after the reorg reused the parked probe instead of fetching")
	}
	newHash4 := stub.HeaderByHeight(4).BlockHash()
	// The overtaken attempt resolved its header before the reorg, so its
	// emission may carry the orphaned block (the disconnects that follow
	// unconfirm it); the retry's emission must carry the new one.
	timeout := time.After(2 * time.Second)
	for {
		select {
		case ntfn := <-c.Notifications():
			if rt, ok := ntfn.(RelevantTx); ok && rt.Block != nil && rt.Block.Hash == newHash4 {
				return
			}
		case <-timeout:
			t.Fatal("no RelevantTx bound to the new block 4")
		}
	}
}
