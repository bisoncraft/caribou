package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/txdb"
)

func unitInfo(convFactor uint64) *util.UnitInfo {
	return &util.UnitInfo{Conventional: util.Denomination{ConversionFactor: convFactor}}
}

func TestIntentsAmountScaling(t *testing.T) {
	tests := []struct {
		name       string
		atoms      uint64
		convFactor uint64
		decimals   int
		want       string
	}{
		{"btc sats 1:1", 12345678, 1e8, 8, "12345678"},
		{"near drops to yocto", 5_000_000, 1e8, 24, "50000000000000000000000"},
		{"eth gwei to wei", 1_500_000_000, 1e9, 18, "1500000000000000000"},
		{"xrp drops 1:1", 25_000_000, 1e6, 6, "25000000"},
	}
	for _, tt := range tests {
		got, err := toIntentsAmount(tt.atoms, unitInfo(tt.convFactor), tt.decimals)
		if err != nil {
			t.Fatalf("%s: toIntentsAmount: %v", tt.name, err)
		}
		if got != tt.want {
			t.Errorf("%s: toIntentsAmount = %s, want %s", tt.name, got, tt.want)
		}
		back, err := fromIntentsAmount(got, unitInfo(tt.convFactor), tt.decimals)
		if err != nil {
			t.Fatalf("%s: fromIntentsAmount: %v", tt.name, err)
		}
		if back != tt.atoms {
			t.Errorf("%s: round trip = %d, want %d", tt.name, back, tt.atoms)
		}
	}

	// Truncation on the way back down.
	atoms, err := fromIntentsAmount("50000000000000000009999", unitInfo(1e8), 24)
	if err != nil {
		t.Fatalf("fromIntentsAmount: %v", err)
	}
	if atoms != 5_000_000 {
		t.Errorf("truncation: got %d, want 5000000", atoms)
	}

	// Ceiling conversion for deposit sizing: any remainder rounds up, an
	// exact multiple does not.
	atoms, err = fromIntentsAmountCeil("50000000000000000000001", unitInfo(1e8), 24)
	if err != nil {
		t.Fatalf("fromIntentsAmountCeil: %v", err)
	}
	if atoms != 5_000_001 {
		t.Errorf("ceiling: got %d, want 5000001", atoms)
	}
	atoms, err = fromIntentsAmountCeil("50000000000000000000000", unitInfo(1e8), 24)
	if err != nil {
		t.Fatalf("fromIntentsAmountCeil: %v", err)
	}
	if atoms != 5_000_000 {
		t.Errorf("exact multiple rounded up: got %d, want 5000000", atoms)
	}

	// Overflow detection.
	if _, err := fromIntentsAmount("99999999999999999999999999999999", unitInfo(1e8), 8); err == nil {
		t.Errorf("expected overflow error")
	}

	// Non-power-of-ten conversion factor.
	if _, err := toIntentsAmount(1, unitInfo(3), 8); err == nil {
		t.Errorf("expected power-of-ten error")
	}
}

func TestIntentsSwapStates(t *testing.T) {
	for state, terminal := range map[string]bool{
		IntentsStateQuoted:              false,
		IntentsStateDepositSent:         false,
		IntentsStateExpired:             true,
		intents.StatusProcessing:        false,
		intents.StatusKnownDepositTx:    false,
		intents.StatusIncompleteDeposit: false,
		intents.StatusSuccess:           true,
		intents.StatusRefunded:          true,
		intents.StatusFailed:            true,
	} {
		if got := (&IntentsSwap{State: state}).Terminal(); got != terminal {
			t.Errorf("Terminal(%s) = %v, want %v", state, got, terminal)
		}
	}
}

func TestSwapFromStatus(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "intents", "testdata", "status-pending.json"))
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}
	status := new(intents.StatusResponse)
	if err := json.Unmarshal(b, status); err != nil {
		t.Fatalf("error decoding fixture: %v", err)
	}

	// Stub resolver: the fixture's origin is nep141:btc.omft.near (8
	// decimals) and its destination nep141:sol.omft.near (9 decimals). The
	// destination maps to a registered test asset so the atoms conversion
	// (unit-info lookup included) actually runs.
	resolve := func(assetID string) (uint32, *intents.Token, bool) {
		switch assetID {
		case "nep141:btc.omft.near":
			return tUTXOAssetB.ID, &intents.Token{AssetID: assetID, Decimals: 8}, true
		case "nep141:sol.omft.near":
			return tUTXOAssetA.ID, &intents.Token{AssetID: assetID, Decimals: 9}, true
		}
		return 0, nil, false
	}
	swap, err := swapFromStatus(resolve, tUTXOAssetB.ID, "bc1qdepositaddr", "sometxid", status)
	if err != nil {
		t.Fatalf("swapFromStatus: %v", err)
	}
	if !swap.Reconstructed {
		t.Fatalf("record not flagged Reconstructed")
	}
	// PENDING_DEPOSIT maps to the local DEPOSIT_SENT (a deposit tx exists,
	// or reconstruction wouldn't have probed this address).
	if swap.State != IntentsStateDepositSent {
		t.Fatalf("state = %s, want %s", swap.State, IntentsStateDepositSent)
	}
	if swap.OriginAsset != "nep141:btc.omft.near" {
		t.Fatalf("origin asset = %s", swap.OriginAsset)
	}
	if swap.DestAssetID != tUTXOAssetA.ID {
		t.Fatalf("dest asset ID = %d, want %d", swap.DestAssetID, tUTXOAssetA.ID)
	}
	if swap.DepositTxID != "sometxid" {
		t.Fatalf("deposit txid not carried")
	}
	if len(swap.QuoteEnvelope) == 0 {
		t.Fatalf("no quote envelope retained")
	}
	// Both atoms fields must be populated (both test assets use a 1e8
	// conversion factor): 10000000 @ 8 decimals in, 83464781817 @ 9
	// decimals out, truncated to wallet precision.
	if swap.AtomsIn != 10_000_000 {
		t.Fatalf("AtomsIn = %d, want 10000000", swap.AtomsIn)
	}
	if swap.AtomsOut != 8_346_478_181 {
		t.Fatalf("AtomsOut = %d, want 8346478181", swap.AtomsOut)
	}
	// The re-serialized quote's own USD pricing is retained (the fixture's
	// swap details carry only nulls).
	if swap.USDIn != 6493.900000000001 || swap.USDOut != 6480.205660271880 {
		t.Fatalf("quote USD pricing not captured: %f / %f", swap.USDIn, swap.USDOut)
	}
}

// TestSwapFromStatusExactOutput covers the input-amount source: an
// EXACT_OUTPUT request echoes the DESTINATION amount, so the record's
// input side must come from the quote's own amountIn, mirroring what
// IntentsExecute records for live swaps.
func TestSwapFromStatusExactOutput(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "intents", "testdata", "status-pending.json"))
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}
	status := new(intents.StatusResponse)
	if err := json.Unmarshal(b, status); err != nil {
		t.Fatalf("error decoding fixture: %v", err)
	}
	status.QuoteResponse.Request.SwapType = intents.SwapTypeExactOutput
	status.QuoteResponse.Request.Amount = "83464781817" // the destination amount
	resolve := func(assetID string) (uint32, *intents.Token, bool) {
		if assetID == "nep141:btc.omft.near" {
			return tUTXOAssetB.ID, &intents.Token{AssetID: assetID, Decimals: 8}, true
		}
		return 0, nil, false
	}
	swap, err := swapFromStatus(resolve, tUTXOAssetB.ID, "bc1qdepositaddr", "sometxid", status)
	if err != nil {
		t.Fatalf("swapFromStatus: %v", err)
	}
	if swap.AmountIn != "10000000" || swap.AtomsIn != 10_000_000 {
		t.Fatalf("input recorded from the echoed destination amount: %s / %d",
			swap.AmountIn, swap.AtomsIn)
	}
}

// TestSwapFromStatusTokenOrigin covers the origin-resolution rule: the
// record's origin is the catalog-resolved asset, not the probed wallet.
// An EVM parent wallet's history includes its tokens' sends, so a
// token-origin swap surfaces under the parent's probe; taking the probed
// wallet's asset ID would convert amounts at the parent's unit scale (a
// 100 USDC deposit recorded as 100 ETH).
func TestSwapFromStatusTokenOrigin(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "intents", "testdata", "status-pending.json"))
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}
	status := new(intents.StatusResponse)
	if err := json.Unmarshal(b, status); err != nil {
		t.Fatalf("error decoding fixture: %v", err)
	}
	// The origin resolves to a different registered asset than the probed
	// wallet, with a decimals count that exposes any unit-scale mixup:
	// 10000000 @ 9 decimals is 0.01 units = 1e6 atoms at the resolved
	// asset's 1e8 conversion factor, vs 1e7 if converted at 8 decimals.
	resolve := func(assetID string) (uint32, *intents.Token, bool) {
		if assetID == "nep141:btc.omft.near" {
			return tUTXOAssetB.ID, &intents.Token{AssetID: assetID, Decimals: 9}, true
		}
		return 0, nil, false
	}
	swap, err := swapFromStatus(resolve, tUTXOAssetA.ID, "bc1qdepositaddr", "sometxid", status)
	if err != nil {
		t.Fatalf("swapFromStatus: %v", err)
	}
	if swap.OriginAssetID != tUTXOAssetB.ID {
		t.Fatalf("OriginAssetID = %d (the probed wallet), want the resolved %d", swap.OriginAssetID, tUTXOAssetB.ID)
	}
	if swap.AtomsIn != 1_000_000 {
		t.Fatalf("AtomsIn = %d, want 1000000 (converted at the resolved token's scale)", swap.AtomsIn)
	}
}

// TestSwapFromStatusRealizedFill covers the fill-preference: when the swap
// details report a realized amountOut, the reconstructed record carries it
// (string and atoms) instead of the quoted output. A later poll never
// revisits it — realizedAtomsOut skips details matching the record — so it
// must be right at construction.
func TestSwapFromStatusRealizedFill(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "intents", "testdata", "status-pending.json"))
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}
	status := new(intents.StatusResponse)
	if err := json.Unmarshal(b, status); err != nil {
		t.Fatalf("error decoding fixture: %v", err)
	}
	status.Status = intents.StatusSuccess
	status.SwapDetails.AmountOut = "83000000000"
	resolve := func(assetID string) (uint32, *intents.Token, bool) {
		if assetID == "nep141:sol.omft.near" {
			return tUTXOAssetA.ID, &intents.Token{AssetID: assetID, Decimals: 9}, true
		}
		return 0, nil, false
	}
	swap, err := swapFromStatus(resolve, tUTXOAssetB.ID, "bc1qdepositaddr", "sometxid", status)
	if err != nil {
		t.Fatalf("swapFromStatus: %v", err)
	}
	if swap.AmountOut != "83000000000" {
		t.Fatalf("AmountOut = %s, want the realized fill 83000000000", swap.AmountOut)
	}
	if swap.AtomsOut != 8_300_000_000 {
		t.Fatalf("AtomsOut = %d, want 8300000000", swap.AtomsOut)
	}
	// The origin asset didn't resolve; best-effort leaves zero.
	if swap.AtomsIn != 0 {
		t.Fatalf("AtomsIn = %d, want 0 for an unresolved origin token", swap.AtomsIn)
	}
}

// TestSwapFromStatusUnknownChain covers the DestAssetID sentinel: an
// unresolved destination must be intentsAssetUnknown, never 0 (BTC).
func TestSwapFromStatusUnknownChain(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "intents", "testdata", "status-pending.json"))
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}
	status := new(intents.StatusResponse)
	if err := json.Unmarshal(b, status); err != nil {
		t.Fatalf("error decoding fixture: %v", err)
	}
	resolve := func(string) (uint32, *intents.Token, bool) { return 0, nil, false } // nothing resolves
	swap, err := swapFromStatus(resolve, 0, "bc1qdepositaddr", "sometxid", status)
	if err != nil {
		t.Fatalf("swapFromStatus: %v", err)
	}
	if swap.DestAssetID != intentsAssetUnknown {
		t.Fatalf("unresolved dest = %d, want sentinel %d (must not be 0/BTC)", swap.DestAssetID, intentsAssetUnknown)
	}
	if got := intentsAssetLabel(swap.DestAssetID, swap.DestAsset); got != swap.DestAsset {
		t.Fatalf("unknown asset label = %q, want the Intents asset ID %q", got, swap.DestAsset)
	}
}

// TestSwapFromStatusDeadlineFallback covers the unparseable-deadline
// path: a zero Deadline on a reconstructed record would read as long past
// and applyTimeout would immediately and terminally fail the swap.
func TestSwapFromStatusDeadlineFallback(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "intents", "testdata", "status-pending.json"))
	if err != nil {
		t.Fatalf("error reading fixture: %v", err)
	}
	resolve := func(string) (uint32, *intents.Token, bool) { return 0, nil, false }
	for _, deadline := range []string{"", "not-a-timestamp", "2026-07-18 12:00:00"} {
		status := new(intents.StatusResponse)
		if err := json.Unmarshal(b, status); err != nil {
			t.Fatalf("error decoding fixture: %v", err)
		}
		status.QuoteResponse.Quote.Deadline = deadline
		swap, err := swapFromStatus(resolve, 0, "bc1qdepositaddr", "sometxid", status)
		if err != nil {
			t.Fatalf("swapFromStatus(deadline=%q): %v", deadline, err)
		}
		if swap.Deadline.IsZero() {
			t.Fatalf("deadline %q produced a zero Deadline", deadline)
		}
		if !swap.Deadline.After(time.Now()) {
			t.Fatalf("deadline %q fallback %v is not in the future", deadline, swap.Deadline)
		}
	}
}

// newTestIntentsEngine builds a swap engine over the rig's Core and stub
// db. The client is left nil: the state-machine paths under test
// (mergeStatus, applyTimeout, storeReconstructed) make no network calls.
func newTestIntentsEngine(rig *testRig) *intentsEngine {
	return &intentsEngine{
		c:       rig.core,
		log:     tLogger,
		db:      rig.db,
		ctx:     rig.core.ctx,
		trigger: make(chan struct{}, 1),
	}
}

// subscribeNotes taps the rig Core's notification fan-out.
func subscribeNotes(rig *testRig) chan Notification {
	ch := make(chan Notification, 16)
	rig.core.noteMtx.Lock()
	rig.core.noteChans[1] = ch
	rig.core.noteMtx.Unlock()
	return ch
}

func testSwapRecord(depositAddress, state string) *IntentsSwap {
	return &IntentsSwap{
		DepositAddress: depositAddress,
		State:          state,
		OriginAssetID:  0,
		DestAssetID:    501,
		OriginAsset:    "nep141:btc.omft.near",
		DestAsset:      "nep141:sol.omft.near",
		AtomsIn:        100_000,
		AmountIn:       "100000",
		AmountOut:      "83000000000",
		AtomsOut:       83_000_000_000,
		Deadline:       time.Now().Add(time.Hour),
		CreatedAt:      time.Now(),
	}
}

func TestIntentsMergeStatus(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)

	if err := eng.db.StoreIntentsSwap(testSwapRecord("addr", IntentsStateDepositSent)); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// A genuine state change is applied, persisted, and noted. The service's
	// execution-time USD pricing supersedes any quote-time values.
	status := &intents.StatusResponse{
		Status: intents.StatusProcessing,
		SwapDetails: intents.SwapDetails{
			NearTxHashes: []string{"neartx1"},
			AmountInUsd:  "115.25",
		},
	}
	updated, note := eng.mergeStatus("addr", status, 0, false, 0, 0)
	if updated == nil || note == nil {
		t.Fatalf("state change not applied: swap %v note %v", updated, note)
	}
	if updated.State != intents.StatusProcessing || len(updated.NearTxHashes) != 1 {
		t.Fatalf("bad merge: %+v", updated)
	}
	if updated.USDIn != 115.25 {
		t.Fatalf("details USD pricing not applied: %f", updated.USDIn)
	}
	if stored, _ := eng.db.IntentsSwap("addr"); stored.State != intents.StatusProcessing {
		t.Fatalf("merge not persisted: %s", stored.State)
	}

	// The same status again is not a change.
	if updated, note = eng.mergeStatus("addr", status, 0, false, 0, 0); updated != nil || note != nil {
		t.Fatalf("no-op status produced an update")
	}

	// A realized fill replaces the quoted output.
	status = &intents.StatusResponse{
		Status: intents.StatusSuccess,
		SwapDetails: intents.SwapDetails{
			NearTxHashes:        []string{"neartx1"},
			AmountOut:           "82500000000",
			AmountOutUsd:        "114.80",
			DestinationChainTxs: []intents.TxHashRef{{Hash: "soltx"}},
		},
	}
	updated, note = eng.mergeStatus("addr", status, 82_500_000_000, true, 0, 0)
	if updated == nil || note == nil {
		t.Fatalf("success status not applied")
	}
	if updated.AmountOut != "82500000000" || updated.AtomsOut != 82_500_000_000 {
		t.Fatalf("realized fill not recorded: %s / %d", updated.AmountOut, updated.AtomsOut)
	}
	if updated.USDOut != 114.80 {
		t.Fatalf("realized USD pricing not recorded: %f", updated.USDOut)
	}
	if len(updated.DestinationTxs) != 1 || updated.DestinationTxs[0] != "soltx" {
		t.Fatalf("destination txs not recorded: %v", updated.DestinationTxs)
	}

	// A terminal record is never regressed, whatever the service says.
	status = &intents.StatusResponse{Status: intents.StatusProcessing}
	if updated, note = eng.mergeStatus("addr", status, 0, false, 0, 0); updated != nil || note != nil {
		t.Fatalf("terminal record was regressed")
	}
	if stored, _ := eng.db.IntentsSwap("addr"); stored.State != intents.StatusSuccess {
		t.Fatalf("terminal record changed in db: %s", stored.State)
	}

	// A refund records the origin-chain refund transactions, excluding the
	// user's own deposit transaction, which the service reports alongside
	// the refund.
	seed := testSwapRecord("addr2", IntentsStateDepositSent)
	seed.DepositTxID = "deposittx"
	if err := eng.db.StoreIntentsSwap(seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	status = &intents.StatusResponse{
		Status: intents.StatusRefunded,
		SwapDetails: intents.SwapDetails{
			RefundedAmount: "100000",
			RefundReason:   "no solver",
			OriginChainTxs: []intents.TxHashRef{{Hash: "deposittx"}, {Hash: "refundtx"}},
		},
	}
	updated, _ = eng.mergeStatus("addr2", status, 0, false, 95_000, 61.05)
	if updated == nil || updated.State != intents.StatusRefunded {
		t.Fatalf("refund not applied: %+v", updated)
	}
	if len(updated.RefundTxs) != 1 || updated.RefundTxs[0] != "refundtx" ||
		updated.RefundedAmount != "100000" || updated.RefundReason != "no solver" {
		t.Fatalf("refund details not recorded: %+v", updated)
	}
	if updated.USDRefunded != 61.05 {
		t.Fatalf("refund USD value not recorded: %f", updated.USDRefunded)
	}
	if updated.RefundedAtoms != 95_000 {
		t.Fatalf("refund atoms not recorded: %d", updated.RefundedAtoms)
	}

	// The service's own refund pricing wins over the derived fallback.
	if err := eng.db.StoreIntentsSwap(testSwapRecord("addr3", IntentsStateDepositSent)); err != nil {
		t.Fatalf("seed: %v", err)
	}
	status.SwapDetails.RefundedAmountUsd = "60.90"
	updated, _ = eng.mergeStatus("addr3", status, 0, false, 95_000, 61.05)
	if updated == nil || updated.USDRefunded != 60.90 {
		t.Fatalf("service refund pricing not preferred: %+v", updated)
	}

	// A locally inferred FAILED yields to the service's view. Seed one
	// with the timeout reason applyTimeout records.
	seedInferred := func(addr string) {
		s := testSwapRecord(addr, intents.StatusFailed)
		s.Inferred = true
		s.RefundReason = "local timeout reason"
		if err := eng.db.StoreIntentsSwap(s); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	// PENDING_DEPOSIT only restates that the service observed nothing;
	// the inference stands.
	seedInferred("inf1")
	pending := &intents.StatusResponse{Status: intents.StatusPendingDeposit}
	if updated, note := eng.mergeStatus("inf1", pending, 0, false, 0, 0); updated != nil || note != nil {
		t.Fatalf("PENDING_DEPOSIT superseded an inferred FAILED")
	}
	if stored, _ := eng.db.IntentsSwap("inf1"); stored.State != intents.StatusFailed || !stored.Inferred {
		t.Fatalf("inferred record changed on PENDING_DEPOSIT: %s inferred %v", stored.State, stored.Inferred)
	}

	// A service REFUNDED is adopted over the inferred FAILED, with the
	// refund details applied and a note emitted.
	refunded := &intents.StatusResponse{
		Status: intents.StatusRefunded,
		SwapDetails: intents.SwapDetails{
			RefundedAmount: "100000",
			RefundReason:   "late deposit refunded",
			OriginChainTxs: []intents.TxHashRef{{Hash: "refundtx"}},
		},
	}
	updated, note = eng.mergeStatus("inf1", refunded, 0, false, 95_000, 61.05)
	if updated == nil || note == nil || updated.State != intents.StatusRefunded {
		t.Fatalf("service REFUNDED not adopted over inferred FAILED: %+v", updated)
	}
	if updated.Inferred || updated.RefundedAtoms != 95_000 || updated.RefundReason != "late deposit refunded" {
		t.Fatalf("adoption details wrong: %+v", updated)
	}

	// A service FAILED with nothing new confirms the inference: the flag
	// clears (retiring the record from the active set) with no note, and
	// the empty service reason does not blank the recorded one.
	seedInferred("inf2")
	confirm := &intents.StatusResponse{Status: intents.StatusFailed}
	updated, note = eng.mergeStatus("inf2", confirm, 0, false, 0, 0)
	if updated == nil || note != nil {
		t.Fatalf("confirmation: updated %v note %v, want silent update", updated, note)
	}
	if stored, _ := eng.db.IntentsSwap("inf2"); stored.Inferred || stored.RefundReason != "local timeout reason" {
		t.Fatalf("confirmation not persisted correctly: inferred %v reason %q", stored.Inferred, stored.RefundReason)
	}

	// A service-confirmed FAILED (no longer Inferred) is terminal for
	// good, even against a later REFUNDED.
	if updated, note := eng.mergeStatus("inf2", refunded, 0, false, 95_000, 0); updated != nil || note != nil {
		t.Fatalf("confirmed terminal record was regressed")
	}
}

// TestIntentsRetireInferred covers the horizon retirement of a locally
// inferred terminal state: the flag clears, dropping the record from the
// active set, and only Inferred records are eligible.
func TestIntentsRetireInferred(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)

	final := testSwapRecord("final", intents.StatusFailed)
	if err := eng.db.StoreIntentsSwap(final); err != nil {
		t.Fatalf("seed: %v", err)
	}
	inf := testSwapRecord("inf", intents.StatusFailed)
	inf.Inferred = true
	if err := eng.db.StoreIntentsSwap(inf); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Only the Inferred record is in the active set.
	if active, err := eng.db.ActiveIntentsSwaps(); err != nil || len(active) != 1 || active[0].DepositAddress != "inf" {
		t.Fatalf("active set = %v (err %v), want [inf]", active, err)
	}

	eng.retireInferred("nonexistent") // no-op
	eng.retireInferred("final")       // no-op: not Inferred

	eng.retireInferred("inf")
	if stored, _ := eng.db.IntentsSwap("inf"); stored.Inferred || stored.InferredFrom != "" || stored.State != intents.StatusFailed {
		t.Fatalf("retire: inferred %v from %q state %s, want final FAILED", stored.Inferred, stored.InferredFrom, stored.State)
	}
	if active, err := eng.db.ActiveIntentsSwaps(); err != nil || len(active) != 0 {
		t.Fatalf("active set after retire = %v (err %v), want empty", active, err)
	}
}

func TestIntentsApplyTimeout(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)
	notes := subscribeNotes(rig)

	expired := time.Now().Add(-(intentsExpiryGrace + time.Minute))

	drainNotes := func() (n int) {
		for {
			select {
			case <-notes:
				n++
			default:
				return n
			}
		}
	}

	// A missing record is a no-op.
	eng.applyTimeout("nonexistent")

	// A zero deadline can never prove a timeout: the record must survive
	// untouched (the reconstruction-fallback guarantee).
	zero := testSwapRecord("zero", IntentsStateDepositSent)
	zero.Deadline = time.Time{}
	_ = eng.db.StoreIntentsSwap(zero)
	eng.applyTimeout("zero")
	if stored, _ := eng.db.IntentsSwap("zero"); stored.State != IntentsStateDepositSent {
		t.Fatalf("zero-deadline record timed out to %s", stored.State)
	}

	// A live deadline is not a timeout.
	_ = eng.db.StoreIntentsSwap(testSwapRecord("live", IntentsStateQuoted))
	eng.applyTimeout("live")
	if stored, _ := eng.db.IntentsSwap("live"); stored.State != IntentsStateQuoted {
		t.Fatalf("live record timed out to %s", stored.State)
	}
	if n := drainNotes(); n != 0 {
		t.Fatalf("%d notes for non-timeouts", n)
	}

	// An unfunded quote past its deadline expires.
	quoted := testSwapRecord("quoted", IntentsStateQuoted)
	quoted.Deadline = expired
	_ = eng.db.StoreIntentsSwap(quoted)
	eng.applyTimeout("quoted")
	if stored, _ := eng.db.IntentsSwap("quoted"); stored.State != IntentsStateExpired || stored.Inferred {
		// EXPIRED is final, not Inferred: with no deposit sent there is
		// nothing the service could ever report.
		t.Fatalf("quoted record = %s (inferred %v), want final EXPIRED", stored.State, stored.Inferred)
	}
	if n := drainNotes(); n != 1 {
		t.Fatalf("%d notes for quote expiry, want 1", n)
	}

	// A sent deposit the service never observed fails, with the reason
	// recorded.
	sent := testSwapRecord("sent", IntentsStateDepositSent)
	sent.Deadline = expired
	_ = eng.db.StoreIntentsSwap(sent)
	eng.applyTimeout("sent")
	stored, _ := eng.db.IntentsSwap("sent")
	if stored.State != intents.StatusFailed {
		t.Fatalf("sent record = %s, want FAILED", stored.State)
	}
	if !stored.Inferred || stored.InferredFrom != intents.StatusPendingDeposit {
		t.Fatalf("timeout FAILED inferred %v from %q, want Inferred from PENDING_DEPOSIT", stored.Inferred, stored.InferredFrom)
	}
	if stored.RefundReason == "" {
		t.Fatalf("no refund reason recorded")
	}
	if n := drainNotes(); n != 1 {
		t.Fatalf("%d notes for deposit timeout, want 1", n)
	}

	// An incomplete deposit the service never refunded fails past the
	// deadline. Without this the record would be non-terminal forever:
	// refreshSwap's PENDING_DEPOSIT branch no longer fires once the state
	// advances past DEPOSIT_SENT.
	incomplete := testSwapRecord("incomplete", intents.StatusIncompleteDeposit)
	incomplete.Deadline = expired
	_ = eng.db.StoreIntentsSwap(incomplete)
	eng.applyTimeout("incomplete")
	stored, _ = eng.db.IntentsSwap("incomplete")
	if stored.State != intents.StatusFailed {
		t.Fatalf("incomplete-deposit record = %s, want FAILED", stored.State)
	}
	if !stored.Inferred || stored.InferredFrom != intents.StatusIncompleteDeposit {
		t.Fatalf("incomplete-deposit timeout FAILED inferred %v from %q, want Inferred from INCOMPLETE_DEPOSIT", stored.Inferred, stored.InferredFrom)
	}
	if stored.RefundReason == "" {
		t.Fatalf("no refund reason recorded for incomplete-deposit timeout")
	}
	if n := drainNotes(); n != 1 {
		t.Fatalf("%d notes for incomplete-deposit timeout, want 1", n)
	}

	// Before the deadline the same state is left alone (the service may
	// still complete or refund it).
	waiting := testSwapRecord("waiting", intents.StatusIncompleteDeposit)
	_ = eng.db.StoreIntentsSwap(waiting)
	eng.applyTimeout("waiting")
	if stored, _ := eng.db.IntentsSwap("waiting"); stored.State != intents.StatusIncompleteDeposit {
		t.Fatalf("live incomplete-deposit record timed out to %s", stored.State)
	}

	// A terminal record past its deadline is left alone.
	done := testSwapRecord("done", intents.StatusSuccess)
	done.Deadline = expired
	_ = eng.db.StoreIntentsSwap(done)
	eng.applyTimeout("done")
	if stored, _ := eng.db.IntentsSwap("done"); stored.State != intents.StatusSuccess {
		t.Fatalf("terminal record timed out to %s", stored.State)
	}
}

// TestIntentsInferredIncompleteDepositStable drives the mergeStatus →
// applyTimeout sequence refreshSwap runs each poll cycle against a service
// that keeps reporting INCOMPLETE_DEPOSIT for a record past its deadline.
// The inferred FAILED must hold: without the InferredFrom interlock,
// mergeStatus adopted the restated INCOMPLETE_DEPOSIT (clearing the
// inference) and applyTimeout re-inferred FAILED in the same cycle, so the
// record alternated states and notified twice every 15 seconds for an hour.
func TestIntentsInferredIncompleteDepositStable(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)
	notes := subscribeNotes(rig)
	countNotes := func() (n int) {
		for {
			select {
			case <-notes:
				n++
			default:
				return n
			}
		}
	}

	seed := testSwapRecord("stuck", intents.StatusIncompleteDeposit)
	seed.Deadline = time.Now().Add(-(intentsExpiryGrace + time.Minute))
	if err := eng.db.StoreIntentsSwap(seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	restated := &intents.StatusResponse{Status: intents.StatusIncompleteDeposit}

	for cycle := 1; cycle <= 3; cycle++ {
		if updated, note := eng.mergeStatus("stuck", restated, 0, false, 0, 0); cycle > 1 && (updated != nil || note != nil) {
			t.Fatalf("cycle %d: restated INCOMPLETE_DEPOSIT superseded the inferred FAILED (updated %v note %v)", cycle, updated, note)
		}
		eng.applyTimeout("stuck")
		stored, _ := eng.db.IntentsSwap("stuck")
		if stored.State != intents.StatusFailed || !stored.Inferred || stored.InferredFrom != intents.StatusIncompleteDeposit {
			t.Fatalf("cycle %d: state %s inferred %v from %q, want inferred FAILED from INCOMPLETE_DEPOSIT", cycle, stored.State, stored.Inferred, stored.InferredFrom)
		}
	}
	if n := countNotes(); n != 1 {
		t.Fatalf("%d notes across 3 cycles, want exactly 1 (the inference)", n)
	}
	// Still open to correction until the horizon.
	if active, err := eng.db.ActiveIntentsSwaps(); err != nil || len(active) != 1 {
		t.Fatalf("active set = %v (err %v), want the inferred record", active, err)
	}
	refunded := &intents.StatusResponse{
		Status:      intents.StatusRefunded,
		SwapDetails: intents.SwapDetails{RefundedAmount: "100000", RefundReason: "late refund"},
	}
	updated, note := eng.mergeStatus("stuck", refunded, 0, false, 95_000, 0)
	if updated == nil || note == nil || updated.State != intents.StatusRefunded || updated.Inferred || updated.InferredFrom != "" {
		t.Fatalf("service REFUNDED not adopted over the held inference: %+v note %v", updated, note)
	}
}

// TestIntentsApplyDepositRejection covers the transition asserting to the
// user that the deposited funds never left the wallet — a false positive
// here is a wrong safety claim, and a false negative hides a dead swap
// until the deadline timeout.
func TestIntentsApplyDepositRejection(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)
	notes := subscribeNotes(rig)

	xcw, tWallet := newTWallet(0)
	rig.core.wallets[0] = xcw

	// The rejection path also refreshes the origin balance, emitting a
	// balance note; only swap notes are counted.
	drainSwapNotes := func() (n int) {
		for {
			select {
			case note := <-notes:
				if note.Type() == NoteTypeIntentsSwap {
					n++
				}
			default:
				return n
			}
		}
	}
	seed := func(addr, state, depositTxID string) *IntentsSwap {
		s := testSwapRecord(addr, state)
		s.DepositTxID = depositTxID
		if err := eng.db.StoreIntentsSwap(s); err != nil {
			t.Fatalf("seed: %v", err)
		}
		return s
	}

	tWallet.walletTx = &txdb.WalletTransaction{ID: "deposittx", Rejected: true}

	// Guards: only a DEPOSIT_SENT record with a known deposit tx is
	// checked, even when the wallet would report a rejection.
	if eng.applyDepositRejection(tCtx, seed("quoted", IntentsStateQuoted, "deposittx")) {
		t.Fatalf("QUOTED record transitioned")
	}
	if eng.applyDepositRejection(tCtx, seed("notx", IntentsStateDepositSent, "")) {
		t.Fatalf("record with no deposit tx transitioned")
	}

	// A wallet lookup error proves nothing.
	sent := seed("sent", IntentsStateDepositSent, "deposittx")
	tWallet.walletTxErr = errTest
	if eng.applyDepositRejection(tCtx, sent) {
		t.Fatalf("transitioned on a wallet lookup error")
	}
	tWallet.walletTxErr = nil

	// A deposit the wallet does not report rejected is left alone.
	tWallet.walletTx.Rejected = false
	if eng.applyDepositRejection(tCtx, sent) {
		t.Fatalf("transitioned on an unrejected deposit")
	}
	if stored, _ := eng.db.IntentsSwap("sent"); stored.State != IntentsStateDepositSent {
		t.Fatalf("unrejected deposit changed state to %s", stored.State)
	}
	if n := drainSwapNotes(); n != 0 {
		t.Fatalf("%d swap notes for non-transitions", n)
	}

	// A rejected deposit fails the swap terminally, with the safety claim
	// in the recorded reason and a note emitted.
	tWallet.walletTx.Rejected = true
	if !eng.applyDepositRejection(tCtx, sent) {
		t.Fatalf("rejected deposit not transitioned")
	}
	stored, _ := eng.db.IntentsSwap("sent")
	if stored.State != IntentsStateDepositFailed {
		t.Fatalf("state = %s, want %s", stored.State, IntentsStateDepositFailed)
	}
	if stored.RefundReason == "" {
		t.Fatalf("no reason recorded")
	}
	if !stored.Terminal() {
		t.Fatalf("DEPOSIT_FAILED record not terminal")
	}
	if n := drainSwapNotes(); n != 1 {
		t.Fatalf("%d swap notes for the rejection, want 1", n)
	}

	// The transition is not repeated for the already-failed record.
	if eng.applyDepositRejection(tCtx, stored) {
		t.Fatalf("terminal record transitioned again")
	}
}

// TestCheckQuoteBounds covers the accept-bound comparisons standing
// between a moved rate and a swap executed against terms the user never
// saw at preview: the guaranteed-output floor, and the committed input
// against the authorized input — the previewed ceiling for exact-output,
// the requested deposit amount for exact-input (a quote pricing more
// than the deposit will fund would park the swap underfunded).
func TestCheckQuoteBounds(t *testing.T) {
	ui := unitInfo(1e8)
	for _, tt := range []struct {
		name                         string
		minCommittedOut, minAtomsOut uint64
		committedIn, maxIn           uint64
		wantErr                      bool
	}{
		{name: "floor met", minCommittedOut: 100, minAtomsOut: 100},
		{name: "floor cleared", minCommittedOut: 101, minAtomsOut: 100},
		{name: "floor violated", minCommittedOut: 99, minAtomsOut: 100, wantErr: true},
		{name: "input at the bound", minCommittedOut: 100, minAtomsOut: 100, committedIn: 400, maxIn: 400},
		{name: "input under the bound", minCommittedOut: 100, minAtomsOut: 100, committedIn: 399, maxIn: 400},
		{name: "input exceeded", minCommittedOut: 100, minAtomsOut: 100, committedIn: 401, maxIn: 400, wantErr: true},
		{name: "both violated", minCommittedOut: 99, minAtomsOut: 100, committedIn: 401, maxIn: 400, wantErr: true},
	} {
		err := checkQuoteBounds(tt.minCommittedOut, tt.minAtomsOut, tt.committedIn, tt.maxIn, ui, ui)
		if (err != nil) != tt.wantErr {
			t.Errorf("%s: err = %v, wantErr = %v", tt.name, err, tt.wantErr)
		}
	}
}

func TestIntentsCaptureDepositFee(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)
	notes := subscribeNotes(rig)

	// A stub catalog endpoint prices BTC. The price is mutable so the
	// USD-backfill and no-repricing rules can be exercised; setPrice drops
	// the engine's cached catalog to force a refetch, which the TTL would
	// otherwise prevent.
	var priceMtx sync.Mutex
	price := 0.0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		priceMtx.Lock()
		defer priceMtx.Unlock()
		fmt.Fprintf(w, `[{"assetId":"nep141:btc.omft.near","decimals":8,"blockchain":"btc","symbol":"BTC","price":%f,"contractAddress":""}]`, price)
	}))
	defer srv.Close()
	client, err := intents.NewClient(&intents.Config{BaseURL: srv.URL}, tLogger)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	eng.client = client
	setPrice := func(p float64) {
		priceMtx.Lock()
		price = p
		priceMtx.Unlock()
		eng.catMtx.Lock()
		eng.catalog = nil
		eng.catMtx.Unlock()
	}
	// feeUSDAt mirrors usdValue's runtime float operations, so equality
	// checks are exact.
	feeUSDAt := func(fee uint64, price float64) float64 {
		return float64(fee) / float64(uint64(1e8)) * price
	}

	xcw, tWallet := newTWallet(0)
	rig.core.wallets[0] = xcw

	drainNotes := func() (n int) {
		for {
			select {
			case <-notes:
				n++
			default:
				return n
			}
		}
	}

	swap := testSwapRecord("addr", IntentsStateDepositSent)
	swap.DepositTxID = "deposittx"
	if err := eng.db.StoreIntentsSwap(swap); err != nil {
		t.Fatalf("seed: %v", err)
	}
	reload := func() *IntentsSwap {
		s, err := eng.db.IntentsSwap("addr")
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		return s
	}

	// No wallet record for the tx yet: nothing captured, nothing noted.
	eng.captureDepositFee(tCtx, reload())
	if fee := reload().DepositTxFee; fee != 0 {
		t.Fatalf("fee %d captured with no wallet tx record", fee)
	}
	if n := drainNotes(); n != 0 {
		t.Fatalf("%d notes for a no-op capture", n)
	}

	// The wallet reports a fee (an estimate, for an EVM-style wallet) while
	// no USD price is published: the fee is captured without a USD value.
	tWallet.walletTx = &txdb.WalletTransaction{ID: "deposittx", Fees: 300}
	eng.captureDepositFee(tCtx, reload())
	if s := reload(); s.DepositTxFee != 300 || s.USDDepositFee != 0 {
		t.Fatalf("priceless capture: fee %d, USD %f", s.DepositTxFee, s.USDDepositFee)
	}
	if n := drainNotes(); n != 1 {
		t.Fatalf("%d notes for a fee capture, wanted 1", n)
	}

	// A price appearing later backfills the missing USD value once.
	setPrice(60_000)
	eng.captureDepositFee(tCtx, reload())
	if s := reload(); s.USDDepositFee != feeUSDAt(300, 60_000) {
		t.Fatalf("USD not backfilled: %f", s.USDDepositFee)
	}
	if n := drainNotes(); n != 1 {
		t.Fatalf("%d notes for a USD backfill, wanted 1", n)
	}

	// An unchanged fee with a captured USD value is a no-op — the record
	// keeps the rate near the fee event, never repricing on price moves.
	setPrice(65_000)
	eng.captureDepositFee(tCtx, reload())
	if s := reload(); s.USDDepositFee != feeUSDAt(300, 60_000) {
		t.Fatalf("captured USD value repriced: %f", s.USDDepositFee)
	}
	if n := drainNotes(); n != 0 {
		t.Fatalf("%d notes for an unchanged fee", n)
	}

	// The wallet refines the fee with the receipt: re-captured and repriced
	// at the current rate.
	tWallet.walletTx.Fees = 250
	eng.captureDepositFee(tCtx, reload())
	if s := reload(); s.DepositTxFee != 250 || s.USDDepositFee != feeUSDAt(250, 65_000) {
		t.Fatalf("refined fee not captured: fee %d, USD %f", s.DepositTxFee, s.USDDepositFee)
	}
	if n := drainNotes(); n != 1 {
		t.Fatalf("%d notes for a fee refinement, wanted 1", n)
	}

	// A lookup error leaves the recorded fee alone.
	tWallet.walletTxErr = errors.New("test error")
	eng.captureDepositFee(tCtx, reload())
	if fee := reload().DepositTxFee; fee != 250 {
		t.Fatalf("fee changed on lookup error: %d", fee)
	}
	tWallet.walletTxErr = nil

	// A record with no deposit txid never queries the wallet.
	noTx := testSwapRecord("addr2", IntentsStateQuoted)
	if err := eng.db.StoreIntentsSwap(noTx); err != nil {
		t.Fatalf("seed: %v", err)
	}
	eng.captureDepositFee(tCtx, noTx)
	if s, _ := eng.db.IntentsSwap("addr2"); s.DepositTxFee != 0 {
		t.Fatalf("fee %d captured with no deposit txid", s.DepositTxFee)
	}
}

func TestIntentsStoreReconstructed(t *testing.T) {
	rig := newTestRig()
	defer rig.shutdown()
	eng := newTestIntentsEngine(rig)

	rebuilt := testSwapRecord("addr", IntentsStateDepositSent)
	rebuilt.Reconstructed = true

	stored, err := eng.storeReconstructed(rebuilt)
	if err != nil || !stored {
		t.Fatalf("first store: stored=%v err=%v", stored, err)
	}

	// A live record is authoritative: a second reconstruction for the same
	// deposit address must not clobber it.
	live, _ := eng.db.IntentsSwap("addr")
	live.State = intents.StatusProcessing
	live.Reconstructed = false
	_ = eng.db.StoreIntentsSwap(live)

	stored, err = eng.storeReconstructed(rebuilt)
	if err != nil {
		t.Fatalf("second store: %v", err)
	}
	if stored {
		t.Fatalf("reconstruction clobbered a live record")
	}
	if got, _ := eng.db.IntentsSwap("addr"); got.State != intents.StatusProcessing || got.Reconstructed {
		t.Fatalf("live record modified: %+v", got)
	}
}

func TestIntentsDeadlines(t *testing.T) {
	if d := intentsDeadline(0); d != 2*time.Hour {
		t.Errorf("btc deadline %v", d)
	}
	if d := intentsDeadline(501); d != 45*time.Minute {
		t.Errorf("sol default deadline %v", d)
	}
}

// tReceiverWallet is a test wallet whose addresses hold several receivers.
type tReceiverWallet struct {
	*TXCWallet
	receivers *asset.AddressReceivers
	err       error
	asked     string
	// newAddr and newErr are what NewAddress gives; newCalls counts the
	// requests.
	newAddr  string
	newErr   error
	newCalls int
}

func (w *tReceiverWallet) AddressReceivers(address string) (*asset.AddressReceivers, error) {
	w.asked = address
	return w.receivers, w.err
}

func (w *tReceiverWallet) NewAddress() (string, error) {
	w.newCalls++
	return w.newAddr, w.newErr
}

// TestIntentsWalletAddress checks the address a swap names for a wallet: the
// held deposit address for a wallet with one kind of address, and for a
// wallet whose addresses hold several receivers the transparent receiver of
// a newly requested address, or of the held address when the wallet cannot
// give one. The full address of such a wallet is never named.
func TestIntentsWalletAddress(t *testing.T) {
	const unified, fresh, shielded, transparent = "u1both", "u1fresh", "u1shielded", "t1transparent"
	w, tw := newTWallet(133)
	w.address = unified

	// A wallet with one kind of address names the held address and is not
	// asked for another.
	if got, err := intentsWalletAddress(w, true); err != nil || got != unified {
		t.Fatalf("a wallet with one kind of address: %q, %v, want its deposit address", got, err)
	}
	if held := w.currentDepositAddress(); held != unified {
		t.Fatalf("a wallet with one kind of address now holds %q", held)
	}

	both := &asset.AddressReceivers{Receivers: []*asset.AddressReceiver{
		{Kind: asset.ReceiverShielded, Pool: "Ironwood", Address: shielded, Preferred: true},
		{Kind: asset.ReceiverTransparent, Pool: "Transparent", Address: transparent},
	}}
	lister := &tReceiverWallet{TXCWallet: tw, receivers: both, newAddr: unified}
	w.Wallet = lister

	// The wallet gives the held address again: its receivers are listed.
	if got, err := intentsWalletAddress(w, true); err != nil || got != transparent {
		t.Fatalf("a wallet with several receivers: %q, %v, want the transparent receiver", got, err)
	}
	if lister.newCalls != 1 || lister.asked != unified {
		t.Fatalf("%d address requests, listed %q, want one request and the receivers of %q", lister.newCalls, lister.asked, unified)
	}

	// The wallet gives a new address: it is listed and held.
	lister.newAddr = fresh
	if got, err := intentsWalletAddress(w, true); err != nil || got != transparent {
		t.Fatalf("a new address: %q, %v, want the transparent receiver", got, err)
	}
	if lister.asked != fresh {
		t.Fatalf("the receivers of %q were listed, want those of the new address", lister.asked)
	}
	if held := w.currentDepositAddress(); held != fresh {
		t.Fatalf("the deposit address held after the request is %q, want %q", held, fresh)
	}

	// A transparent address is listed like any other and is its own
	// transparent receiver.
	lister.newAddr = transparent
	lister.receivers = &asset.AddressReceivers{Receivers: []*asset.AddressReceiver{
		{Kind: asset.ReceiverTransparent, Pool: "Transparent", Address: transparent, Preferred: true},
	}}
	if got, err := intentsWalletAddress(w, true); err != nil || got != transparent {
		t.Fatalf("a transparent deposit address: %q, %v", got, err)
	}
	if lister.asked != transparent {
		t.Fatalf("the receivers of %q were listed, want those of the transparent address", lister.asked)
	}

	lister.newAddr = unified
	lister.receivers = &asset.AddressReceivers{Receivers: []*asset.AddressReceiver{
		{Kind: asset.ReceiverShielded, Pool: "Ironwood", Address: shielded, Preferred: true},
	}}
	if got, err := intentsWalletAddress(w, true); err == nil {
		t.Fatalf("an address with no transparent receiver gave %q, want an error", got)
	}

	listErr := errors.New("test listing error")
	lister.receivers, lister.err = nil, listErr
	if got, err := intentsWalletAddress(w, true); !errors.Is(err, listErr) {
		t.Fatalf("a failed listing: %q, %v, want the wallet's error", got, err)
	}
	lister.receivers, lister.err = both, nil

	// A wallet that is not connected cannot give an address and is not
	// asked: the address core holds is listed.
	w.hookedUp = false
	w.address = unified
	lister.asked, lister.newCalls = "", 0
	if got, err := intentsWalletAddress(w, true); err != nil || got != transparent {
		t.Fatalf("an unconnected wallet with a held address: %q, %v", got, err)
	}
	if lister.newCalls != 0 || lister.asked != unified {
		t.Fatalf("an unconnected wallet: %d address requests, listed %q", lister.newCalls, lister.asked)
	}
	// With no address held it fails, and nothing is listed.
	w.address = ""
	lister.asked = ""
	if got, err := intentsWalletAddress(w, true); err == nil {
		t.Fatalf("an unconnected wallet with no held address gave %q, want an error", got)
	}
	if lister.asked != "" {
		t.Fatalf("an unconnected wallet with no held address listed the receivers of %q", lister.asked)
	}
	w.hookedUp = true

	// A connected wallet whose request fails falls back to the held address.
	addrErr := errors.New("test address error")
	w.address = unified
	lister.newAddr, lister.newErr, lister.asked = "", addrErr, ""
	if got, err := intentsWalletAddress(w, true); err != nil || got != transparent {
		t.Fatalf("a failed request with a held address: %q, %v", got, err)
	}
	if lister.asked != unified {
		t.Fatalf("a failed request listed %q, want the held address", lister.asked)
	}
	// With no address held the wallet's error fails the swap, and nothing is
	// listed.
	w.address = ""
	lister.asked = ""
	if got, err := intentsWalletAddress(w, true); !errors.Is(err, addrErr) {
		t.Fatalf("a failed request with no held address: %q, %v, want the wallet's error", got, err)
	}
	if lister.asked != "" {
		t.Fatalf("the receivers of %q were listed after a failed address request", lister.asked)
	}

	// A wallet with one kind of address and none held is asked for one.
	w.Wallet = tw
	tw.addrErr = addrErr
	if got, err := intentsWalletAddress(w, true); !errors.Is(err, addrErr) {
		t.Fatalf("a wallet with one kind of address and none held: %q, %v, want the wallet's error", got, err)
	}
	tw.addrErr = nil

	// A preview names the transparent receiver of the held address and does
	// not ask the wallet for a new one.
	w.Wallet = lister
	w.address = unified
	lister.newAddr, lister.newErr, lister.newCalls, lister.asked = fresh, nil, 0, ""
	if got, err := intentsWalletAddress(w, false); err != nil || got != transparent {
		t.Fatalf("a preview with a held address: %q, %v, want the transparent receiver", got, err)
	}
	if lister.newCalls != 0 || lister.asked != unified {
		t.Fatalf("a preview with a held address: %d address requests, listed %q", lister.newCalls, lister.asked)
	}
	if held := w.currentDepositAddress(); held != unified {
		t.Fatalf("a preview changed the held address to %q", held)
	}
	// With no address held, a preview asks for one, which is then held.
	w.address = ""
	if got, err := intentsWalletAddress(w, false); err != nil || got != transparent {
		t.Fatalf("a preview with no held address: %q, %v", got, err)
	}
	if lister.newCalls != 1 || lister.asked != fresh {
		t.Fatalf("a preview with no held address: %d address requests, listed %q", lister.newCalls, lister.asked)
	}
	if held := w.currentDepositAddress(); held != fresh {
		t.Fatalf("the deposit address held after a preview's request is %q, want %q", held, fresh)
	}
}

// TestIntentsQuoteRequestAddresses checks that a quote request names the
// transparent receiver of a wallet with several receivers in both roles: as
// the refund address when the wallet is the origin, and as the recipient when
// it is the destination. Only the quote for a swap asks the wallet for a new
// address; a preview names the held one.
func TestIntentsQuoteRequestAddresses(t *testing.T) {
	const unified, transparent, plain = "u1both", "t1transparent", "bc1plain"
	zecWallet, zecTW := newTWallet(133)
	zecWallet.address = unified
	zecTW.info.UnitInfo = *unitInfo(1e8)
	lister := &tReceiverWallet{TXCWallet: zecTW, newAddr: unified, receivers: &asset.AddressReceivers{
		Receivers: []*asset.AddressReceiver{
			{Kind: asset.ReceiverShielded, Pool: "Ironwood", Address: "u1shielded", Preferred: true},
			{Kind: asset.ReceiverTransparent, Pool: "Transparent", Address: transparent},
		},
	}}
	zecWallet.Wallet = lister
	btcWallet, btcTW := newTWallet(0)
	btcWallet.address = plain
	btcTW.info.UnitInfo = *unitInfo(1e8)

	zecTok := &intents.Token{AssetID: "nep141:zec.omft.near", Decimals: 8, Blockchain: "zec"}
	btcTok := &intents.Token{AssetID: "nep141:btc.omft.near", Decimals: 8, Blockchain: "btc"}
	rig := newTestRig()
	defer rig.shutdown()
	c := rig.core

	for _, dry := range []bool{true, false} {
		for _, exactOutput := range []bool{false, true} {
			desc := fmt.Sprintf("dry %t, exact output %t", dry, exactOutput)
			lister.newCalls = 0
			req, err := c.intentsQuoteRequest(dry, exactOutput, zecTok, btcTok, zecWallet, btcWallet, 1e8, 0)
			if err != nil {
				t.Fatalf("selling ZEC (%s): %v", desc, err)
			}
			if req.RefundTo != transparent || req.Recipient != plain {
				t.Fatalf("selling ZEC (%s): refund to %q, recipient %q", desc, req.RefundTo, req.Recipient)
			}
			req, err = c.intentsQuoteRequest(dry, exactOutput, btcTok, zecTok, btcWallet, zecWallet, 1e8, 0)
			if err != nil {
				t.Fatalf("buying ZEC (%s): %v", desc, err)
			}
			if req.RefundTo != plain || req.Recipient != transparent {
				t.Fatalf("buying ZEC (%s): refund to %q, recipient %q", desc, req.RefundTo, req.Recipient)
			}
			want := 2
			if dry {
				want = 0
			}
			if lister.newCalls != want {
				t.Fatalf("%s: %d address requests, want %d", desc, lister.newCalls, want)
			}
		}
	}
	// A preview with no address held asks for one.
	zecWallet.address = ""
	lister.newCalls = 0
	req, err := c.intentsQuoteRequest(true, false, zecTok, btcTok, zecWallet, btcWallet, 1e8, 0)
	if err != nil || req.RefundTo != transparent || lister.newCalls != 1 {
		t.Fatalf("a preview with no held address: %+v, %v, %d address requests", req, err, lister.newCalls)
	}
}

// TestIntentsSwapAddressStored checks that a deposit address which a quote
// request changed is stored and announced in a wallet state note, as one
// asked for through NewDepositAddress is, and that a request which changes
// no address does neither.
func TestIntentsSwapAddressStored(t *testing.T) {
	const zecID = 133
	const old, transparent, plain = "u1old", "t1transparent", "bc1plain"
	rig := newTestRig()
	defer rig.shutdown()
	c := rig.core
	zecWallet, zecTW := newTWallet(zecID)
	zecWallet.address = old
	zecTW.info.UnitInfo = *unitInfo(1e8)
	lister := &tReceiverWallet{TXCWallet: zecTW, newAddr: old, receivers: &asset.AddressReceivers{
		Receivers: []*asset.AddressReceiver{
			{Kind: asset.ReceiverShielded, Pool: "Ironwood", Address: "u1shielded", Preferred: true},
			{Kind: asset.ReceiverTransparent, Pool: "Transparent", Address: transparent},
		},
	}}
	zecWallet.Wallet = lister
	btcWallet, btcTW := newTWallet(0)
	btcWallet.address = plain
	btcTW.info.UnitInfo = *unitInfo(1e8)
	zecTok := &intents.Token{AssetID: "nep141:zec.omft.near", Decimals: 8, Blockchain: "zec"}
	btcTok := &intents.Token{AssetID: "nep141:btc.omft.near", Decimals: 8, Blockchain: "btc"}

	feed := c.NotificationFeed()
	defer feed.ReturnFeed()
	// announced drains the feed and returns the deposit addresses that
	// wallet state notes carried for the Zcash wallet.
	announced := func() (addrs []string) {
		for {
			select {
			case n := <-feed.C:
				if note, is := n.(*WalletStateNote); is && note.Wallet.AssetID == zecID {
					addrs = append(addrs, note.Wallet.Address)
				}
			default:
				return addrs
			}
		}
	}
	var stored int
	// check makes one quote request and compares what it stored and
	// announced for the Zcash wallet with want, nil for nothing.
	check := func(desc string, dry, sellZEC bool, wantErr error, want []string) {
		t.Helper()
		origin, dest, originWallet, destWallet := zecTok, btcTok, zecWallet, btcWallet
		if !sellZEC {
			origin, dest, originWallet, destWallet = btcTok, zecTok, btcWallet, zecWallet
		}
		_, err := c.intentsQuoteRequest(dry, false, origin, dest, originWallet, destWallet, 1e8, 0)
		if !errors.Is(err, wantErr) {
			t.Fatalf("%s: error %v, want %v", desc, err, wantErr)
		}
		all := rig.db.storedWalletAddrs(zecID)
		if got := all[stored:]; !slices.Equal(got, want) {
			t.Fatalf("%s: stored %q, want %q", desc, got, want)
		}
		stored = len(all)
		if got := announced(); !slices.Equal(got, want) {
			t.Fatalf("%s: announced %q, want %q", desc, got, want)
		}
		if len(want) > 0 {
			if held := zecWallet.currentDepositAddress(); held != want[len(want)-1] {
				t.Fatalf("%s: the wallet holds %q", desc, held)
			}
		}
		if others := rig.db.storedWalletAddrs(0); len(others) != 0 {
			t.Fatalf("%s: stored %q for the wallet with one kind of address", desc, others)
		}
	}

	// A swap for which the wallet gives the held address again changes
	// nothing.
	check("the held address again", false, true, nil, nil)
	// A preview does not ask, whatever the wallet would give.
	lister.newAddr = "u1first"
	check("a preview", true, true, nil, nil)
	if held := zecWallet.currentDepositAddress(); held != old {
		t.Fatalf("a preview changed the held address to %q", held)
	}
	// A swap that is given a new address stores and announces it, in either
	// role of the wallet, and once.
	check("a swap selling", false, true, nil, []string{"u1first"})
	check("the same address for the next swap", false, true, nil, nil)
	lister.newAddr = "u1second"
	check("a swap buying", false, false, nil, []string{"u1second"})
	// The address is the wallet's whether or not it could be stored, so the
	// request does not fail and the address is announced.
	rig.db.walletAddrMtx.Lock()
	rig.db.setWalletAddrErr = errTest
	rig.db.walletAddrMtx.Unlock()
	lister.newAddr = "u1third"
	check("a failure to store", false, true, nil, []string{"u1third"})
	rig.db.walletAddrMtx.Lock()
	rig.db.setWalletAddrErr = nil
	rig.db.walletAddrMtx.Unlock()
	// A request that fails after the wallet gave a new address leaves the
	// wallet holding it, so it is stored and announced all the same.
	listErr := errors.New("no listing")
	lister.newAddr, lister.err = "u1fourth", listErr
	check("a failed listing", false, true, listErr, []string{"u1fourth"})
	lister.err = nil
	// A preview with no address held asks for one, which becomes the
	// wallet's deposit address like any other.
	zecWallet.mtx.Lock()
	zecWallet.address = ""
	zecWallet.mtx.Unlock()
	lister.newAddr = "u1fifth"
	check("a preview with no address held", true, true, nil, []string{"u1fifth"})
}

// TestIntentsTokenResolution covers resolveIntentsAsset and
// verifyQuoteAsset for chain natives and registered tokens, using a
// catalog fetched from a stub tokens endpoint.
func TestIntentsTokenResolution(t *testing.T) {
	const polID = 966
	usdcPolygonID, _ := util.BipSymbolID("usdc.polygon")
	// Mixed case on one side, to prove contract matching is case-folded.
	const contract = "0xDb7d6ab1f17c6b31909aE466702703dAEf9269cf"
	const nativeIntentsID = "nep245:v2_1.omni.hot.tg:137_111"
	usdcIntentsID := "nep141:pol-" + strings.ToLower(contract) + ".omft.near"

	asset.Register(polID, &tDriver{decodedCoinID: "pol-coin", winfo: tWalletInfo}, true)
	asset.RegisterToken(usdcPolygonID, &util.Token{
		NetworkID:  polID,
		Name:       "USDC",
		AssetClass: util.AssetClassCash,
		UnitInfo:   util.UnitInfo{Conventional: util.Denomination{Unit: "USDC", ConversionFactor: 1e6}},
	}, &asset.WalletDefinition{}, map[util.Network]string{util.Simnet: contract}, true)
	asset.SetNetwork(util.Simnet)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[
			{"assetId":%q,"decimals":18,"blockchain":"pol","symbol":"POL","contractAddress":""},
			{"assetId":%q,"decimals":6,"blockchain":"pol","symbol":"USDC","contractAddress":%q}
		]`, nativeIntentsID, usdcIntentsID, contract)
	}))
	defer srv.Close()
	client, err := intents.NewClient(&intents.Config{BaseURL: srv.URL}, tLogger)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	cat, err := client.Catalog(tCtx)
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}

	if tok := resolveIntentsAsset(cat, polID); tok == nil || tok.AssetID != nativeIntentsID {
		t.Fatalf("native resolution = %+v", tok)
	}
	if tok := resolveIntentsAsset(cat, usdcPolygonID); tok == nil || tok.AssetID != usdcIntentsID {
		t.Fatalf("token resolution = %+v", tok)
	}
	if tok := resolveIntentsAsset(cat, 12345); tok != nil {
		t.Fatalf("unknown asset resolved to %+v", tok)
	}

	if err := verifyQuoteAsset(cat, nativeIntentsID, polID); err != nil {
		t.Errorf("native echo rejected: %v", err)
	}
	if err := verifyQuoteAsset(cat, usdcIntentsID, usdcPolygonID); err != nil {
		t.Errorf("token echo rejected: %v", err)
	}
	// A native echo for a token request (or vice versa) must fail: that is
	// exactly the redirect verifyQuoteAssets exists to catch.
	if err := verifyQuoteAsset(cat, nativeIntentsID, usdcPolygonID); err == nil {
		t.Error("native echo accepted for token request")
	}
	if err := verifyQuoteAsset(cat, usdcIntentsID, polID); err == nil {
		t.Error("token echo accepted for native request")
	}
	if err := verifyQuoteAsset(cat, "nep141:unknown.omft.near", polID); err == nil {
		t.Error("unknown echo accepted")
	}

	if chainID := intentsChainID(usdcPolygonID); chainID != polID {
		t.Errorf("intentsChainID(token) = %d", chainID)
	}
}
