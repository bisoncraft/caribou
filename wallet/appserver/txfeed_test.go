//go:build !live

package appserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bisoncraft/caribou/wallet/core"
	"github.com/bisoncraft/caribou/wallet/txdb"
)

// feedResponse is the /api/txfeed response.
type feedResponse struct {
	OK         bool           `json:"ok"`
	Msg        string         `json:"msg"`
	Txs        []*txdb.FeedTx `json:"txs"`
	Cursor     string         `json:"cursor"`
	CursorTime uint64         `json:"cursorTime"`
	More       bool           `json:"more"`
}

func newFeedServer(t *testing.T) (*AppServer, *TCore) {
	t.Helper()
	s, c, shutdown := newTServer(t, false)
	t.Cleanup(shutdown)
	db, err := txdb.New(filepath.Join(t.TempDir(), "tx.db"), tLogger)
	if err != nil {
		t.Fatalf("txdb.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	c.feedDB = db
	ndb := db.NetworkTxDB(0)
	for _, wt := range []*txdb.WalletTransaction{
		{Type: txdb.Send, ID: "s1", Amount: 1, NetworkID: 0, AssetID: 0, Timestamp: 300},
		{Type: txdb.Receive, ID: "r1", Amount: 2, NetworkID: 0, AssetID: 0, Timestamp: 200},
		{Type: txdb.Swap, ID: "w1", Amount: 3, NetworkID: 0, AssetID: 0, Timestamp: 100},
	} {
		if err := ndb.StoreTx(wt); err != nil {
			t.Fatalf("StoreTx: %v", err)
		}
	}
	return s, c
}

func postFeed(t *testing.T, s *AppServer, body string) feedResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	s.apiTxFeed(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	var resp feedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad response %q: %v", rec.Body.String(), err)
	}
	return resp
}

func feedIDs(resp feedResponse) []string {
	ids := make([]string, len(resp.Txs))
	for i, ft := range resp.Txs {
		ids[i] = ft.ID
	}
	return ids
}

// TestAPITxFeed checks the request and response of /api/txfeed: a missing or
// null type list includes every type and an empty one returns nothing, the
// cursor pages, a bad cursor is an error, and no wallets returns an empty page.
func TestAPITxFeed(t *testing.T) {
	s, c := newFeedServer(t)

	// No wallets: an empty page, not an error.
	resp := postFeed(t, s, `{}`)
	if !resp.OK || len(resp.Txs) != 0 || resp.More || resp.Cursor != "" {
		t.Fatalf("no wallets: %+v", resp)
	}

	c.feedAssets = []uint32{0}
	for _, body := range []string{`{}`, `{"types":null}`} {
		resp = postFeed(t, s, body)
		if !resp.OK || strings.Join(feedIDs(resp), ",") != "s1,r1,w1" || c.feedTypes != nil {
			t.Fatalf("%s: ids %v, types %v; want s1,r1,w1 and nil types", body, feedIDs(resp), c.feedTypes)
		}
	}
	resp = postFeed(t, s, `{"types":[]}`)
	if !resp.OK || len(resp.Txs) != 0 || c.feedTypes == nil {
		t.Fatalf("empty type list: ids %v, types %#v; want none", feedIDs(resp), c.feedTypes)
	}
	resp = postFeed(t, s, `{"types":[3]}`)
	if !resp.OK || strings.Join(feedIDs(resp), ",") != "w1" {
		t.Fatalf("swaps: ids %v", feedIDs(resp))
	}

	// Paging, and the response fields.
	resp = postFeed(t, s, `{"n":2}`)
	if !resp.OK || strings.Join(feedIDs(resp), ",") != "s1,r1" || !resp.More || resp.Cursor == "" || resp.CursorTime != 200 {
		t.Fatalf("first page: %+v", resp)
	}
	if resp.Txs[0].Time != 300 || resp.Txs[0].Amount != 1 {
		t.Fatalf("first row: time %d amount %d", resp.Txs[0].Time, resp.Txs[0].Amount)
	}
	b, _ := json.Marshal(map[string]any{"n": 2, "cursor": resp.Cursor})
	resp = postFeed(t, s, string(b))
	if !resp.OK || strings.Join(feedIDs(resp), ",") != "w1" || resp.More || resp.CursorTime != 100 {
		t.Fatalf("second page: %+v", resp)
	}

	// The raw row has the transaction's own fields and "time" side by side.
	rec := httptest.NewRecorder()
	s.apiTxFeed(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"n":1}`)))
	var raw struct {
		Txs []map[string]json.RawMessage `json:"txs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil || len(raw.Txs) != 1 {
		t.Fatalf("raw response %q: %v", rec.Body.String(), err)
	}
	for _, field := range []string{"id", "networkID", "assetID", "timestamp", "type", "time"} {
		if _, ok := raw.Txs[0][field]; !ok {
			t.Fatalf("row has no %q field: %s", field, rec.Body.String())
		}
	}

	// Bad cursors are errors.
	for _, cursor := range []string{"!!!", "AQ", strings.Repeat("A", 50000)} {
		b, _ := json.Marshal(map[string]any{"cursor": cursor})
		if resp := postFeed(t, s, string(b)); resp.OK {
			t.Fatalf("cursor %.10q accepted", cursor)
		}
	}
}

// TestTxFeedRouting sends requests through the real mux: /api/txfeed has the
// login and terms checks of /api/txhistoryticker.
func TestTxFeedRouting(t *testing.T) {
	s, c := newFeedServer(t)
	c.feedAssets = []uint32{0}
	const authToken = "00112233445566778899aabbccddeeff"
	s.authMtx.Lock()
	s.authTokens[authToken] = true
	s.authMtx.Unlock()
	post := func(path string, authed bool) int {
		t.Helper()
		req := httptest.NewRequest("POST", "http://127.0.0.1"+path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		if authed {
			req.AddCookie(&http.Cookie{Name: authCK, Value: authToken})
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, authed := range []bool{false, true} {
		for _, accepted := range []string{"", termsVersion} {
			if authed && accepted != "" {
				continue // admitted; the test core has no ticker history
			}
			c.acceptedTerms = accepted
			want := post("/api/txhistoryticker", authed)
			if want != http.StatusUnauthorized && want != http.StatusForbidden {
				t.Fatalf("authed %v, terms %q: /api/txhistoryticker code %d, want a rejection", authed, accepted, want)
			}
			if got := post("/api/txfeed", authed); got != want {
				t.Fatalf("authed %v, terms %q: /api/txfeed code %d, /api/txhistoryticker %d", authed, accepted, got, want)
			}
		}
	}
	c.feedCalls = 0
	c.acceptedTerms = ""
	post("/api/txfeed", false)
	post("/api/txfeed", true)
	if c.feedCalls != 0 {
		t.Fatalf("TxFeed ran %d times for rejected requests", c.feedCalls)
	}
	c.acceptedTerms = termsVersion
	if code := post("/api/txfeed", true); code != http.StatusOK || c.feedCalls != 1 {
		t.Fatalf("accepted, authed: code %d, %d calls", code, c.feedCalls)
	}
}

// TestIntentsSwapsUnavailableCode checks that an unavailable swap engine
// reaches the frontend as its own error code, which the frontend reads as no
// swaps, while other failures to read them carry no code.
func TestIntentsSwapsUnavailableCode(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	get := func() (resp struct {
		OK   bool   `json:"ok"`
		Msg  string `json:"msg"`
		Code *int   `json:"code"`
	}) {
		rec := httptest.NewRecorder()
		s.apiIntentsSwaps(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("bad response %q: %v", rec.Body.String(), err)
		}
		return resp
	}

	// A Core without a swap engine.
	_, c.intentsSwapsErr = (&core.Core{}).IntentsSwaps()
	if c.intentsSwapsErr == nil {
		t.Fatal("no error from a Core without a swap engine")
	}
	resp := get()
	// 40 is intentsUnavailableErr, which shared/src/intents.ts names
	// intentsUnavailableCode.
	if resp.OK || resp.Code == nil || *resp.Code != 40 || resp.Msg != "cross-chain swap engine not available" {
		t.Fatalf("unavailable engine: got ok %v, code %v, msg %q", resp.OK, resp.Code, resp.Msg)
	}

	c.intentsSwapsErr = errors.New("read error")
	if resp = get(); resp.OK || resp.Code != nil || resp.Msg != "read error" {
		t.Fatalf("read error: got ok %v, code %v, msg %q", resp.OK, resp.Code, resp.Msg)
	}
}
