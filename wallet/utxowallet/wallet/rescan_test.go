package wallet

import (
	"errors"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/utxowallet/chain"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"
)

// rescanCall is one Rescan call held by scriptedRescanClient until the test
// sends its result on release.
type rescanCall struct {
	addrs   []btcutil.Address
	release chan error
}

// scriptedRescanClient is a chain client whose Rescan calls are handed to the
// test, which decides each result. It reports the backend name backEnd and
// serves a chain holding only the genesis block, as current, with its
// notifications on ntfns. Each NotifyBlocks call is signaled on
// notifyBlocks.
type scriptedRescanClient struct {
	*mockChainClient
	calls        chan rescanCall
	backEnd      string
	genesis      chainhash.Hash
	genesisHdr   wire.BlockHeader
	ntfns        chan any
	notifyBlocks chan struct{}
}

func newScriptedRescanClient(w *Wallet, backEnd string) *scriptedRescanClient {
	params := w.chainParams.BTCDParams()
	return &scriptedRescanClient{
		mockChainClient: &mockChainClient{},
		calls:           make(chan rescanCall),
		backEnd:         backEnd,
		genesis:         *params.GenesisHash,
		genesisHdr:      params.GenesisBlock.Header,
		ntfns:           make(chan any, 16),
		notifyBlocks:    make(chan struct{}, 16),
	}
}

func (c *scriptedRescanClient) BackEnd() string { return c.backEnd }

func (c *scriptedRescanClient) IsCurrent() bool { return true }

func (c *scriptedRescanClient) GetBestBlock() (*chainhash.Hash, int32, error) {
	h := c.genesis
	return &h, 0, nil
}

func (c *scriptedRescanClient) GetBlockHash(height int64) (*chainhash.Hash, error) {
	if height != 0 {
		return nil, errors.New("no such block")
	}
	h := c.genesis
	return &h, nil
}

func (c *scriptedRescanClient) GetBlockHeader(*chainhash.Hash) (*wire.BlockHeader, error) {
	hdr := c.genesisHdr
	return &hdr, nil
}

func (c *scriptedRescanClient) Notifications() <-chan any { return c.ntfns }

func (c *scriptedRescanClient) NotifyBlocks() error {
	c.notifyBlocks <- struct{}{}
	return nil
}

func (c *scriptedRescanClient) Rescan(_ *chainhash.Hash, addrs []btcutil.Address,
	_ map[wire.OutPoint]btcutil.Address) error {

	call := rescanCall{addrs: addrs, release: make(chan error)}
	c.calls <- call
	return <-call.release
}

// startRescanHandlers returns a wallet running only its rescan batch and RPC
// handlers, over a scripted chain client reporting the backend name backEnd.
func startRescanHandlers(t *testing.T, backEnd string) (*Wallet, *scriptedRescanClient) {
	t.Helper()
	w, client := newRescanTestWallet(t, backEnd)
	w.wg.Add(2)
	go w.rescanBatchHandler()
	go w.rescanRPCHandler()
	return w, client
}

// newRescanTestWallet returns a wallet over a scripted chain client reporting
// the backend name backEnd, with no goroutines started. The test's cleanup
// stops whatever goroutines the test starts.
func newRescanTestWallet(t *testing.T, backEnd string) (*Wallet, *scriptedRescanClient) {
	t.Helper()
	w, cleanup := testWallet(t)
	t.Cleanup(cleanup)
	client := newScriptedRescanClient(w, backEnd)
	w.chainClient = client
	t.Cleanup(func() {
		w.Stop()
		if !waitShutdown(w, 5*time.Second) {
			t.Error("rescan handlers did not stop")
		}
	})
	return w, client
}

// waitShutdown waits up to d for the wallet's goroutines to stop. A handler
// left blocked by a failed test is abandoned.
func waitShutdown(w *Wallet, d time.Duration) bool {
	stopped := make(chan struct{})
	go func() {
		w.WaitForShutdown()
		close(stopped)
	}()
	select {
	case <-stopped:
		return true
	case <-time.After(d):
		return false
	}
}

func rescanTestAddr(t *testing.T, b byte) btcutil.Address {
	t.Helper()
	addr, err := btcutil.NewAddressPubKeyHash(append(make([]byte, 19), b), &chaincfg.TestNet3Params)
	if err != nil {
		t.Fatal(err)
	}
	return addr
}

func rescanTestJob(addr btcutil.Address) *RescanJob {
	return &RescanJob{
		Addrs:     []btcutil.Address{addr},
		OutPoints: make(map[wire.OutPoint]btcutil.Address),
	}
}

// nextRescanCall returns the next Rescan call, which must be for addrs.
func nextRescanCall(t *testing.T, c *scriptedRescanClient, addrs ...btcutil.Address) rescanCall {
	t.Helper()
	select {
	case call := <-c.calls:
		if len(call.addrs) != len(addrs) {
			call.release <- nil
			t.Fatalf("Rescan for %v, want %v", call.addrs, addrs)
		}
		for i := range addrs {
			if call.addrs[i].String() != addrs[i].String() {
				call.release <- nil
				t.Fatalf("Rescan for %v, want %v", call.addrs, addrs)
			}
		}
		return call
	case <-time.After(5 * time.Second):
		t.Fatalf("no Rescan call for %v", addrs)
	}
	return rescanCall{}
}

// anyRescanCall returns the next Rescan call, whatever its addresses.
func anyRescanCall(t *testing.T, c *scriptedRescanClient) rescanCall {
	t.Helper()
	select {
	case call := <-c.calls:
		return call
	case <-time.After(10 * time.Second):
		t.Fatal("no Rescan call")
	}
	return rescanCall{}
}

// noRescanCall checks that no Rescan call starts within d.
func noRescanCall(t *testing.T, c *scriptedRescanClient, d time.Duration) {
	t.Helper()
	select {
	case call := <-c.calls:
		call.release <- nil
		t.Fatalf("unexpected Rescan for %v", call.addrs)
	case <-time.After(d):
	}
}

func rescanResult(t *testing.T, errC <-chan error) error {
	t.Helper()
	select {
	case err := <-errC:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("no rescan result")
	}
	return nil
}

// finishRescan delivers a RescanFinished, as the chain client's walk does,
// and returns the addresses the batch handler reports as rescanned.
func finishRescan(t *testing.T, w *Wallet) []btcutil.Address {
	t.Helper()
	select {
	case w.rescanNotifications <- &chain.RescanFinished{Hash: &chainhash.Hash{}, Height: 100}:
	case <-time.After(5 * time.Second):
		t.Fatal("batch handler did not take RescanFinished")
	}
	select {
	case msg := <-w.rescanFinished:
		return msg.Addresses
	case <-time.After(5 * time.Second):
		t.Fatal("no RescanFinishedMsg")
	}
	return nil
}

// TestRescanBatchHandlerRotatesOnSetupError checks the rotation at the
// handler level, with the test standing in for the chain's notification path
// (finishRescan): on electrum, a Rescan call that fails in its setup retires
// its batch. The job queued behind it starts at once with no block in between,
// the failed job's caller gets its error once, and its retry runs after the
// queued job's rescan finishes. No finished rescan is reported for the failed
// batch.
func TestRescanBatchHandlerRotatesOnSetupError(t *testing.T) {
	w, client := startRescanHandlers(t, chain.ElectrumBackEnd)
	addrA, addrB := rescanTestAddr(t, 1), rescanTestAddr(t, 2)
	setupErr := errors.New("electrum: rescan before initial header sync")

	errA := w.SubmitRescan(rescanTestJob(addrA))
	callA := nextRescanCall(t, client, addrA)
	errB := w.SubmitRescan(rescanTestJob(addrB)) // queued behind A
	callA.release <- setupErr
	if err := rescanResult(t, errA); !errors.Is(err, setupErr) {
		t.Fatalf("A's result = %v, want the setup error", err)
	}

	callB := nextRescanCall(t, client, addrB)
	callB.release <- nil
	if err := rescanResult(t, errB); err != nil {
		t.Fatalf("B's result = %v", err)
	}

	// The retry waits for B's rescan to finish.
	errRetry := w.SubmitRescan(rescanTestJob(addrA))
	noRescanCall(t, client, 50*time.Millisecond)
	if addrs := finishRescan(t, w); len(addrs) != 1 || addrs[0].String() != addrB.String() {
		t.Fatalf("finished rescan reported for %v, want B's", addrs)
	}
	callRetry := nextRescanCall(t, client, addrA)
	callRetry.release <- nil
	if err := rescanResult(t, errRetry); err != nil {
		t.Fatalf("retry's result = %v", err)
	}
	if addrs := finishRescan(t, w); len(addrs) != 1 || addrs[0].String() != addrA.String() {
		t.Fatalf("finished rescan reported for %v, want the retry's", addrs)
	}

	select {
	case err := <-errA:
		t.Fatalf("A's caller got a second result: %v", err)
	default:
	}
}

// TestRescanSetupErrorNeutrinoWaits: on neutrino, a failed Rescan call leaves
// its batch current until a RescanFinished retires it, as before.
func TestRescanSetupErrorNeutrinoWaits(t *testing.T) {
	w, client := startRescanHandlers(t, "neutrino")
	addrA, addrB := rescanTestAddr(t, 1), rescanTestAddr(t, 2)
	setupErr := errors.New("can't get chain service's best block")

	errA := w.SubmitRescan(rescanTestJob(addrA))
	callA := nextRescanCall(t, client, addrA)
	errB := w.SubmitRescan(rescanTestJob(addrB))
	callA.release <- setupErr
	if err := rescanResult(t, errA); !errors.Is(err, setupErr) {
		t.Fatalf("A's result = %v, want the setup error", err)
	}
	noRescanCall(t, client, 100*time.Millisecond)

	if addrs := finishRescan(t, w); len(addrs) != 1 || addrs[0].String() != addrA.String() {
		t.Fatalf("finished rescan reported for %v, want A's", addrs)
	}
	callB := nextRescanCall(t, client, addrB)
	callB.release <- nil
	if err := rescanResult(t, errB); err != nil {
		t.Fatalf("B's result = %v", err)
	}
}

// TestRescanAbortHonorsQuit: a Rescan call that fails while the wallet shuts
// down, with no batch handler to take the abort, does not block the RPC
// handler, and the batch's caller gets the error once.
func TestRescanAbortHonorsQuit(t *testing.T) {
	w, client := newRescanTestWallet(t, chain.ElectrumBackEnd)
	w.wg.Add(1)
	go w.rescanRPCHandler()
	setupErr := errors.New("electrum: rescan on stopped client")

	addr := rescanTestAddr(t, 1)
	job := rescanTestJob(addr)
	job.err = make(chan error, 1)
	select {
	case w.rescanBatch <- job.batch():
	case <-time.After(5 * time.Second):
		t.Fatal("RPC handler did not take the batch")
	}
	call := nextRescanCall(t, client, addr)
	w.Stop()
	call.release <- setupErr

	if !waitShutdown(w, 5*time.Second) {
		t.Fatal("RPC handler did not stop")
	}
	if err := rescanResult(t, job.err); !errors.Is(err, setupErr) {
		t.Fatalf("result = %v, want the setup error", err)
	}
	select {
	case err := <-job.err:
		t.Fatalf("caller got a second result: %v", err)
	default:
	}
}

// TestRescanStartupSyncRetries runs a startup sync through the wallet's own
// notification handling, on electrum: the first rescan fails its setup, and
// the sync's retry rescans with no block delivered, succeeds, and its
// RescanFinished, delivered by the chain client, sets the ChainSynced latch.
func TestRescanStartupSyncRetries(t *testing.T) {
	w, client := newRescanTestWallet(t, chain.ElectrumBackEnd)
	w.recoveryWindow = 0
	w.wg.Add(4)
	go w.handleChainNotifications()
	go w.rescanBatchHandler()
	go w.rescanProgressHandler()
	go w.rescanRPCHandler()
	setupErr := errors.New("electrum: rescan before initial header sync")

	client.ntfns <- chain.ClientConnected{}
	first := anyRescanCall(t, client)
	first.release <- setupErr

	retry := anyRescanCall(t, client)
	// Neither the failed call nor its abort marks the wallet synced.
	if w.ChainSynced() {
		retry.release <- nil
		t.Fatal("ChainSynced set before the retry's rescan finished")
	}
	retry.release <- nil
	client.ntfns <- &chain.RescanFinished{
		Hash:   &client.genesis,
		Height: 0,
		Time:   client.genesisHdr.Timestamp,
	}

	deadline := time.Now().Add(5 * time.Second)
	for !w.ChainSynced() {
		if time.Now().After(deadline) {
			t.Fatal("ChainSynced not set after the retry's rescan finished")
		}
		time.Sleep(time.Millisecond)
	}
	if n := len(client.notifyBlocks); n != 2 {
		t.Fatalf("%d sync attempts reached NotifyBlocks, want 2", n)
	}
}
