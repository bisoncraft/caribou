package nearrpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
)

// byteArray encodes s the way nearcore transmits call_function results: a
// JSON array of byte values.
func byteArray(s string) []int {
	a := make([]int, len(s))
	for i := 0; i < len(s); i++ {
		a[i] = int(s[i])
	}
	return a
}

func newTestViewClient(t *testing.T, regular, archival *fakeRPCServer) *ViewClient {
	t.Helper()
	cfg := &ViewClientConfig{Net: util.Mainnet, Endpoints: []string{regular.srv.URL}}
	if archival != nil {
		cfg.ArchivalEndpoints = []string{archival.srv.URL}
	} else {
		cfg.Net = util.Simnet // no default archival endpoints
	}
	c, err := NewViewClient(cfg, testLogger)
	if err != nil {
		t.Fatalf("NewViewClient: %v", err)
	}
	return c
}

func TestViewClientCallFunction(t *testing.T) {
	srv := newFakeRPCServer(t)
	var lastParams map[string]any
	srv.handle("query", func(params json.RawMessage) (any, *Error) {
		lastParams = nil
		_ = json.Unmarshal(params, &lastParams)
		args, _ := base64.StdEncoding.DecodeString(lastParams["args_base64"].(string))
		switch lastParams["method_name"] {
		case "get_mca_by_wallet":
			if string(args) != `{"wallet":{"EVM":"ab"}}` {
				t.Errorf("args not passed through: %s", args)
			}
			return map[string]any{"result": byteArray("null"), "logs": []string{}, "block_height": 7, "block_hash": "HASH7"}, nil
		case "get_nonce":
			return map[string]any{"result": byteArray(`"90"`), "logs": []string{"l"}, "block_height": 8, "block_hash": "HASH8"}, nil
		case "nothing":
			return map[string]any{"result": []int{}, "block_height": 8, "block_hash": "HASH8"}, nil
		case "panics":
			return map[string]any{"error": "wasm execution failed", "block_height": 8, "block_hash": "HASH8"}, nil
		case "noref":
			return map[string]any{"result": byteArray("1")}, nil
		case "otherblock":
			return map[string]any{"result": byteArray("1"), "block_height": 9, "block_hash": "HASH9"}, nil
		}
		return nil, &Error{Code: -32000, Message: "Server error", Cause: &ErrorCause{Name: "UNKNOWN_ACCOUNT"}}
	})
	c := newTestViewClient(t, srv, nil)
	ctx := context.Background()

	// A named block is passed as block_id, and an authoritative null comes
	// back as the bytes "null".
	res, err := c.CallFunction(ctx, "multica.near", "get_mca_by_wallet", []byte(`{"wallet":{"EVM":"ab"}}`), "HASH7")
	if err != nil {
		t.Fatalf("CallFunction: %v", err)
	}
	if string(res.Result) != "null" || res.BlockHeight != 7 || res.BlockHash != "HASH7" {
		t.Fatalf("wrong result %+v", res)
	}
	if lastParams["block_id"] != "HASH7" || lastParams["finality"] != nil {
		t.Fatalf("block selector not passed: %v", lastParams)
	}

	// No block hash reads at finality final.
	res, err = c.CallFunction(ctx, "rhea001569.multica.near", "get_nonce", nil, "")
	if err != nil {
		t.Fatalf("CallFunction: %v", err)
	}
	if string(res.Result) != `"90"` || len(res.Logs) != 1 || res.BlockHash != "HASH8" {
		t.Fatalf("wrong result %+v", res)
	}
	if lastParams["finality"] != "final" || lastParams["block_id"] != nil {
		t.Fatalf("finality not passed: %v", lastParams)
	}
	if args, _ := base64.StdEncoding.DecodeString(lastParams["args_base64"].(string)); string(args) != "{}" {
		t.Fatalf("nil args not sent as {}: %q", args)
	}

	// An empty return is empty, not null.
	if res, err = c.CallFunction(ctx, "x.near", "nothing", nil, ""); err != nil || res.Result == nil || len(res.Result) != 0 {
		t.Fatalf("empty return: %v, %+v", err, res)
	}

	// Failures are errors, never results.
	for _, m := range []string{"panics", "noref", "unknown"} {
		if _, err := c.CallFunction(ctx, "x.near", m, nil, ""); err == nil {
			t.Fatalf("%s: expected error", m)
		}
	}
	// A result for another block than the one named is refused; at
	// finality final any block is the answer.
	if _, err := c.CallFunction(ctx, "x.near", "otherblock", nil, "HASH8"); err == nil {
		t.Fatalf("result from another block accepted")
	}
	if res, err := c.CallFunction(ctx, "x.near", "otherblock", nil, ""); err != nil || res.BlockHash != "HASH9" {
		t.Fatalf("final read: %+v, %v", res, err)
	}
}

func TestViewClientViewAccount(t *testing.T) {
	srv := newFakeRPCServer(t)
	srv.handle("query", func(json.RawMessage) (any, *Error) {
		return map[string]any{
			"amount":               "157608019447165699999630",
			"locked":               "0",
			"code_hash":            "11111111111111111111111111111111",
			"global_contract_hash": "FDX6nYTmwVVwkjSXwFZ8xRjkPsyU1BEt1QqB9TbXwD11",
			"storage_usage":        494,
			"block_height":         225016693,
			"block_hash":           "4jRBh7o3ND46sRyPzqLenVKarw2NcCYxnwf72aEfehHH",
		}, nil
	})
	c := newTestViewClient(t, srv, nil)
	v, err := c.ViewAccount(context.Background(), "rhea001569.multica.near", "4jRBh7o3ND46sRyPzqLenVKarw2NcCYxnwf72aEfehHH")
	if err != nil {
		t.Fatalf("ViewAccount: %v", err)
	}
	if v.GlobalContractHash != "FDX6nYTmwVVwkjSXwFZ8xRjkPsyU1BEt1QqB9TbXwD11" || v.StorageUsage != 494 || v.BlockHeight != 225016693 {
		t.Fatalf("wrong account view %+v", v)
	}
	if _, err := c.ViewAccount(context.Background(), "rhea001569.multica.near", "OTHERHASH"); err == nil {
		t.Fatalf("account view from another block accepted")
	}
	if v, err = c.ViewAccount(context.Background(), "rhea001569.multica.near", ""); err != nil || v.BlockHash == "" {
		t.Fatalf("final account view: %+v, %v", v, err)
	}
}

func TestViewClientBlocks(t *testing.T) {
	srv := newFakeRPCServer(t)
	const ts = 1794949549020383055
	srv.handle("block", func(params json.RawMessage) (any, *Error) {
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		hash := "FINALHASH"
		if id, ok := p["block_id"].(string); ok {
			hash = id
			if id == "MISMATCH" {
				hash = "OTHER"
			}
		}
		return map[string]any{"header": map[string]any{
			"height": 225016693, "hash": hash, "prev_hash": "PREV", "timestamp": uint64(ts),
		}}, nil
	})
	c := newTestViewClient(t, srv, nil)
	ctx := context.Background()

	h, err := c.FinalBlock(ctx)
	if err != nil {
		t.Fatalf("FinalBlock: %v", err)
	}
	if h.Hash != "FINALHASH" || h.Height != 225016693 || h.PrevHash != "PREV" || !h.Timestamp.Equal(time.Unix(0, ts)) {
		t.Fatalf("wrong header %+v", h)
	}
	if h, err = c.BlockByHash(ctx, "4jRB"); err != nil || h.Hash != "4jRB" {
		t.Fatalf("BlockByHash: %v, %+v", err, h)
	}
	if _, err = c.BlockByHash(ctx, "MISMATCH"); err == nil {
		t.Fatalf("hash mismatch accepted")
	}
}

func TestViewClientTxStatusArchivalFallback(t *testing.T) {
	unknown := &Error{Code: -32000, Name: "HANDLER_ERROR", Message: "Server error",
		Cause: &ErrorCause{Name: "UNKNOWN_TRANSACTION"}}
	result := map[string]any{"final_execution_status": "FINAL", "receipts_outcome": []any{}}

	regular := newFakeRPCServer(t)
	archival := newFakeRPCServer(t)
	var regularKnows bool
	var waitSeen string
	regular.handle("EXPERIMENTAL_tx_status", func(params json.RawMessage) (any, *Error) {
		var p map[string]string
		_ = json.Unmarshal(params, &p)
		waitSeen = p["wait_until"]
		if p["sender_account_id"] != "intents.near" {
			t.Errorf("sender not passed: %v", p)
		}
		if regularKnows {
			return result, nil
		}
		return nil, unknown
	})
	archival.handle("EXPERIMENTAL_tx_status", func(json.RawMessage) (any, *Error) {
		return result, nil
	})
	c := newTestViewClient(t, regular, archival)
	ctx := context.Background()

	// Unknown on the regular endpoint: answered by the archival endpoint.
	raw, err := c.TxStatus(ctx, "1aqc", "intents.near", TxWaitFinal)
	if err != nil {
		t.Fatalf("TxStatus: %v", err)
	}
	if !json.Valid(raw) || archival.callCount("EXPERIMENTAL_tx_status") != 1 || waitSeen != TxWaitFinal {
		t.Fatalf("archival fallback not used: %s", raw)
	}

	// Known on the regular endpoint: no archival request.
	regularKnows = true
	if _, err = c.TxStatus(ctx, "1aqc", "intents.near", TxWaitNone); err != nil {
		t.Fatalf("TxStatus: %v", err)
	}
	if archival.callCount("EXPERIMENTAL_tx_status") != 1 {
		t.Fatalf("archival queried for a transaction the regular endpoint served")
	}

	// Unknown everywhere: the classification survives.
	regularKnows = false
	archival.handle("EXPERIMENTAL_tx_status", func(json.RawMessage) (any, *Error) { return nil, unknown })
	if _, err = c.TxStatus(ctx, "1aqc", "intents.near", TxWaitNone); !IsUnknownTransaction(err) {
		t.Fatalf("expected unknown transaction, got %v", err)
	}

	// Without an archival endpoint the regular answer stands.
	solo := newTestViewClient(t, regular, nil)
	if _, err = solo.TxStatus(ctx, "1aqc", "intents.near", TxWaitNone); !IsUnknownTransaction(err) {
		t.Fatalf("expected unknown transaction, got %v", err)
	}
}

func TestViewClientBlockByHashArchivalFallback(t *testing.T) {
	cause := func(name string) *Error {
		return &Error{Code: -32000, Name: "HANDLER_ERROR", Message: "Server error", Cause: &ErrorCause{Name: name}}
	}
	header := map[string]any{"header": map[string]any{"height": 7, "hash": "OLD", "prev_hash": "PREV", "timestamp": 1_000}}
	regular, archival := newFakeRPCServer(t), newFakeRPCServer(t)
	var regularErr *Error
	regular.handle("block", func(json.RawMessage) (any, *Error) {
		if regularErr != nil {
			return nil, regularErr
		}
		return header, nil
	})
	archival.handle("block", func(json.RawMessage) (any, *Error) { return header, nil })
	c := newTestViewClient(t, regular, archival)
	ctx := context.Background()
	for i, name := range []string{"UNKNOWN_BLOCK", "GARBAGE_COLLECTED_BLOCK"} {
		regularErr = cause(name)
		if h, err := c.BlockByHash(ctx, "OLD"); err != nil || h.Height != 7 || archival.callCount("block") != i+1 {
			t.Fatalf("%s: %+v, %v", name, h, err)
		}
	}
	// Another error is not retried on the archival endpoints.
	regularErr = cause("INTERNAL_ERROR")
	if _, err := c.BlockByHash(ctx, "OLD"); err == nil || archival.callCount("block") != 2 {
		t.Fatalf("other error: %v", err)
	}
	// The archival answer is checked against the requested hash too.
	regularErr = cause("UNKNOWN_BLOCK")
	if _, err := c.BlockByHash(ctx, "NEW"); err == nil {
		t.Fatalf("mismatched archival header accepted")
	}
	regularErr = nil
	if _, err := c.BlockByHash(ctx, "OLD"); err != nil || archival.callCount("block") != 3 {
		t.Fatalf("served block: %v", err)
	}
}

func TestViewClientCallFunctionQuorum(t *testing.T) {
	answer := func(result string, hash string) func(json.RawMessage) (any, *Error) {
		return func(json.RawMessage) (any, *Error) {
			return map[string]any{"result": byteArray(result), "block_height": 7, "block_hash": hash}, nil
		}
	}
	a, b, d := newFakeRPCServer(t), newFakeRPCServer(t), newFakeRPCServer(t)
	for _, srv := range []*fakeRPCServer{a, b, d} {
		srv.handle("query", answer("null", "HASH7"))
	}
	c, err := NewViewClient(&ViewClientConfig{Net: util.Testnet, Endpoints: []string{a.srv.URL, b.srv.URL, d.srv.URL}}, testLogger)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", []byte(`{}`), "HASH7")
	if err != nil || len(res) != 3 || string(res[0].Result) != "null" || res[0].Endpoint != a.srv.URL || res[2].Endpoint != d.srv.URL {
		t.Fatalf("CallFunctionQuorum = %+v, %v", res, err)
	}
	if a.callCount("query") != 1 || b.callCount("query") != 1 || d.callCount("query") != 1 {
		t.Fatalf("not every endpoint asked")
	}
	if _, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, ""); err == nil {
		t.Fatalf("finality read accepted")
	}
	// An endpoint that does not know the block abstains; two answers are
	// a quorum.
	b.handle("query", func(json.RawMessage) (any, *Error) {
		return nil, &Error{Code: -32000, Message: "Server error", Cause: &ErrorCause{Name: "UNKNOWN_BLOCK"}}
	})
	if res, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, "HASH7"); err != nil ||
		len(res) != 2 || res[0].Endpoint != a.srv.URL || res[1].Endpoint != d.srv.URL {
		t.Fatalf("abstaining endpoint: %+v, %v", res, err)
	}
	// A second abstention leaves one answer, short of the quorum.
	d.setHTTPErr(true)
	if _, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, "HASH7"); err == nil ||
		!strings.Contains(err.Error(), "1 of 3 endpoints answered") {
		t.Fatalf("one answer accepted: %v", err)
	}
	d.setHTTPErr(false)
	// Any other JSON-RPC error, an answer for another block, and answers
	// at different heights fail the call rather than abstaining.
	b.handle("query", func(json.RawMessage) (any, *Error) {
		return nil, &Error{Code: -32000, Message: "Server error", Cause: &ErrorCause{Name: "UNKNOWN_ACCOUNT"}}
	})
	if _, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, "HASH7"); err == nil {
		t.Fatalf("erroring endpoint abstained")
	}
	b.handle("query", func(json.RawMessage) (any, *Error) {
		return map[string]any{"result": byteArray("null"), "block_height": 8, "block_hash": "HASH7"}, nil
	})
	if _, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, "HASH7"); err == nil {
		t.Fatalf("height disagreement ignored")
	}
	b.handle("query", answer("null", "HASH6"))
	if _, err := c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, "HASH7"); err == nil {
		t.Fatalf("other-block answer ignored")
	}
	// A disagreeing answer is returned for the caller to reject.
	b.handle("query", answer(`"rhea000001.multica.near"`, "HASH7"))
	res, err = c.CallFunctionQuorum(ctx, "multica.near", "get_mca_by_wallet", nil, "HASH7")
	if err != nil || len(res) != 3 || string(res[1].Result) != `"rhea000001.multica.near"` {
		t.Fatalf("disagreeing answer: %+v, %v", res, err)
	}
}

func TestViewClientBlockByHashQuorum(t *testing.T) {
	header := func(hash string, ts uint64) func(json.RawMessage) (any, *Error) {
		return func(json.RawMessage) (any, *Error) {
			return map[string]any{"header": map[string]any{"height": 7, "hash": hash, "prev_hash": "PREV", "timestamp": ts}}, nil
		}
	}
	a, b := newFakeRPCServer(t), newFakeRPCServer(t)
	a.handle("block", header("HASH7", 1_000))
	b.handle("block", header("HASH7", 2_000))
	c, err := NewViewClient(&ViewClientConfig{Net: util.Testnet, Endpoints: []string{a.srv.URL, b.srv.URL}}, testLogger)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hs, err := c.BlockByHashQuorum(ctx, "HASH7")
	if err != nil || len(hs) != 2 || !hs[0].Timestamp.Equal(time.Unix(0, 1_000)) || !hs[1].Timestamp.Equal(time.Unix(0, 2_000)) ||
		hs[1].Endpoint != b.srv.URL {
		t.Fatalf("BlockByHashQuorum = %+v, %v", hs, err)
	}
	if a.callCount("block") != 1 || b.callCount("block") != 1 {
		t.Fatalf("not every endpoint asked")
	}
	if _, err := c.BlockByHashQuorum(ctx, ""); err == nil {
		t.Fatalf("unnamed block accepted")
	}
	b.handle("block", header("HASH6", 2_000))
	if _, err := c.BlockByHashQuorum(ctx, "HASH7"); err == nil {
		t.Fatalf("other-block answer ignored")
	}
	// With two endpoints configured, both must answer.
	b.setHTTPErr(true)
	if _, err := c.BlockByHashQuorum(ctx, "HASH7"); err == nil {
		t.Fatalf("one of two endpoints accepted")
	}
}

// TestViewClientSimnetQuorum allows the simnet harness's single node to
// corroborate alone, and no other network.
func TestViewClientSimnetQuorum(t *testing.T) {
	a := newFakeRPCServer(t)
	a.handle("block", func(json.RawMessage) (any, *Error) {
		return map[string]any{"header": map[string]any{"height": 7, "hash": "HASH7", "prev_hash": "PREV", "timestamp": 1_000}}, nil
	})
	for net, ok := range map[util.Network]bool{util.Simnet: true, util.Testnet: false, util.Mainnet: false} {
		c, err := NewViewClient(&ViewClientConfig{Net: net, Endpoints: []string{a.srv.URL}, ArchivalEndpoints: []string{a.srv.URL}}, testLogger)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.BlockByHashQuorum(context.Background(), "HASH7"); (err == nil) != ok {
			t.Errorf("%s single-endpoint quorum: %v", net, err)
		}
	}
}

// TestViewClientQuorumVoters keeps the quorum voters apart from the
// ordinary endpoints: quorum reads ask only the voters, and ordinary reads
// only the regular endpoints.
func TestViewClientQuorumVoters(t *testing.T) {
	regular, v1, v2 := newFakeRPCServer(t), newFakeRPCServer(t), newFakeRPCServer(t)
	hdr := func(json.RawMessage) (any, *Error) {
		return map[string]any{"header": map[string]any{"height": 7, "hash": "h", "timestamp": 1}}, nil
	}
	for _, s := range []*fakeRPCServer{regular, v1, v2} {
		s.handle("block", hdr)
	}
	c, err := NewViewClient(&ViewClientConfig{Net: util.Mainnet, Endpoints: []string{regular.srv.URL},
		QuorumEndpoints: []string{v1.srv.URL, v2.srv.URL}}, testLogger)
	if err != nil {
		t.Fatal(err)
	}
	if hs, err := c.BlockByHashQuorum(context.Background(), "h"); err != nil || len(hs) != 2 {
		t.Fatalf("quorum read: %d headers, %v", len(hs), err)
	}
	if regular.callCount("block") != 0 || v1.callCount("block") != 1 || v2.callCount("block") != 1 {
		t.Fatalf("quorum calls: regular %d, voters %d %d", regular.callCount("block"), v1.callCount("block"), v2.callCount("block"))
	}
	if _, err := c.BlockByHash(context.Background(), "h"); err != nil {
		t.Fatal(err)
	}
	if regular.callCount("block") != 1 || v1.callCount("block") != 1 || v2.callCount("block") != 1 {
		t.Fatalf("ordinary read reached a voter: regular %d, voters %d %d", regular.callCount("block"), v1.callCount("block"), v2.callCount("block"))
	}

	// The defaults: mainnet voters are their own list, without the
	// endpoint broadcasts reach last, and Intear is never an ordinary
	// endpoint.
	for _, ep := range DefaultRPCEndpoints[util.Mainnet] {
		if strings.Contains(ep, "intea") {
			t.Fatalf("Intear is an ordinary endpoint: %v", DefaultRPCEndpoints[util.Mainnet])
		}
	}
	d, err := NewViewClient(&ViewClientConfig{Net: util.Mainnet}, testLogger)
	if err != nil {
		t.Fatal(err)
	}
	if got := endpointURLs(d.quorum); !sameList(got, DefaultQuorumEndpoints[util.Mainnet]) {
		t.Fatalf("default voters %v", got)
	}
	if got := endpointURLs(d.rpc); !sameList(got, DefaultRPCEndpoints[util.Mainnet]) {
		t.Fatalf("default ordinary endpoints %v", got)
	}
}

func endpointURLs(c *Client) []string {
	c.mtx.Lock()
	defer c.mtx.Unlock()
	out := make([]string, len(c.endpoints))
	for i, ep := range c.endpoints {
		out[i] = ep.url
	}
	return out
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestViewClientTxUnknownEverywhere requires UNKNOWN_TRANSACTION from every
// regular and archival endpoint. A result, any other RPC error, a transport
// failure, a timeout, and missing archival coverage are inconclusive.
func TestViewClientTxUnknownEverywhere(t *testing.T) {
	unknown := &Error{Code: -32000, Name: "HANDLER_ERROR", Message: "Server error",
		Cause: &ErrorCause{Name: "UNKNOWN_TRANSACTION"}}
	internal := &Error{Code: -32000, Name: "INTERNAL_ERROR", Message: "Internal error",
		Cause: &ErrorCause{Name: "INTERNAL_ERROR"}}
	invalid := &Error{Code: -32602, Name: "REQUEST_VALIDATION_ERROR", Message: "Parse error",
		Cause: &ErrorCause{Name: "PARSE_ERROR"}}
	gc := &Error{Code: -32000, Name: "HANDLER_ERROR", Message: "Server error",
		Cause: &ErrorCause{Name: "GARBAGE_COLLECTED_BLOCK"}}
	result := map[string]any{"final_execution_status": "FINAL", "receipts_outcome": []any{}}
	answer := func(res any, err *Error) func(json.RawMessage) (any, *Error) {
		return func(json.RawMessage) (any, *Error) { return res, err }
	}
	ctx := context.Background()

	type setup struct {
		regular, archival []*fakeRPCServer
	}
	build := func(t *testing.T, nRegular, nArchival int) (*ViewClient, setup) {
		t.Helper()
		var s setup
		cfg := &ViewClientConfig{Net: util.Simnet}
		for range nRegular {
			f := newFakeRPCServer(t)
			f.handle("EXPERIMENTAL_tx_status", answer(nil, unknown))
			s.regular = append(s.regular, f)
			cfg.Endpoints = append(cfg.Endpoints, f.srv.URL)
		}
		for range nArchival {
			f := newFakeRPCServer(t)
			f.handle("EXPERIMENTAL_tx_status", answer(nil, unknown))
			s.archival = append(s.archival, f)
			cfg.ArchivalEndpoints = append(cfg.ArchivalEndpoints, f.srv.URL)
		}
		c, err := NewViewClient(cfg, testLogger)
		if err != nil {
			t.Fatal(err)
		}
		return c, s
	}

	c, s := build(t, 2, 2)
	if !c.TxUnknownEverywhere(ctx, "h", "intents.near") {
		t.Fatal("unknown on every endpoint not concluded")
	}
	for _, f := range append(s.regular, s.archival...) {
		if n := f.callCount("EXPERIMENTAL_tx_status"); n != 1 {
			t.Fatalf("endpoint asked %d times", n)
		}
	}

	for _, tc := range []struct {
		name     string
		archival bool
		alter    func(f *fakeRPCServer)
	}{
		{"regular result", false, func(f *fakeRPCServer) { f.handle("EXPERIMENTAL_tx_status", answer(result, nil)) }},
		{"archival result", true, func(f *fakeRPCServer) { f.handle("EXPERIMENTAL_tx_status", answer(result, nil)) }},
		{"internal error", true, func(f *fakeRPCServer) { f.handle("EXPERIMENTAL_tx_status", answer(nil, internal)) }},
		{"invalid params", false, func(f *fakeRPCServer) { f.handle("EXPERIMENTAL_tx_status", answer(nil, invalid)) }},
		{"garbage-collected block", false, func(f *fakeRPCServer) { f.handle("EXPERIMENTAL_tx_status", answer(nil, gc)) }},
		{"method not found", true, func(f *fakeRPCServer) { f.handle("EXPERIMENTAL_tx_status", nil) }},
		{"HTTP failure", true, func(f *fakeRPCServer) {
			f.mtx.Lock()
			f.httpErr = true
			f.mtx.Unlock()
		}},
		{"unreachable", false, func(f *fakeRPCServer) { f.srv.Close() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := build(t, 2, 2)
			target := s.regular[1]
			if tc.archival {
				target = s.archival[1]
			}
			tc.alter(target)
			if c.TxUnknownEverywhere(ctx, "h", "intents.near") {
				t.Fatal("concluded unknown")
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		defer func(d time.Duration) { unknownSweepTimeout = d }(unknownSweepTimeout)
		unknownSweepTimeout = 50 * time.Millisecond
		c, s := build(t, 1, 1)
		s.archival[0].handle("EXPERIMENTAL_tx_status", func(json.RawMessage) (any, *Error) {
			time.Sleep(200 * time.Millisecond)
			return nil, unknown
		})
		if c.TxUnknownEverywhere(ctx, "h", "intents.near") {
			t.Fatal("concluded unknown past the sweep timeout")
		}
	})

	t.Run("no archival endpoints", func(t *testing.T) {
		c, _ := build(t, 2, 0)
		if c.TxUnknownEverywhere(ctx, "h", "intents.near") {
			t.Fatal("concluded unknown without archival coverage")
		}
	})
}

// TestViewClientArchivalReads reads a block by height and a view at a named
// block on the archival endpoints only.
func TestViewClientArchivalReads(t *testing.T) {
	regular, archival := newFakeRPCServer(t), newFakeRPCServer(t)
	archival.handle("block", func(json.RawMessage) (any, *Error) {
		return map[string]any{"header": map[string]any{"height": 7, "hash": "OLD", "prev_hash": "PREV", "timestamp": 1_000}}, nil
	})
	archival.handle("query", func(json.RawMessage) (any, *Error) {
		return map[string]any{"result": byteArray(`"ok"`), "logs": []string{}, "block_height": 7, "block_hash": "OLD"}, nil
	})
	c := newTestViewClient(t, regular, archival)
	ctx := context.Background()
	if h, err := c.ArchivalBlockByHeight(ctx, 7); err != nil || h.Hash != "OLD" {
		t.Fatalf("block: %+v, %v", h, err)
	}
	if _, err := c.ArchivalBlockByHeight(ctx, 8); err == nil {
		t.Fatal("block at another height accepted")
	}
	if res, err := c.ArchivalCallFunction(ctx, "c.near", "m", nil, "OLD"); err != nil || string(res.Result) != `"ok"` {
		t.Fatalf("view: %+v, %v", res, err)
	}
	if _, err := c.ArchivalCallFunction(ctx, "c.near", "m", nil, "NEW"); err == nil {
		t.Fatal("view at another block accepted")
	}
	if _, err := c.ArchivalCallFunction(ctx, "c.near", "m", nil, ""); err == nil {
		t.Fatal("archival view without a block")
	}
	if regular.callCount("block") != 0 || regular.callCount("query") != 0 {
		t.Fatal("regular endpoints asked")
	}
	noArchive := newTestViewClient(t, regular, nil)
	if _, err := noArchive.ArchivalBlockByHeight(ctx, 7); err == nil {
		t.Fatal("block without archival endpoints")
	}
}
