// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package xrp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/txdb"
)

// The same ledger close as API version 1 (date, seconds since the Ripple
// epoch) and version 2 (close_time_iso) report it, taken from one mainnet
// ledger.
const (
	testCloseDate = 850915331
	testCloseISO  = "2026-12-18T13:22:11Z"
)

func testCloseUnix(t *testing.T) uint64 {
	t.Helper()
	ct, err := time.Parse(time.RFC3339, testCloseISO)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(ct.Unix())
}

func TestCloseTime(t *testing.T) {
	want := testCloseUnix(t)
	tests := []struct {
		name string
		tr   txResult
		want uint64
	}{
		{"iso", txResult{CloseTimeISO: testCloseISO}, want},
		{"date", txResult{Date: testCloseDate}, want},
		{"iso wins", txResult{CloseTimeISO: testCloseISO, Date: 1}, want},
		{"bad iso falls back to date", txResult{CloseTimeISO: "garbage", Date: testCloseDate}, want},
		{"neither", txResult{}, 0},
	}
	for _, tt := range tests {
		if got := tt.tr.closeTime(); got != tt.want {
			t.Errorf("%s: closeTime() = %d, want %d", tt.name, got, tt.want)
		}
	}
}

// A tx answer in the version 1 shape, as the RPC client requests it, carries
// the close time only as date.
func TestTxResultV1DateDecodes(t *testing.T) {
	raw := `{"hash":"00A0","ledger_index":109073033,"validated":true,"date":850915331,"TransactionType":"Payment"}`
	var tr txResult
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		t.Fatal(err)
	}
	if got, want := tr.closeTime(), testCloseUnix(t); got != want {
		t.Fatalf("closeTime() = %d, want %d", got, want)
	}
}

// A TrustSet the wallet sent sits pending with no time. Confirming it through
// the tx lookup must record the ledger's close time; a record confirmed
// without one is shown as pending and sorted as the newest activity.
func TestCheckPendingTxsRecordsCloseTime(t *testing.T) {
	const txID = "7777000000000000000000000000000000000000000000000000000000000007"
	w, tw, m, _ := externalTrustSetRig(t)
	m.handle("tx", func(json.RawMessage) (any, *rpcError) {
		return map[string]any{
			"status":          "success",
			"hash":            txID,
			"validated":       true,
			"ledger_index":    uint64(300),
			"date":            uint64(testCloseDate),
			"TransactionType": "TrustSet",
			"meta":            map[string]any{"TransactionResult": "tesSUCCESS"},
		}, nil
	})
	if err := w.txDB.StoreTx(&txdb.WalletTransaction{
		Type: txdb.ApproveToken, ID: txID, Fees: 12, NetworkID: BipID, AssetID: tw.assetID,
	}); err != nil {
		t.Fatal(err)
	}

	w.checkPendingTxs(context.Background())

	stored, err := w.txDB.GetTx(txID)
	if err != nil || stored == nil {
		t.Fatalf("GetTx: %v, %v", stored, err)
	}
	if !stored.Confirmed || stored.BlockNumber != 300 {
		t.Fatalf("stored confirmed %v at %d, want confirmed at 300", stored.Confirmed, stored.BlockNumber)
	}
	if want := testCloseUnix(t); stored.Timestamp != want {
		t.Fatalf("Timestamp = %d, want the ledger close time %d", stored.Timestamp, want)
	}
}

// A record already confirmed at the event's ledger but missing its close time
// takes the time from the websocket event; one that has a time keeps it.
func TestObservedTxFillsMissingCloseTime(t *testing.T) {
	const (
		noTimeID  = "8888000000000000000000000000000000000000000000000000000000000008"
		hasTimeID = "9999000000000000000000000000000000000000000000000000000000000009"
		priorTime = 1_700_000_000
	)
	w, tw, _, _ := externalTrustSetRig(t)
	for _, wt := range []*txdb.WalletTransaction{
		{Type: txdb.ApproveToken, ID: noTimeID, Amount: trustlineLimitAtomic, Fees: 12, NetworkID: BipID, AssetID: tw.assetID,
			BlockNumber: 500, Confirmed: true},
		{Type: txdb.ApproveToken, ID: hasTimeID, Amount: trustlineLimitAtomic, Fees: 12, NetworkID: BipID, AssetID: tw.assetID,
			BlockNumber: 501, Confirmed: true, Timestamp: priorTime},
	} {
		if err := w.txDB.StoreTx(wt); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		id     string
		ledger uint64
		want   uint64
	}{
		{noTimeID, 500, testCloseUnix(t)},
		{hasTimeID, 501, priorTime},
	} {
		tr := trustSetTx(w.address, tw.issuerAddr, c.id, fullLimit, c.ledger)
		tr.CloseTimeISO = testCloseISO
		w.processObservedTransaction(tr, txMeta{TransactionResult: "tesSUCCESS"}, c.ledger)
		stored, err := w.txDB.GetTx(c.id)
		if err != nil || stored == nil {
			t.Fatalf("GetTx %s: %v, %v", c.id, stored, err)
		}
		if stored.Timestamp != c.want {
			t.Errorf("%s: Timestamp = %d, want %d", c.id, stored.Timestamp, c.want)
		}
	}
}

// The account scan's version 1 entries carry date, not close_time_iso. A row
// stored from one must carry the ledger's close time, not the time of the
// scan.
func TestScanRecordsLedgerCloseTime(t *testing.T) {
	const txID = "AAAA00000000000000000000000000000000000000000000000000000000000A"
	w, tw, m, _ := externalTrustSetRig(t)
	m.handle("account_tx", func(_ json.RawMessage) (any, *rpcError) {
		return map[string]any{
			"status": "success",
			"transactions": []any{
				map[string]any{
					"tx": map[string]any{
						"hash":            txID,
						"TransactionType": "TrustSet",
						"Account":         w.address,
						"Fee":             "12",
						"ledger_index":    uint64(51),
						"date":            uint64(testCloseDate),
						"LimitAmount": map[string]any{
							"currency": TokenUSDC.Currency,
							"issuer":   tw.issuerAddr,
							"value":    "0",
						},
					},
					"meta":         map[string]any{"TransactionResult": "tesSUCCESS"},
					"validated":    true,
					"ledger_index": uint64(51),
				},
			},
		}, nil
	})
	w.lastScannedLedger.Store(50)
	w.tipMtx.Lock()
	w.tip = 50
	w.tipMtx.Unlock()

	w.handleValidatedTip(context.Background(), 51)

	stored, err := w.txDB.GetTx(txID)
	if err != nil || stored == nil {
		t.Fatalf("GetTx: %v, %v", stored, err)
	}
	if want := testCloseUnix(t); stored.Timestamp != want {
		t.Fatalf("Timestamp = %d, want the ledger close time %d", stored.Timestamp, want)
	}
}
