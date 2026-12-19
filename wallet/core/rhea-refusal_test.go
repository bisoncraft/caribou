//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// notAdmittedFor reports whether err is a not-admitted refusal whose
// admission codes include code.
func notAdmittedFor(err error, code string) bool {
	d := RheaErrorDetailsOf(err)
	return errorHasCode(err, rheaNotAdmittedErr) && d != nil && slices.Contains(d.Admission, code)
}

// wantDetails checks a refusal's code and its details.
func wantDetails(t *testing.T, what string, err error, code int, want RheaErrorDetails) {
	t.Helper()
	if !errorHasCode(err, code) || !RheaRefusal(err) {
		t.Fatalf("%s: %v, want a refusal with code %d", what, err, code)
	}
	d := RheaErrorDetailsOf(err)
	if d == nil {
		t.Fatalf("%s: no details", what)
	}
	got, _ := json.Marshal(d)
	exp, _ := json.Marshal(&want)
	if string(got) != string(exp) {
		t.Fatalf("%s: details %s, want %s", what, got, exp)
	}
}

// setUSDCAsset edits the rig's USDC market view.
func (r *withdrawRig) setUSDCAsset(t *testing.T, edit func(a map[string]any)) {
	t.Helper()
	key := `{"token_id":"` + usdcTokenForTest + `"}`
	orig := string(r.chain.views[rhea.Mainnet.Burrow+" get_asset "+rheaCanonArgs(t, []byte(key))])
	var a map[string]any
	if err := json.Unmarshal([]byte(orig), &a); err != nil {
		t.Fatalf("asset view %q: %v", orig, err)
	}
	edit(a)
	b, _ := json.Marshal(a)
	r.chain.setView(rhea.Mainnet.Burrow, "get_asset", key, string(b))
}

// setUSDCAvailable leaves internal (18-decimal) units free in the USDC
// market by borrowing the rest of its supply.
func (r *withdrawRig) setUSDCAvailable(t *testing.T, internal string) {
	r.setUSDCAsset(t, func(a map[string]any) {
		supplied, _ := new(big.Int).SetString(a["supplied"].(map[string]any)["balance"].(string), 10)
		free, _ := new(big.Int).SetString(internal, 10)
		a["reserved"], a["prot_fee"], a["margin_pending_debt"] = "0", "0", "0"
		if md, ok := a["margin_debt"].(map[string]any); ok {
			md["balance"] = "0"
		}
		a["borrowed"].(map[string]any)["balance"] = new(big.Int).Sub(supplied, free).String()
	})
}

// setSupplied sets the MCA's plain supplied USDC, in internal units.
func (r *withdrawRig) setSupplied(internal string) {
	r.chain.setView(rhea.Mainnet.Burrow, "get_account_all_positions", `{"account_id":"`+rheaTestMCA+`"}`,
		`{"account_id":"`+rheaTestMCA+`","supplied":[{"token_id":"`+usdcTokenForTest+`","balance":"`+internal+`","shares":"1"}],"positions":{}}`)
}

// lowNEAR leaves the MCA 0.005 NEAR unlocked: too little for a sweep out.
func (r *withdrawRig) lowNEAR() {
	r.chain.accounts[rheaTestMCA] = &nearrpc.AccountView{Amount: "5000000000000000000000", StorageUsage: 494, BlockHash: rheaTestBlockHash}
}

// TestRheaTakeOutRefusals pins the codes and figures of the withdrawal and
// sweep refusals: the least amount (the largest of 50 × fee, one base unit
// and the swap service's minimum, with a withdrawal's fee added), a least
// amount above what the balance or the pool lets out, the fee above the
// fixed cap, a closed pool, a supply still arriving, not admitted, busy,
// and too little NEAR, which a preview checks last and an execute checks
// before the binding quote.
func TestRheaTakeOutRefusals(t *testing.T) {
	t.Run("withdrawal least amount", func(t *testing.T) {
		r := newWithdrawRig(t)
		c := r.rig.core
		// The fee is 4750: the least amount leaving the lent balance is
		// 51 times it, for a net amount (237499 + 4750) or a gross one.
		_, err := c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "237499")
		wantDetails(t, "net", err, rheaAmountTooSmallErr, RheaErrorDetails{LeastAmount: "242250", LeastBy: RheaLeastByFee})
		_, err = c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "242249")
		wantDetails(t, "gross", err, rheaAmountTooSmallErr, RheaErrorDetails{LeastAmount: "242250", LeastBy: RheaLeastByFee})
		_, err = c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "4750")
		wantDetails(t, "the fee only", err, rheaAmountTooSmallErr, RheaErrorDetails{LeastAmount: "242250", LeastBy: RheaLeastByFee})
		if _, err := c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "242250"); err != nil {
			t.Fatalf("at the least amount: %v", err)
		}
		// The swap service's minimum, when above 50 × fee, sets it.
		r.mock.quoteRefusal = "Amount is too low for bridge, try at least 300000"
		_, err = c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "250000")
		wantDetails(t, "swap minimum", err, rheaAmountTooSmallErr, RheaErrorDetails{LeastAmount: "304750", LeastBy: RheaLeastBySwap})
	})
	t.Run("withdrawal least above the balance", func(t *testing.T) {
		r := newWithdrawRig(t)
		// 0.2 USDC lent: 199999 can leave (one unit of slack), less than
		// the least amount, whatever amount is asked.
		r.setSupplied("200000000000000000")
		for _, amt := range []string{"", "1000", "199999", "300000"} {
			_, err := r.rig.core.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, amt)
			wantDetails(t, "amount "+amt, err, rheaUnavailableErr,
				RheaErrorDetails{Reason: RheaLeastAboveBalance, LeastAmount: "242250", MaxAmount: "199999", LeastBy: RheaLeastByFee})
		}
	})
	t.Run("withdrawal least above the pool", func(t *testing.T) {
		r := newWithdrawRig(t)
		r.setUSDCAvailable(t, "200000000000000000")
		_, err := r.rig.core.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "pool", err, rheaUnavailableErr,
			RheaErrorDetails{Reason: RheaLeastAbovePool, LeastAmount: "242250", MaxAmount: "199999", LeastBy: RheaLeastByFee})
		// An amount lowered to what the pool has free says the pool
		// lowered it.
		r.setUSDCAvailable(t, "5000000000000000000")
		pv, err := r.rig.core.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "500000000")
		if err != nil || !pv.Lowered || pv.LoweredBy != RheaLoweredByPool {
			t.Fatalf("lowered by the pool: %+v, %v", pv, err)
		}
	})
	t.Run("withdrawal reasons", func(t *testing.T) {
		r := newWithdrawRig(t)
		c := r.rig.core
		// At 3000 USD per USDC the fee is worth far more than 2 USD.
		r.setRate("USDC", 3000)
		_, err := c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "fee cap", err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaFeeAboveCap})
		r.setRate("USDC", 1)
		r.setUSDCAsset(t, func(a map[string]any) { a["config"].(map[string]any)["can_withdraw"] = false })
		_, err = c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "closed", err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaPoolClosed})
	})
	t.Run("withdrawal not admitted", func(t *testing.T) {
		r := newWithdrawRig(t)
		acct, _ := r.rig.db.RheaAccount(rhea.Mainnet.AccountManager, 1, string(r.id))
		acct.FirstSeenTime = rheaTestBlockTime.Add(-time.Minute)
		_ = r.rig.db.StoreRheaAccount(acct)
		_, err := r.rig.core.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "window", err, rheaNotAdmittedErr, RheaErrorDetails{Admission: []string{RheaAdmitWindow}})
	})
	t.Run("own last take-out is being verified", func(t *testing.T) {
		// The nonce below the account's is this installation's finished
		// withdrawal, not yet verified complete: the withdrawal and the
		// sweep say "verifying", as the account view does, and not "gap".
		r := newSweepRig(t)
		acct, _ := r.rig.db.RheaAccount(rhea.Mainnet.AccountManager, 1, string(r.id))
		acct.VerifiedBelow = 89
		_ = r.rig.db.StoreRheaAccount(acct)
		if err := r.rig.db.StoreRheaOp(&db.RheaOp{ID: "w1", Kind: db.RheaOpWithdraw, State: db.RheaStateWithdrawn, MCA: rheaTestMCA,
			TokenID: usdcTokenForTest, Relayer: &db.RheaRelayerLeg{Nonce: 89}, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		_, err := r.rig.core.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "withdrawal", err, rheaNotAdmittedErr, RheaErrorDetails{Admission: []string{RheaAdmitVerifying}})
		_, err = r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		wantDetails(t, "sweep", err, rheaNotAdmittedErr, RheaErrorDetails{Admission: []string{RheaAdmitVerifying}})
		view, err := r.rig.core.RheaAccount(tCtx)
		if err != nil || view.Admission == nil || !slices.Equal(view.Admission.Codes, []string{RheaAdmitVerifying}) {
			t.Fatalf("account view: %+v, %v", view, err)
		}
	})
	t.Run("busy at the preview", func(t *testing.T) {
		r := newWithdrawRig(t)
		c := r.rig.core
		if _, err := testWithdrawExecute(c, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750"); err != nil {
			t.Fatal(err)
		}
		_, err := c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "withdrawal preview", err, rheaBusyErr, RheaErrorDetails{Admission: []string{RheaAdmitPending}})
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		wantDetails(t, "sweep preview", err, rheaBusyErr, RheaErrorDetails{Admission: []string{RheaAdmitPending}})
	})
	t.Run("withdrawal with too little NEAR", func(t *testing.T) {
		r := newWithdrawRig(t)
		c := r.rig.core
		r.chain.setView(usdcTokenForTest, "storage_balance_of", `{"account_id":"`+rheaTestMCA+`"}`, "null")
		r.chain.accounts[rheaTestMCA] = &nearrpc.AccountView{Amount: "6940000000000000000000", StorageUsage: 494, BlockHash: rheaTestBlockHash}
		_, err := c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
		wantDetails(t, "registration", err, rheaFundNEARErr, RheaErrorDetails{NEARMissing: "500000000000000000003", Account: rheaTestMCA})
		// NEAR comes last: an amount too small is refused as too small.
		_, err = c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "1000")
		if !errorHasCode(err, rheaAmountTooSmallErr) {
			t.Fatalf("too small with too little NEAR: %v", err)
		}
		// An execute checks NEAR before it asks for the binding quote.
		quotes := r.mock.quotes
		_, err = testWithdrawGrossExecute(c, tPW, usdcTokenForTest, 0, "1000000", 1, "8500")
		if !errorHasCode(err, rheaFundNEARErr) || r.mock.quotes != quotes {
			t.Fatalf("execute: %v, %d quotes asked", err, r.mock.quotes-quotes)
		}
	})
	t.Run("sweep", func(t *testing.T) {
		r := newSweepRig(t)
		c := r.rig.core
		// The fee comes from the account's NEAR, worth 6750 here: the
		// least amount is 50 times it, the fee not added.
		r.setPlainBalance("400000")
		_, err := c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "337499")
		wantDetails(t, "below the least amount", err, rheaAmountTooSmallErr, RheaErrorDetails{LeastAmount: "337500", LeastBy: RheaLeastByFee})
		if _, err := c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "337500"); err != nil {
			t.Fatalf("at the least amount: %v", err)
		}
		r.setPlainBalance("337499")
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		wantDetails(t, "balance below the least amount", err, rheaUnavailableErr,
			RheaErrorDetails{Reason: RheaLeastAboveBalance, LeastAmount: "337500", MaxAmount: "337499", LeastBy: RheaLeastByFee})
		// NEAR comes last: the same balance with too little NEAR is still
		// refused for its amount.
		r.lowNEAR()
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		if !errorHasCode(err, rheaUnavailableErr) {
			t.Fatalf("small balance with too little NEAR: %v", err)
		}
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "1000")
		if !errorHasCode(err, rheaUnavailableErr) {
			t.Fatalf("small amount with too little NEAR: %v", err)
		}
		r.setPlainBalance("1000000")
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "1000")
		if !errorHasCode(err, rheaAmountTooSmallErr) {
			t.Fatalf("too small with too little NEAR: %v", err)
		}
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		wantDetails(t, "too little NEAR", err, rheaFundNEARErr, RheaErrorDetails{NEARMissing: "3440000000000000000001", Account: rheaTestMCA})
		quotes := r.mock.quotes
		_, err = testSweepExecute(c, tPW, usdcTokenForTest, sweepDest(), "1000000", 1, "100000000000000000000000")
		if !errorHasCode(err, rheaFundNEARErr) || r.mock.quotes != quotes {
			t.Fatalf("execute: %v, %d quotes asked", err, r.mock.quotes-quotes)
		}
	})
	t.Run("unusable quotes", func(t *testing.T) {
		// A quote whose least delivery is zero, or above its expected
		// delivery, gets no approval and no request for NEAR.
		for _, q := range []struct{ out, min string }{{"5000000", "0"}, {"5000000", "5000001"}} {
			r := newWithdrawRig(t)
			c := r.rig.core
			r.mock.setQuote(q.out, q.min)
			_, err := c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
			wantDetails(t, "withdrawal "+q.min, err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaQuoteUnusable})
			r.lowNEAR()
			_, err = c.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "")
			wantDetails(t, "withdrawal with too little NEAR "+q.min, err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaQuoteUnusable})
			s := newSweepRig(t)
			s.mock.setQuote(q.out, q.min)
			_, err = s.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
			wantDetails(t, "sweep "+q.min, err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaQuoteUnusable})
			s.lowNEAR()
			_, err = s.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
			wantDetails(t, "sweep with too little NEAR "+q.min, err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaQuoteUnusable})
		}
	})
	t.Run("sweep swap minimum and reasons", func(t *testing.T) {
		r := newSweepRig(t)
		c := r.rig.core
		r.mock.quoteRefusal = "Amount is too low for bridge, try at least 1200000"
		_, err := c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		wantDetails(t, "swap minimum above the balance", err, rheaUnavailableErr,
			RheaErrorDetails{Reason: RheaLeastAboveBalance, LeastAmount: "1200000", MaxAmount: "1000000", LeastBy: RheaLeastBySwap})
		r.mock.quoteRefusal = "Amount is too low for bridge, try at least 900000"
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "800000")
		wantDetails(t, "swap minimum", err, rheaAmountTooSmallErr, RheaErrorDetails{LeastAmount: "900000", LeastBy: RheaLeastBySwap})
		r.mock.quoteRefusal = ""
		if err := r.rig.db.StoreRheaOp(&db.RheaOp{ID: "s1", Kind: db.RheaOpSupply, State: db.RheaStateDelivered, MCA: rheaTestMCA,
			TokenID: usdcTokenForTest, Leg: &db.RheaLeg{DepositAddress: "x", Status: intents.StatusSuccess}, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		_, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
		wantDetails(t, "supply arriving", err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaSupplyArriving})
	})
	t.Run("sweep into a closed pool", func(t *testing.T) {
		r := newSweepRig(t)
		r.setUSDCAsset(t, func(a map[string]any) { a["config"].(map[string]any)["can_deposit"] = false })
		_, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, nil, "")
		wantDetails(t, "closed", err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaPoolClosed})
		// Sending to the wallet doesn't depend on the pool.
		if _, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), ""); err != nil {
			t.Fatalf("sweep out of a closed pool's coin: %v", err)
		}
	})
	t.Run("sweep into a contract not running", func(t *testing.T) {
		r := newSweepRig(t)
		key := rhea.Mainnet.Burrow + " get_config " + rheaCanonArgs(t, []byte(`{}`))
		cfg := strings.Replace(string(r.chain.views[key]), `"Running"`, `"Maintenance"`, 1)
		r.chain.setView(rhea.Mainnet.Burrow, "get_config", `{}`, cfg)
		_, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, nil, "")
		wantDetails(t, "maintenance", err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaPoolClosed})
		if _, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), ""); err != nil {
			t.Fatalf("sweep out during maintenance: %v", err)
		}
	})
	t.Run("sweep into a full pool", func(t *testing.T) {
		r := newSweepRig(t)
		// The supply limit sits exactly at what is supplied: no room.
		r.setUSDCAsset(t, func(a map[string]any) {
			a["config"].(map[string]any)["supplied_limit"] = a["supplied"].(map[string]any)["balance"]
		})
		_, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, nil, "")
		wantDetails(t, "full", err, rheaUnavailableErr, RheaErrorDetails{Reason: RheaPoolFull})
		if _, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), ""); err != nil {
			t.Fatalf("sweep out of a full pool's coin: %v", err)
		}
	})
}

// TestRheaSweepPreviewBitcoinDest checks that a sweep to Bitcoin, asset ID
// 0, names its destination in the preview, and a sweep into supply names
// none.
func TestRheaSweepPreviewBitcoinDest(t *testing.T) {
	r := newSweepRig(t)
	fields := func(dest *uint32) map[string]json.RawMessage {
		t.Helper()
		pv, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, dest, "")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(pv)
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		return m
	}
	if m := fields(sweepDest()); string(m["destAssetID"]) != "0" || string(m["toSupply"]) != "false" {
		t.Fatalf("sweep out: destAssetID %s, toSupply %s", m["destAssetID"], m["toSupply"])
	}
	if m := fields(nil); string(m["destAssetID"]) != "null" || string(m["toSupply"]) != "true" {
		t.Fatalf("sweep into supply: destAssetID %s, toSupply %s", m["destAssetID"], m["toSupply"])
	}
}

// TestRheaRefusalCodesNew pins the values of the take-out refusal codes,
// which the client reads.
func TestRheaRefusalCodesNew(t *testing.T) {
	if RheaNotAdmittedCode != 44 || RheaFundNEARCode != 45 || RheaUnavailableCode != 46 {
		t.Fatalf("codes %d, %d, %d", RheaNotAdmittedCode, RheaFundNEARCode, RheaUnavailableCode)
	}
	for _, code := range []int{RheaNotAdmittedCode, RheaFundNEARCode, RheaUnavailableCode} {
		if !RheaRefusal(NewRheaRefusal(code, "x")) {
			t.Fatalf("%d is not a refusal", code)
		}
	}
}

// TestRheaLeastAmount checks the least amount: the largest of 50 × fee,
// one base unit and the swap minimum, with the fee added where the amount
// includes it.
func TestRheaLeastAmount(t *testing.T) {
	for _, tt := range []struct {
		fee      int64
		included bool
		swapMin  int64 // 0: unknown
		want     string
	}{
		{0, false, 0, "1"},
		{0, true, 0, "1"},
		{10, false, 0, "500"},
		{10, true, 0, "510"},
		{10, false, 499, "500"},
		{10, true, 501, "511"},
	} {
		var min *big.Int
		if tt.swapMin > 0 {
			min = big.NewInt(tt.swapMin)
		}
		if got, _ := rheaLeastAmount(big.NewInt(tt.fee), tt.included, min); got.String() != tt.want {
			t.Errorf("fee %d, included %v, minimum %d: %s, want %s", tt.fee, tt.included, tt.swapMin, got, tt.want)
		}
	}
}
