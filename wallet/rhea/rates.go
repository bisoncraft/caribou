// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package rhea

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/bisoncraft/caribou/util/dexnet"
)

// RHEA's data service is a display source only. Nothing read from it
// affects balances, the interest record, or whether a transaction is
// allowed.

const (
	historyRequestTimeout = 30 * time.Second
	// historyRowBytes bounds one decompressed row. Rows are about 1.1 kB.
	historyRowBytes = 4096
	// MaxHistoryDays bounds the rows asked for and accepted in one answer.
	MaxHistoryDays = 450
	// historyAmountDigits bounds a balance or share count. The largest
	// seen has 31 digits.
	historyAmountDigits = 40
)

// PoolDay is a market's supply pool as RHEA's data service recorded it at
// one time. Amounts are in Burrow's internal units.
type PoolDay struct {
	Time    time.Time
	Balance *big.Int
	Shares  *big.Int
}

// PoolHistoryClient reads daily supply pool rows from RHEA's data service.
type PoolHistoryClient struct {
	baseURL    string
	httpClient *http.Client
}

// NewPoolHistoryClient creates a client for the data service at baseURL
// (Deployment.HistoryAPI). proxy is a SOCKS5 proxy address, or empty.
func NewPoolHistoryClient(baseURL, proxy string) *PoolHistoryClient {
	// torproxy: the proxy transport is installed below when configured
	httpClient := &http.Client{
		Timeout: historyRequestTimeout,
		// The host is fixed: a redirect elsewhere is refused.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("the pool history service redirected the request")
		},
	}
	if proxy != "" {
		httpClient.Transport = dexnet.ProxyTransport(proxy)
	}
	return &PoolHistoryClient{baseURL: baseURL, httpClient: httpClient}
}

// Days returns up to n of the newest daily rows for the market token,
// oldest first.
func (c *PoolHistoryClient) Days(ctx context.Context, tokenID string, n int) ([]*PoolDay, error) {
	if n < 1 || n > MaxHistoryDays {
		return nil, fmt.Errorf("%d rows asked for, more than %d", n, MaxHistoryDays)
	}
	u := c.baseURL + "/get_token_detail/" + url.PathEscape(tokenID) + "?period=" + strconv.Itoa(n)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error requesting the pool history: %w", err)
	}
	defer resp.Body.Close()
	limit := int64(n+1) * historyRowBytes
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("error reading the pool history: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("the pool history is larger than %d bytes", limit)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP status %d from the pool history: %s", resp.StatusCode, ErrorText(string(body)))
	}
	return ParsePoolDays(body, tokenID, n)
}

// ParsePoolDays decodes the data service's rows for tokenID. Every row
// must name the token, times must rise, and balances and shares must be
// positive. Missing days are left missing. The service labels its times
// +08:00, but they are UTC: each time's date and clock are read as UTC,
// whatever the label.
func ParsePoolDays(body []byte, tokenID string, max int) ([]*PoolDay, error) {
	var rows []struct {
		TokenName string `json:"token_name"`
		CreatedAt string `json:"createdAt"`
		Balance   string `json:"supplied_balance"`
		Shares    string `json:"supplied_shares"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("error decoding the pool history: %w", err)
	}
	if len(rows) > max {
		return nil, fmt.Errorf("the pool history has %d rows, more than the %d asked for", len(rows), max)
	}
	days := make([]*PoolDay, 0, len(rows))
	for i, r := range rows {
		if r.TokenName != tokenID {
			return nil, fmt.Errorf("pool history row %d is for %q", i, r.TokenName)
		}
		t, err := time.Parse(time.RFC3339, r.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("pool history row %d time: %w", i, err)
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
		if i > 0 && !t.After(days[i-1].Time) {
			return nil, fmt.Errorf("pool history row %d at %s is not after the row before it", i, t)
		}
		d := &PoolDay{Time: t}
		for _, f := range []struct {
			name string
			s    string
			dst  **big.Int
		}{{"balance", r.Balance, &d.Balance}, {"shares", r.Shares, &d.Shares}} {
			if len(f.s) > historyAmountDigits {
				return nil, fmt.Errorf("pool history row %d %s has more than %d digits", i, f.name, historyAmountDigits)
			}
			v, ok := new(big.Int).SetString(f.s, 10)
			if !ok || v.Sign() <= 0 {
				return nil, fmt.Errorf("pool history row %d %s %q is not a positive integer", i, f.name, f.s)
			}
			*f.dst = v
		}
		days = append(days, d)
	}
	return days, nil
}

// PricePerShare is a pool's balance per share.
func PricePerShare(balance, shares *big.Int) *big.Rat {
	return new(big.Rat).SetFrac(balance, shares)
}

// Growth is the fractional change in balance per share from (b0, s0) to
// (b1, s1): negative when the pool's balance per share fell.
func Growth(b0, s0, b1, s1 *big.Int) float64 {
	r := new(big.Rat).Quo(PricePerShare(b1, s1), PricePerShare(b0, s0))
	f, _ := r.Float64()
	return f - 1
}

// AnnualRate turns growth over elapsed time into a yearly compounded rate.
func AnnualRate(growth float64, elapsed time.Duration) (float64, error) {
	days := elapsed.Hours() / 24
	if days <= 0 || growth <= -1 {
		return 0, errors.New("no rate over this span")
	}
	return math.Pow(1+growth, 365/days) - 1, nil
}

// EffectiveSupplyRate is the yearly rate lenders receive at the quoted
// supply and borrow rates, exp(supply * ln(1 + borrow) / borrow) - 1. The
// quoted supply rate is derived from a compounded borrow rate, so it is
// neither simple nor effective. The formula holds only without margin
// debt. Zero or invalid inputs have no rate.
func EffectiveSupplyRate(supplyAPR, borrowAPR string) (float64, error) {
	s, err := strconv.ParseFloat(supplyAPR, 64)
	if err != nil {
		return 0, fmt.Errorf("supply rate %q: %w", supplyAPR, err)
	}
	b, err := strconv.ParseFloat(borrowAPR, 64)
	if err != nil {
		return 0, fmt.Errorf("borrow rate %q: %w", borrowAPR, err)
	}
	if !(s > 0) || !(b > 0) || math.IsInf(s, 0) || math.IsInf(b, 0) || s > 10 || b > 10 {
		return 0, fmt.Errorf("no rate from supply %q and borrow %q", supplyAPR, borrowAPR)
	}
	r := math.Expm1(s * math.Log1p(b) / b)
	if !(r > 0) || math.IsInf(r, 0) {
		return 0, fmt.Errorf("no rate from supply %q and borrow %q", supplyAPR, borrowAPR)
	}
	return r, nil
}
