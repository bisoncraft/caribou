//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
)

// TestRheaDisplay checks the fields an operation carries for display. USDC
// on BNB Smart Chain has 18 decimals at the swap service and 6 in the wallet,
// and ETH 18 at the service and 9 in the wallet (gwei).
func TestRheaDisplay(t *testing.T) {
	bscUSDC, _ := util.BipSymbolID("usdc.bnb")
	const ethID = 60
	units := map[uint32]util.UnitInfo{
		bscUSDC: {AtomicUnit: "micro", Conventional: util.Denomination{Unit: "USDC", ConversionFactor: 1e6}},
		ethID:   {AtomicUnit: "gwei", Conventional: util.Denomination{Unit: "ETH", ConversionFactor: 1e9}},
	}
	prev := rheaAssetUnits
	rheaAssetUnits = func(id uint32) (util.UnitInfo, error) {
		ui, ok := units[id]
		if !ok {
			return util.UnitInfo{}, fmt.Errorf("unknown asset %d", id)
		}
		return ui, nil
	}
	t.Cleanup(func() { rheaAssetUnits = prev })

	d18, d6, x12 := uint8(18), uint8(6), uint8(12)
	now := time.Now()

	supply := &RheaOp{ID: "s", Kind: db.RheaOpSupply, State: db.RheaStateSupplied, WalletAssetID: bscUSDC,
		ServiceDecimals: &d18, TokenDecimals: &d6,
		Leg: &db.RheaLeg{AmountIn: "2500000000000000000000"}}
	// The payout's delivered amount is in the service's units for ETH.
	payout := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, State: db.RheaStateWithdrawn, WalletAssetID: ethID,
		Amount: "1000000000", ServiceDecimals: &d18, TokenDecimals: &d6, ExtraDecimals: &x12,
		Leg:   &db.RheaLeg{Delivered: "500000000000000000"},
		Split: &db.RheaInterestSplit{Interest: "4100000000000000000", SplitAt: &now}}
	// Not delivered yet: no wallet amount, only the market amount.
	pending := &RheaOp{ID: "p", Kind: db.RheaOpWithdraw, State: db.RheaStateDelivering, WalletAssetID: ethID,
		Amount: "1000000000", ServiceDecimals: &d18, TokenDecimals: &d6, Leg: &db.RheaLeg{}}
	// Stored before decimals were kept: no amount, never a guessed scale.
	legacy := &RheaOp{ID: "l", Kind: db.RheaOpSupply, State: db.RheaStateSupplied, WalletAssetID: bscUSDC,
		Leg: &db.RheaLeg{AmountIn: "2500000000000000000000"}}
	// A split without the extra decimals that scale it.
	noExtra := &RheaOp{ID: "n", Kind: db.RheaOpWithdraw, State: db.RheaStateWithdrawn, WalletAssetID: bscUSDC,
		ServiceDecimals: &d18, Leg: &db.RheaLeg{Delivered: "1"},
		Split: &db.RheaInterestSplit{Interest: "4100000000000000000", SplitAt: &now}}
	stampDisplay([]*RheaOp{supply, payout, pending, legacy, noExtra})

	for _, tt := range []struct {
		op                   *RheaOp
		atoms, interest, out string
	}{
		{supply, "2500000000", "", db.RheaOutcomeDone},
		{payout, "500000000", "4100000", db.RheaOutcomeDone},
		{pending, "", "", db.RheaOutcomeActive},
		{legacy, "", "", db.RheaOutcomeDone},
		// 1 wei of USDC at the service is below one wallet atom.
		{noExtra, "0", "", db.RheaOutcomeDone},
	} {
		if tt.op.WalletAtoms != tt.atoms || tt.op.InterestToken != tt.interest || tt.op.Outcome != tt.out {
			t.Errorf("%s: atoms %q interest %q outcome %q, want %q %q %q", tt.op.ID,
				tt.op.WalletAtoms, tt.op.InterestToken, tt.op.Outcome, tt.atoms, tt.interest, tt.out)
		}
	}
}

// TestRheaDisplayOutcome checks the outcome the UI shows for each state.
func TestRheaDisplayOutcome(t *testing.T) {
	for _, tt := range []struct {
		kind, state string
		dismissed   bool
		inferred    bool
		want        string
	}{
		{db.RheaOpSupply, IntentsStateDepositSent, false, false, db.RheaOutcomeActive},
		{db.RheaOpSupply, db.RheaStateSupplied, false, false, db.RheaOutcomeDone},
		{db.RheaOpSupply, db.RheaStatePartial, false, false, db.RheaOutcomePartial},
		{db.RheaOpSupply, db.RheaStateStranded, false, false, db.RheaOutcomeStranded},
		{db.RheaOpSupply, intents.StatusRefunded, false, false, db.RheaOutcomeFailed},
		{db.RheaOpSupply, IntentsStateExpired, false, false, db.RheaOutcomeFailed},
		// An expiry inferred from a quote whose deposit may have gone out
		// is followed, and one never reported ends unconfirmed.
		{db.RheaOpSupply, IntentsStateExpired, false, true, db.RheaOutcomeActive},
		{db.RheaOpSupply, db.RheaStateDeliveryUnresolved, true, false, db.RheaOutcomeDismissed},
		{db.RheaOpWithdraw, db.RheaStateDelivering, false, false, db.RheaOutcomeActive},
		{db.RheaOpWithdraw, db.RheaStateWithdrawn, false, false, db.RheaOutcomeDone},
		{db.RheaOpWithdraw, db.RheaStateWithdrawnFromAccount, false, false, db.RheaOutcomeDone},
		// A refunded withdrawal waits for the refund's attribution.
		{db.RheaOpWithdraw, intents.StatusRefunded, false, false, db.RheaOutcomeActive},
		{db.RheaOpWithdraw, intents.StatusFailed, false, false, db.RheaOutcomeFailed},
		{db.RheaOpWithdraw, db.RheaStateNotExecuted, false, false, db.RheaOutcomeFailed},
		{db.RheaOpWithdraw, db.RheaStateExecFailed, false, false, db.RheaOutcomeFailed},
		// A terminal state inferred locally can still be superseded.
		{db.RheaOpWithdraw, intents.StatusFailed, false, true, db.RheaOutcomeActive},
		{db.RheaOpSweep, db.RheaStateWithdrawn, false, false, db.RheaOutcomeDone},
	} {
		op := &RheaOp{Kind: tt.kind, State: tt.state, Leg: &db.RheaLeg{Inferred: tt.inferred}}
		if tt.dismissed {
			op.Dismissal = &db.RheaDismissal{}
		}
		if got := op.DisplayOutcome(); got != tt.want {
			t.Errorf("%s %s (dismissed %t, inferred %t): %s, want %s", tt.kind, tt.state, tt.dismissed, tt.inferred, got, tt.want)
		}
	}
	op := &RheaOp{Kind: db.RheaOpSupply, State: IntentsStateExpired, Leg: &db.RheaLeg{Unconfirmed: true}}
	if got := op.DisplayOutcome(); got != db.RheaOutcomeUnconfirmed {
		t.Errorf("unconfirmed supply: %s", got)
	}
}

// TestRheaTransitCoins checks that a withdrawal or sweep on its way is
// served in whole coins of the market token, scaled by the operation's own
// token decimals, with no reading of the market at all, and with no amount
// without those decimals.
func TestRheaTransitCoins(t *testing.T) {
	const mca, token = "m.multica.near", "usdc.token"
	six, eighteen := uint8(6), uint8(18)
	ids := map[string]bool{"id": true}
	op := func(id, kind, amount string, dec *uint8) *RheaOp {
		return &RheaOp{ID: id, Kind: kind, State: db.RheaStateDelivering, Identity: "id", MCA: mca, TokenID: token,
			WalletAssetID: 60, Amount: amount, TokenDecimals: dec, Leg: &db.RheaLeg{}}
	}
	ops := []*RheaOp{
		op("w6", db.RheaOpWithdraw, "100000000", &six),
		op("w18", db.RheaOpWithdraw, "100500000000000000000", &eighteen),
		op("s6", db.RheaOpSweep, "1", &six),
		op("legacy", db.RheaOpWithdraw, "100000000", nil),
	}
	want := map[string]string{"w6": "100", "w18": "100.5", "s6": "0.000001", "legacy": ""}
	rows := transitRows(ops, mca, token, ids, 0)
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for _, r := range rows {
		if r.Unit != "coins" || r.Amount != want[r.OpID] {
			t.Errorf("%s: %q %s, want %q coins", r.OpID, r.Amount, r.Unit, want[r.OpID])
		}
	}
	for _, tt := range []struct {
		amount string
		dec    *uint8
		want   string
	}{{"0", &six, "0"}, {"-5", &six, ""}, {"x", &six, ""}, {"", &six, ""}, {"7", nil, ""}, {"1000000", &six, "1"}} {
		if got := tokenCoins(tt.amount, tt.dec); got != tt.want {
			t.Errorf("tokenCoins(%q): %q, want %q", tt.amount, got, tt.want)
		}
	}
}
