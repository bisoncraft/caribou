// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package rhea

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// TestParsePoolDays reads the saved year of USDC rows, with the gap of
// March 14 to 30, 2026, and refuses rows that are wrong.
func TestParsePoolDays(t *testing.T) {
	body, err := os.ReadFile("testdata/pool_history_usdc.json")
	if err != nil {
		t.Fatal(err)
	}
	days, err := ParsePoolDays(body, usdcToken, 365)
	if err != nil {
		t.Fatal(err)
	}
	// The +08:00 label is ignored: the times are UTC.
	if len(days) != 365 || !days[0].Time.Equal(time.Date(2025, 11, 30, 0, 0, 40, 0, time.UTC)) ||
		!days[364].Time.Equal(time.Date(2026, 12, 16, 0, 0, 18, 0, time.UTC)) {
		t.Fatalf("%d rows, %s to %s", len(days), days[0].Time, days[len(days)-1].Time)
	}
	var gap time.Duration
	for i := 1; i < len(days); i++ {
		gap = max(gap, days[i].Time.Sub(days[i-1].Time))
	}
	if gap < 17*24*time.Hour {
		t.Fatalf("largest gap %s; the March gap is kept", gap)
	}
	if _, err := ParsePoolDays(body, usdcToken, 364); err == nil {
		t.Fatal("more rows than asked for")
	}
	row := func(token, at, bal, shares string) string {
		return `{"token_name":"` + token + `","createdAt":"` + at + `","supplied_balance":"` + bal + `","supplied_shares":"` + shares + `"}`
	}
	good := row("t", "2026-01-01T00:00:40+08:00", "2", "1")
	for name, body := range map[string]string{
		"not JSON":        `{`,
		"another token":   "[" + row("u", "2026-01-01T00:00:40+08:00", "2", "1") + "]",
		"bad time":        "[" + row("t", "yesterday", "2", "1") + "]",
		"time not rising": "[" + good + "," + row("t", "2026-01-01T00:00:40+08:00", "2", "1") + "]",
		"zero balance":    "[" + row("t", "2026-01-01T00:00:40+08:00", "0", "1") + "]",
		"negative shares": "[" + row("t", "2026-01-01T00:00:40+08:00", "2", "-1") + "]",
		"not a number":    "[" + row("t", "2026-01-01T00:00:40+08:00", "2.5", "1") + "]",
		"too many digits": "[" + row("t", "2026-01-01T00:00:40+08:00", "1"+strings.Repeat("0", 40), "1") + "]",
	} {
		if _, err := ParsePoolDays([]byte(body), "t", 10); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestPoolHistoryClient refuses an answer larger than the rows asked for
// allow, and one with an error status.
func TestPoolHistoryClient(t *testing.T) {
	var body string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/get_token_detail/t" || r.URL.Query().Get("period") != "2" {
			t.Errorf("request %s", r.URL)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewPoolHistoryClient(srv.URL, "")
	body = `[{"token_name":"t","createdAt":"2026-01-01T00:00:40+08:00","supplied_balance":"2","supplied_shares":"1"}]`
	if days, err := c.Days(t.Context(), "t", 2); err != nil || len(days) != 1 || days[0].Balance.Int64() != 2 {
		t.Fatalf("days %v, %v", days, err)
	}
	body = "[" + strings.Repeat(" ", 3*historyRowBytes) + "]"
	if _, err := c.Days(t.Context(), "t", 2); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("oversized: %v", err)
	}
	body, status = "busy", http.StatusTooManyRequests
	if _, err := c.Days(t.Context(), "t", 2); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("status: %v", err)
	}
	if _, err := c.Days(t.Context(), "t", MaxHistoryDays+1); err == nil {
		t.Fatal("too many rows asked for")
	}
}

// TestEffectiveSupplyRate checks the current rate from the quoted rates of
// the USDC view captured in testdata/views.json.
func TestEffectiveSupplyRate(t *testing.T) {
	r, err := EffectiveSupplyRate("0.121996940248432573660096688", "0.185139903797055665491674931")
	if err != nil || math.Abs(r-0.118433) > 1e-6 {
		t.Fatalf("rate %v, %v", r, err)
	}
	for _, in := range [][2]string{{"0", "0.1"}, {"0.1", "0"}, {"x", "0.1"}, {"0.1", "NaN"}, {"-0.1", "0.1"}, {"0.1", "Inf"}} {
		if r, err := EffectiveSupplyRate(in[0], in[1]); err == nil {
			t.Errorf("%v: rate %v", in, r)
		}
	}
}

// TestAnnualRate serves a fall as a negative rate.
func TestAnnualRate(t *testing.T) {
	r, err := AnnualRate(-0.0021, 24*time.Hour)
	if err != nil || r >= 0 || math.Abs(r-(math.Pow(1-0.0021, 365)-1)) > 1e-12 {
		t.Fatalf("rate %v, %v", r, err)
	}
	if _, err := AnnualRate(0.01, 0); err == nil {
		t.Fatal("rate over no time")
	}
}

// TestPoolHistoryRedirect refuses a redirect away from the fixed host.
func TestPoolHistoryRedirect(t *testing.T) {
	var elsewhere bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, err := NewPoolHistoryClient(srv.URL, "").Days(t.Context(), "t", 2); err == nil || elsewhere {
		t.Fatalf("redirect followed: %v, reached the other host %t", err, elsewhere)
	}
}

// TestAssetDisplayRates leaves a display rate of the wrong type empty and
// still decodes the market. A required field of the wrong type still fails.
func TestAssetDisplayRates(t *testing.T) {
	const asset = `{"token_id":"t","supplied":{"shares":"10","balance":"11"},"borrowed":{"shares":"1","balance":"1"},` +
		`"margin_pending_debt":"0","reserved":"0","prot_fee":"0","supply_apr":%s,"borrow_apr":%s,` +
		`"config":{"extra_decimals":12,"can_deposit":true,"can_withdraw":true}}`
	var a Asset
	if err := json.Unmarshal(fmt.Appendf(nil, asset, `"0.05"`, `0.08`), &a); err != nil || a.SupplyAPR != "0.05" || a.BorrowAPR != "" || a.Supplied.Balance.Int64() != 11 {
		t.Fatalf("numeric borrow rate: %+v, %v", a, err)
	}
	if err := json.Unmarshal(fmt.Appendf(nil, asset, `{"x":1}`, `null`), &a); err != nil || a.SupplyAPR != "" || a.BorrowAPR != "" {
		t.Fatalf("object and null rates: %+v, %v", a, err)
	}
	bad := strings.Replace(fmt.Sprintf(asset, `"0.05"`, `"0.08"`), `"reserved":"0"`, `"reserved":0`, 1)
	if err := json.Unmarshal([]byte(bad), &a); err == nil {
		t.Fatal("a numeric reserved accepted")
	}
}

// TestEffectiveSupplyRateSmall keeps a tiny rate from rounding to zero.
func TestEffectiveSupplyRateSmall(t *testing.T) {
	if r, err := EffectiveSupplyRate("1e-20", "0.08"); err != nil || r <= 0 || math.Abs(r/1e-20-1) > 0.1 {
		t.Fatalf("rate %v, %v", r, err)
	}
}
