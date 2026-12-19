//go:build !live

package appserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/util/encrypt"
	"github.com/bisoncraft/caribou/wallet/core"
)

func TestAPIRhea(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	c.rheaMarkets = &core.RheaMarketsView{Markets: []*core.RheaMarket{{Symbol: "USDC"}}}
	rate := 0.0887
	c.rheaRates = &core.RheaRates{Markets: []*core.RheaMarketRates{{Symbol: "USDC", Last30Days: &core.RheaRateWindow{Rate: &rate, Checked: true}}}}
	c.rheaAccount = &core.RheaAccountView{Discovery: core.RheaFound, MCA: "rhea000001.multica.near",
		Admission: &core.RheaAdmission{Reasons: []string{"window"}}}
	c.rheaOps = []*core.RheaOp{{ID: "op1", Kind: "withdraw"}}

	get := func(h http.HandlerFunc, path string) map[string]json.RawMessage {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: bad response %q: %v", path, rec.Body.String(), err)
		}
		return resp
	}

	resp := get(s.apiRheaMarkets, "/api/rhea/markets")
	var markets core.RheaMarketsView
	if string(resp["ok"]) != "true" || json.Unmarshal(resp["markets"], &markets) != nil || markets.Markets[0].Symbol != "USDC" {
		t.Fatalf("markets response %v", resp)
	}
	resp = get(s.apiRheaRates, "/api/rhea/rates")
	var rates core.RheaRates
	if string(resp["ok"]) != "true" || json.Unmarshal(resp["rates"], &rates) != nil || *rates.Markets[0].Last30Days.Rate != 0.0887 || !rates.Markets[0].Last30Days.Checked {
		t.Fatalf("rates response %v", resp)
	}
	resp = get(s.apiRheaAccount, "/api/rhea/account")
	var account core.RheaAccountView
	if string(resp["ok"]) != "true" || json.Unmarshal(resp["account"], &account) != nil ||
		account.MCA != "rhea000001.multica.near" || account.Admission.Open || len(account.Admission.Reasons) != 1 {
		t.Fatalf("account response %v", resp)
	}
	resp = get(s.apiRheaPortfolio, "/api/rhea/portfolio")
	if string(resp["ok"]) != "true" || resp["portfolio"] == nil {
		t.Fatalf("portfolio response %v", resp)
	}
	resp = get(s.apiRheaOps, "/api/rhea/ops")
	var ops []*core.RheaOp
	if string(resp["ok"]) != "true" || json.Unmarshal(resp["ops"], &ops) != nil || len(ops) != 1 || ops[0].ID != "op1" {
		t.Fatalf("ops response %v", resp)
	}

	c.rheaErr = errors.New("RHEA lending is not available")
	for path, h := range map[string]http.HandlerFunc{
		"/api/rhea/markets":   s.apiRheaMarkets,
		"/api/rhea/rates":     s.apiRheaRates,
		"/api/rhea/account":   s.apiRheaAccount,
		"/api/rhea/ops":       s.apiRheaOps,
		"/api/rhea/portfolio": s.apiRheaPortfolio,
	} {
		if resp := get(h, path); string(resp["ok"]) == "true" {
			t.Fatalf("%s: error reported as ok: %v", path, resp)
		}
	}
}

// rheaPost posts body to h and returns the decoded response.
func rheaPost(t *testing.T, h http.HandlerFunc, body any) map[string]json.RawMessage {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
	var resp map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad response %q: %v", rec.Body.String(), err)
	}
	return resp
}

func TestAPIRheaPreviews(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	ok := func(h http.HandlerFunc, body any) bool {
		t.Helper()
		return string(rheaPost(t, h, body)["ok"]) == "true"
	}
	src := uint32(0)
	if ok(s.apiRheaSupplyPreview, map[string]any{"tokenID": "usdt.tether-token.near", "value": 1}) {
		t.Fatalf("supply preview without a source asset accepted")
	}
	if !ok(s.apiRheaSupplyPreview, map[string]any{"sourceAssetID": src, "tokenID": "usdt.tether-token.near", "value": 1}) || c.rheaPreviewCalls != 1 {
		t.Fatalf("supply preview not served")
	}
	dest := uint32(0)
	if ok(s.apiRheaWithdrawPreview, map[string]any{"tokenID": "usdt.tether-token.near"}) {
		t.Fatalf("withdraw preview without a destination accepted")
	}
	if !ok(s.apiRheaWithdrawPreview, map[string]any{"tokenID": "usdt.tether-token.near", "destAssetID": dest}) || c.rheaPreviewCalls != 2 {
		t.Fatalf("withdraw preview not served")
	}
	if !ok(s.apiRheaWithdrawPreview, map[string]any{"tokenID": "usdt.tether-token.near", "destAssetID": dest, "includesFee": true}) ||
		c.rheaPreviewCalls != 3 || c.rheaGrossCalls != 1 {
		t.Fatalf("fee-inclusive preview: calls %d, gross calls %d", c.rheaPreviewCalls, c.rheaGrossCalls)
	}
	if ok(s.apiRheaWithdrawResult, map[string]any{}) {
		t.Fatalf("result without an operation ID accepted")
	}
	if !ok(s.apiRheaWithdrawResult, map[string]any{"id": "wd"}) {
		t.Fatalf("result not served")
	}
	if ok(s.apiRheaSweepPreview, map[string]any{}) {
		t.Fatalf("sweep preview without a market accepted")
	}
	// No destination is a sweep back into supply.
	if !ok(s.apiRheaSweepPreview, map[string]any{"tokenID": "usdt.tether-token.near"}) || c.rheaPreviewCalls != 4 {
		t.Fatalf("sweep preview not served")
	}

	// A refusal's figures come with its code.
	c.rheaErr = core.NewRheaDetailedRefusal(core.RheaFundNEARCode, "needs NEAR",
		&core.RheaErrorDetails{NEARMissing: "2000000000000000000000", Account: "a.multica.near"})
	resp := rheaPost(t, s.apiRheaSweepPreview, map[string]any{"tokenID": "usdt.tether-token.near", "destAssetID": dest})
	if string(resp["ok"]) == "true" || string(resp["code"]) != strconv.Itoa(core.RheaFundNEARCode) ||
		string(resp["details"]) != `{"nearMissing":"2000000000000000000000","account":"a.multica.near"}` {
		t.Fatalf("sweep preview refusal: %v", resp)
	}
	c.rheaErr = core.NewRheaDetailedRefusal(core.RheaUnavailableCode, "least above the pool",
		&core.RheaErrorDetails{Reason: core.RheaLeastAbovePool, LeastAmount: "242250", MaxAmount: "199999"})
	resp = rheaPost(t, s.apiRheaWithdrawPreview, map[string]any{"tokenID": "usdt.tether-token.near", "destAssetID": dest})
	if string(resp["details"]) != `{"reason":"leastAbovePool","leastAmount":"242250","maxAmount":"199999"}` {
		t.Fatalf("withdraw preview refusal: %v", resp)
	}
	c.rheaErr = errors.New("plain")
	if resp := rheaPost(t, s.apiRheaWithdrawPreview, map[string]any{"tokenID": "usdt.tether-token.near", "destAssetID": dest}); resp["details"] != nil {
		t.Fatalf("details on a plain error: %v", resp)
	}
	c.rheaErr = nil
}

// TestAPIRheaExecute covers the three execute requests, {previewID, pass}:
// a stored operation and core's answers before the password come back
// without one, the password follows the send setting, an incorrect one
// carries its code, and a refusal is marked "refused" while any other
// error is not.
func TestAPIRheaExecute(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	for _, tt := range []struct {
		name string
		h    http.HandlerFunc
		opID string
	}{
		{"supply", s.apiRheaSupplyExecute, "op"},
		{"withdraw", s.apiRheaWithdrawExecute, "wd"},
		{"sweep", s.apiRheaSweepExecute, "sw"},
	} {
		c.rheaExecuteCalls, c.rheaExecutePass, c.rheaExecuteRequest = 0, "", ""
		c.rheaErr, c.verifyPasswordErr, c.rheaStoredOp, c.rheaLookupErr = nil, nil, nil, nil
		c.sendRequiresPW = true
		c.rheaSettleCalls, c.rheaSettleOp, c.rheaSettleErr = 0, nil, nil
		type body struct {
			PreviewID string           `json:"previewID"`
			Pass      encode.PassBytes `json:"pass,omitempty"`
			Settle    bool             `json:"settle,omitempty"`
		}
		opOf := func(resp map[string]json.RawMessage) string {
			var op core.RheaOp
			if string(resp["ok"]) != "true" || json.Unmarshal(resp["op"], &op) != nil {
				return ""
			}
			return op.ID
		}

		if resp := rheaPost(t, tt.h, &body{Pass: encode.PassBytes("apppass")}); string(resp["ok"]) == "true" || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: execute without a preview ID accepted", tt.name)
		}
		// A stored operation is the answer, with no password and no call.
		c.rheaStoredOp = &core.RheaOp{ID: "stored"}
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1"}); opOf(resp) != "stored" || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: stored operation: %v, calls %d", tt.name, resp, c.rheaExecuteCalls)
		}
		c.rheaStoredOp = nil
		// A failed lookup is an error, not a miss.
		c.rheaLookupErr = errors.New("db read failed")
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("apppass")}); string(resp["ok"]) == "true" ||
			resp["refused"] != nil || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: failed lookup: %v, calls %d", tt.name, resp, c.rheaExecuteCalls)
		}
		c.rheaLookupErr = nil
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1"}); string(resp["ok"]) == "true" || resp["refused"] != nil || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: execute without a required password: %v", tt.name, resp)
		}
		c.verifyPasswordErr = errors.New("wrong password")
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("bad")}); string(resp["ok"]) == "true" ||
			resp["refused"] != nil || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: wrong password: %v", tt.name, resp)
		}
		// An incorrect password carries its code, and is not a refusal.
		c.verifyPasswordErr = encrypt.ErrIncorrectPassword
		resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("bad")})
		var code int
		if string(resp["ok"]) == "true" || resp["refused"] != nil || json.Unmarshal(resp["code"], &code) != nil ||
			code != core.RheaWrongPasswordCode || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: incorrect password: %v", tt.name, resp)
		}
		c.verifyPasswordErr = nil
		s.routeThrottle.succeed()
		// Core's answers before the password come back without one.
		c.rheaAdmitErr = core.NewRheaRefusal(core.RheaPreviewAgainCode, "ended")
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1"}); string(resp["refused"]) != "true" || c.rheaExecuteCalls != 0 {
			t.Fatalf("%s: ended approval without a password: %v", tt.name, resp)
		}
		c.rheaAdmitErr = nil
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("apppass")}); opOf(resp) != tt.opID ||
			c.rheaExecuteCalls != 1 || c.rheaExecutePass != "apppass" || c.rheaExecuteRequest != "p1" {
			t.Fatalf("%s: execute: %v, calls %d, pass %q, preview %q", tt.name, resp, c.rheaExecuteCalls, c.rheaExecutePass, c.rheaExecuteRequest)
		}
		for _, code := range []int{core.RheaPreviewAgainCode, core.RheaAmountTooSmallCode, core.RheaBusyCode,
			core.RheaNotAdmittedCode, core.RheaFundNEARCode, core.RheaUnavailableCode} {
			c.rheaErr = core.NewRheaRefusal(code, "refused")
			resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("apppass")})
			var got int
			if string(resp["ok"]) == "true" || string(resp["refused"]) != "true" || json.Unmarshal(resp["code"], &got) != nil || got != code {
				t.Fatalf("%s: refusal %d: %v", tt.name, code, resp)
			}
		}
		c.rheaErr = core.NewRheaDetailedRefusal(core.RheaNotAdmittedCode, "not admitted", &core.RheaErrorDetails{Admission: []string{core.RheaAdmitWindow}})
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("apppass")}); string(resp["refused"]) != "true" ||
			string(resp["details"]) != `{"admission":["window"]}` {
			t.Fatalf("%s: refusal details: %v", tt.name, resp)
		}
		c.rheaErr = errors.New("quote service unreachable")
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p1", Pass: encode.PassBytes("apppass")}); string(resp["ok"]) == "true" || resp["refused"] != nil {
			t.Fatalf("%s: other error marked: %v", tt.name, resp)
		}
		// Settle needs no password and never executes: it answers the
		// stored operation or core's settled answer.
		calls := c.rheaExecuteCalls
		c.rheaSettleOp = &core.RheaOp{ID: "settled"}
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p2", Settle: true}); opOf(resp) != "settled" ||
			c.rheaSettleCalls != 1 || c.rheaExecuteCalls != calls || c.rheaExecuteRequest != "p2" {
			t.Fatalf("%s: settle: %v, settle calls %d", tt.name, resp, c.rheaSettleCalls)
		}
		c.rheaSettleOp, c.rheaSettleErr = nil, core.NewRheaRefusal(core.RheaPreviewAgainCode, "settled")
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p2", Settle: true, Pass: encode.PassBytes("apppass")}); string(resp["refused"]) != "true" ||
			c.rheaExecuteCalls != calls {
			t.Fatalf("%s: settle refusal: %v", tt.name, resp)
		}
		c.rheaSettleErr = errors.New("db read failed")
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p2", Settle: true}); string(resp["ok"]) == "true" || resp["refused"] != nil {
			t.Fatalf("%s: settle error marked: %v", tt.name, resp)
		}
		c.rheaStoredOp = &core.RheaOp{ID: "stored"}
		if resp := rheaPost(t, tt.h, &body{PreviewID: "p2", Settle: true}); opOf(resp) != "stored" || c.rheaSettleCalls != 3 {
			t.Fatalf("%s: settle with a stored operation: %v", tt.name, resp)
		}
		c.rheaStoredOp = nil
	}
}

// TestAPIRheaCreationFeeJSON pins the JSON shape of the one-time creation
// fee line in the supply preview and the account view.
func TestAPIRheaCreationFeeJSON(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	line := &core.RheaFeeLine{
		TokenID: "usdt.tether-token.near", Symbol: "USDT", Decimals: 6, Amount: "600000", USD: "0.60", OneTime: true,
		Components: []*core.RheaFeeComponent{
			{Kind: core.RheaFeeFixed, Amount: "300000", USD: "0.30"},
			{Kind: core.RheaFeeAccountFunding, Amount: "300000", USD: "0.30", NEAR: "100000000000000000000000"},
		},
	}
	c.rheaSupplyPreview = &core.RheaSupplyPreview{Creating: true, CreationFee: line, MinDelivered: "5000000",
		CreationMinimum: &core.RheaCreationMinimum{Amount: "5000000", USD: "5.00"}}
	noRate := "no current USD rate for ZEC; supplying is unavailable until rates refresh"
	acctLine := *line
	acctLine.CreationMinimum = &core.RheaCreationMinimum{Amount: "5000000", USD: "5.00"}
	c.rheaAccount = &core.RheaAccountView{Discovery: core.RheaNone, Admission: &core.RheaAdmission{},
		CreationFees: []*core.RheaFeeLine{&acctLine, {TokenID: "zec.omft.near", Symbol: "ZEC", OneTime: true, Unavailable: noRate}}}

	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var v map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("bad response %q: %v", rec.Body.String(), err)
		}
		return v
	}
	wantLine := `{"tokenID":"usdt.tether-token.near","symbol":"USDT","decimals":6,"amount":"600000","usd":"0.60","oneTime":true,` +
		`"components":[{"kind":"fixed","amount":"300000","usd":"0.30"},` +
		`{"kind":"accountFunding","amount":"300000","usd":"0.30","near":"100000000000000000000000"}]}`
	same := func(what string, got any, want string) {
		t.Helper()
		g, _ := json.Marshal(got)
		var gv, wv any
		_ = json.Unmarshal(g, &gv)
		_ = json.Unmarshal([]byte(want), &wv)
		gb, _ := json.Marshal(gv)
		wb, _ := json.Marshal(wv)
		if !bytes.Equal(gb, wb) {
			t.Fatalf("%s:\n got  %s\n want %s", what, gb, wb)
		}
	}

	b, _ := json.Marshal(map[string]any{"sourceAssetID": 0, "tokenID": "usdt.tether-token.near", "value": 1})
	rec := httptest.NewRecorder()
	s.apiRheaSupplyPreview(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
	pv, _ := decode(rec)["preview"].(map[string]any)
	same("preview creation fee", pv["creationFee"], wantLine)
	same("preview creation minimum", pv["creationMinimum"], `{"amount":"5000000","usd":"5.00"}`)

	rec = httptest.NewRecorder()
	s.apiRheaAccount(rec, httptest.NewRequest(http.MethodGet, "/api/rhea/account", nil))
	acct, _ := decode(rec)["account"].(map[string]any)
	fees, _ := acct["creationFees"].([]any)
	if len(fees) != 2 {
		t.Fatalf("account creation fees %v", acct["creationFees"])
	}
	same("account creation fee", fees[0], strings.TrimSuffix(wantLine, "}")+`,"creationMinimum":{"amount":"5000000","usd":"5.00"}}`)
	same("unavailable creation fee", fees[1], `{"tokenID":"zec.omft.near","symbol":"ZEC","decimals":0,"usd":"","oneTime":true,"unavailable":"`+noRate+`"}`)
	if _, ok := acct["creationFeesUnavailable"]; ok {
		t.Fatalf("creationFeesUnavailable present with fees listed")
	}

	// Without a creation, the preview carries no fee line and no minimum.
	c.rheaSupplyPreview = &core.RheaSupplyPreview{MCA: "rhea000001.multica.near", MinDelivered: "1"}
	rec = httptest.NewRecorder()
	s.apiRheaSupplyPreview(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
	pv, _ = decode(rec)["preview"].(map[string]any)
	if _, ok := pv["creationFee"]; ok {
		t.Fatalf("creation fee line without a creation: %v", pv["creationFee"])
	}
	if _, ok := pv["creationMinimum"]; ok {
		t.Fatalf("creation minimum without a creation: %v", pv["creationMinimum"])
	}
}

// TestAPIRheaRateFieldsJSON pins the JSON of the fee cap source in the
// withdrawal and sweep previews and of a market's supply unavailability.
func TestAPIRheaRateFieldsJSON(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	call := func(h http.HandlerFunc, method string, body any, key string) map[string]json.RawMessage {
		t.Helper()
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(method, "/", bytes.NewReader(b)))
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("bad response %q: %v", rec.Body.String(), err)
		}
		var v map[string]json.RawMessage
		if err := json.Unmarshal(resp[key], &v); err != nil {
			t.Fatalf("no %s in %s: %v", key, rec.Body.String(), err)
		}
		return v
	}
	c.rheaWithdrawPreview = &core.RheaWithdrawPreview{MinAtomsOut: 1, FeeCap: "4000000", FeeCapSource: core.RheaFeeCapCatalog}
	pv := call(s.apiRheaWithdrawPreview, http.MethodPost, map[string]any{"tokenID": "usdt.tether-token.near", "destAssetID": 0}, "preview")
	if string(pv["feeCapSource"]) != `"catalog"` || string(pv["feeCap"]) != `"4000000"` {
		t.Fatalf("withdrawal preview fee cap %s (%s)", pv["feeCap"], pv["feeCapSource"])
	}
	c.rheaSweepPreview = &core.RheaSweepPreview{FeeCapSource: core.RheaFeeCapFiatRate}
	pv = call(s.apiRheaSweepPreview, http.MethodPost, map[string]any{"tokenID": "usdt.tether-token.near"}, "preview")
	if string(pv["feeCapSource"]) != `"fiatRate"` {
		t.Fatalf("sweep preview fee cap source %s", pv["feeCapSource"])
	}

	noRate := "no current USD rate for ZEC; supplying is unavailable until rates refresh"
	c.rheaMarkets = &core.RheaMarketsView{Markets: []*core.RheaMarket{{Symbol: "USDC"}, {Symbol: "ZEC", SupplyUnavailable: noRate}}}
	mv := call(s.apiRheaMarkets, http.MethodGet, nil, "markets")
	var markets []map[string]json.RawMessage
	if err := json.Unmarshal(mv["markets"], &markets); err != nil || len(markets) != 2 {
		t.Fatalf("markets %s: %v", mv["markets"], err)
	}
	if _, ok := markets[0]["supplyUnavailable"]; ok {
		t.Fatalf("supplyUnavailable on a priced market: %s", markets[0]["supplyUnavailable"])
	}
	if string(markets[1]["supplyUnavailable"]) != `"`+noRate+`"` {
		t.Fatalf("unpriced market %s", markets[1]["supplyUnavailable"])
	}
}

func TestAPIRheaDismissOp(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	post := func(body any) map[string]json.RawMessage {
		t.Helper()
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		s.apiRheaDismissOp(rec, httptest.NewRequest(http.MethodPost, "/api/rhea/ops/dismiss", bytes.NewReader(b)))
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("bad response %q: %v", rec.Body.String(), err)
		}
		return resp
	}
	if resp := post(map[string]any{}); string(resp["ok"]) == "true" || len(c.rheaDismissed) != 0 {
		t.Fatalf("dismiss without an ID: %v", resp)
	}
	resp := post(map[string]any{"id": "op1"})
	var op core.RheaOp
	if string(resp["ok"]) != "true" || json.Unmarshal(resp["op"], &op) != nil || op.ID != "op1" || op.Dismissal == nil ||
		len(c.rheaDismissed) != 1 || c.rheaDismissed[0] != "op1" {
		t.Fatalf("dismiss response %v, calls %v", resp, c.rheaDismissed)
	}
	c.rheaErr = errors.New("operation op1 cannot be dismissed until its evidence is final")
	if resp := post(map[string]any{"id": "op1"}); string(resp["ok"]) == "true" {
		t.Fatalf("refused dismissal reported as ok: %v", resp)
	}
}

func TestAPIRheaOverrideOp(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	post := func(body any) map[string]json.RawMessage {
		t.Helper()
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		s.apiRheaOverrideOp(rec, httptest.NewRequest(http.MethodPost, "/api/rhea/ops/override", bytes.NewReader(b)))
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("bad response %q: %v", rec.Body.String(), err)
		}
		return resp
	}
	if resp := post(map[string]any{"acknowledge": core.RheaAckCreationGuard}); string(resp["ok"]) == "true" || len(c.rheaOverridden) != 0 {
		t.Fatalf("override without an ID: %v", resp)
	}
	resp := post(map[string]any{"id": "op1", "acknowledge": core.RheaAckCreationGuard})
	var op core.RheaOp
	if string(resp["ok"]) != "true" || json.Unmarshal(resp["op"], &op) != nil || op.ID != "op1" || op.Override == nil ||
		len(c.rheaOverridden) != 1 || c.rheaOverridden[0] != "op1 "+core.RheaAckCreationGuard {
		t.Fatalf("override response %v, calls %v", resp, c.rheaOverridden)
	}
	c.rheaErr = errors.New("operation op1: pass the acknowledgement")
	if resp := post(map[string]any{"id": "op1"}); string(resp["ok"]) == "true" {
		t.Fatalf("refused override reported as ok: %v", resp)
	}
}
