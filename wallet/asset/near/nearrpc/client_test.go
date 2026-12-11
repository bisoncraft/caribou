// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package nearrpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
)

var testLogger = util.StdOutLogger("NEARRPCTEST", util.LevelError)

// fakeRPCServer is a scriptable NEAR JSON-RPC server.
type fakeRPCServer struct {
	t   *testing.T
	srv *httptest.Server

	mtx      sync.Mutex
	handlers map[string]func(params json.RawMessage) (any, *Error)
	calls    map[string]int
	httpErr  bool // respond 500 to everything
}

func newFakeRPCServer(t *testing.T) *fakeRPCServer {
	f := &fakeRPCServer{
		t:        t,
		handlers: make(map[string]func(json.RawMessage) (any, *Error)),
		calls:    make(map[string]int),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mtx.Lock()
		httpErr := f.httpErr
		f.mtx.Unlock()
		if httpErr {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var req jsonRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mtx.Lock()
		f.calls[req.Method]++
		handler := f.handlers[req.Method]
		f.mtx.Unlock()
		resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
		if handler == nil {
			resp.Error = &Error{Code: MethodNotFound, Message: "Method not found"}
		} else {
			params, _ := json.Marshal(req.Params)
			result, rpcErr := handler(params)
			if rpcErr != nil {
				resp.Error = rpcErr
			} else {
				b, err := json.Marshal(result)
				if err != nil {
					t.Errorf("error marshaling result: %v", err)
				}
				resp.Result = b
			}
		}
		if err := json.NewEncoder(w).Encode(&resp); err != nil {
			t.Errorf("error encoding response: %v", err)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRPCServer) handle(method string, handler func(json.RawMessage) (any, *Error)) {
	f.mtx.Lock()
	defer f.mtx.Unlock()
	f.handlers[method] = handler
}

func (f *fakeRPCServer) callCount(method string) int {
	f.mtx.Lock()
	defer f.mtx.Unlock()
	return f.calls[method]
}

func (f *fakeRPCServer) setHTTPErr(fail bool) {
	f.mtx.Lock()
	defer f.mtx.Unlock()
	f.httpErr = fail
}

// TestCallActiveNoFailover checks that CallActive sends only to the
// endpoint that last answered and reports a transport failure as
// endpointBad without trying another endpoint.
func TestCallActiveNoFailover(t *testing.T) {
	bad, good := newFakeRPCServer(t), newFakeRPCServer(t)
	for _, f := range []*fakeRPCServer{bad, good} {
		f.handle("status", func(json.RawMessage) (any, *Error) { return "ok", nil })
		f.handle("send_tx", func(json.RawMessage) (any, *Error) { return "sent", nil })
	}
	c, err := NewClient([]string{bad.srv.URL, good.srv.URL}, "", testLogger)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	bad.setHTTPErr(true)
	if _, err := c.Call(ctx, "status", nil); err != nil {
		t.Fatalf("Call: %v", err)
	}
	// The second endpoint answered, so it is active.
	if _, _, err := c.CallActive(ctx, "send_tx", nil); err != nil {
		t.Fatalf("CallActive: %v", err)
	}
	if bad.callCount("send_tx") != 0 || good.callCount("send_tx") != 1 {
		t.Fatalf("send_tx calls: bad %d, good %d", bad.callCount("send_tx"), good.callCount("send_tx"))
	}
	good.setHTTPErr(true)
	bad.setHTTPErr(false)
	_, endpointBad, err := c.CallActive(ctx, "send_tx", nil)
	if err == nil || !endpointBad {
		t.Fatalf("CallActive on a failing endpoint: err %v, endpointBad %v", err, endpointBad)
	}
	if bad.callCount("send_tx") != 0 {
		t.Fatal("CallActive failed over to another endpoint")
	}
	// An authoritative JSON-RPC error is not the endpoint's fault.
	good.setHTTPErr(false)
	good.handle("send_tx", func(json.RawMessage) (any, *Error) {
		return nil, &Error{Code: -32000, Message: "Server error", Cause: &ErrorCause{Name: "INVALID_TRANSACTION"}}
	})
	_, endpointBad, err = c.CallActive(ctx, "send_tx", nil)
	if err == nil || endpointBad || !IsCause(err, "INVALID_TRANSACTION") {
		t.Fatalf("authoritative error: err %v, endpointBad %v", err, endpointBad)
	}
}

// TestCallQuorum checks the quorum size, that every endpoint is awaited,
// that a silent endpoint abstains once the overall deadline passes, and
// that a caller's cancellation is reported as such.
func TestCallQuorum(t *testing.T) {
	ok := func(json.RawMessage) (any, *Error) { return "x", nil }
	a, b, slow := newFakeRPCServer(t), newFakeRPCServer(t), newFakeRPCServer(t)
	a.handle("status", ok)
	b.handle("status", ok)
	release := make(chan struct{})
	slow.handle("status", func(json.RawMessage) (any, *Error) {
		<-release
		return "x", nil
	})
	t.Cleanup(func() { close(release) }) // runs before the servers close

	oldTimeout := quorumTimeout
	quorumTimeout = 200 * time.Millisecond
	t.Cleanup(func() { quorumTimeout = oldTimeout })

	c, err := NewClient([]string{a.srv.URL, slow.srv.URL, b.srv.URL}, "", testLogger)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	answers, err := c.CallQuorum(context.Background(), "status", nil)
	if err != nil || len(answers) != 2 || answers[0].Endpoint != a.srv.URL || answers[1].Endpoint != b.srv.URL {
		t.Fatalf("CallQuorum = %+v, %v", answers, err)
	}
	if elapsed := time.Since(start); elapsed < quorumTimeout || elapsed > 5*time.Second {
		t.Fatalf("quorum call took %s, want the %s deadline", elapsed, quorumTimeout)
	}
	b.setHTTPErr(true)
	if _, err := c.CallQuorum(context.Background(), "status", nil); err == nil {
		t.Fatalf("one answer of three accepted")
	}

	// One configured endpoint is never a quorum outside simnet.
	solo, err := NewClient([]string{a.srv.URL}, "", testLogger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := solo.CallQuorum(context.Background(), "status", nil); err == nil {
		t.Fatalf("single endpoint accepted as a quorum")
	}
	solo.singleQuorum = true
	if answers, err := solo.CallQuorum(context.Background(), "status", nil); err != nil || len(answers) != 1 {
		t.Fatalf("simnet single endpoint: %+v, %v", answers, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.CallQuorum(ctx, "status", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled call: %v", err)
	}
}

// TestCallQuorumDuplicateEndpoints counts one endpoint listed twice, in
// any trivially different spelling, as one voter.
func TestCallQuorumDuplicateEndpoints(t *testing.T) {
	a := newFakeRPCServer(t)
	a.handle("status", func(json.RawMessage) (any, *Error) { return "x", nil })
	spellings := [][]string{
		{a.srv.URL, a.srv.URL},
		{a.srv.URL, a.srv.URL + "/"},
		{a.srv.URL, strings.Replace(a.srv.URL, "http://", "HTTP://", 1)},
	}
	for _, eps := range spellings {
		c, err := NewClient(eps, "", testLogger)
		if err != nil {
			t.Fatal(err)
		}
		if answers, err := c.CallQuorum(context.Background(), "status", nil); err == nil {
			t.Fatalf("%v: one endpoint counted as %d voters", eps, len(answers))
		}
		if n := a.callCount("status"); n == 0 {
			t.Fatalf("%v: endpoint not asked", eps)
		}
	}
	for raw, want := range map[string]string{
		"https://Rpc.Example.org:443/":    "https://rpc.example.org?",
		"https://rpc.example.org/v1//":    "https://rpc.example.org/v1?",
		"http://rpc.example.org:80":       "http://rpc.example.org?",
		"https://rpc.example.org:8443/x/": "https://rpc.example.org:8443/x?",
		"https://rpc.example.org/?key=1":  "https://rpc.example.org?key=1",
	} {
		if got := endpointKey(raw); got != want {
			t.Errorf("endpointKey(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestCallQuorumDeadlineKeepsErrors judges each reply by its own error: an
// endpoint answering with a JSON-RPC error fails the call even when another
// endpoint is still silent when the deadline passes.
func TestCallQuorumDeadlineKeepsErrors(t *testing.T) {
	a, b, dissent, slow := newFakeRPCServer(t), newFakeRPCServer(t), newFakeRPCServer(t), newFakeRPCServer(t)
	for _, s := range []*fakeRPCServer{a, b} {
		s.handle("status", func(json.RawMessage) (any, *Error) { return "x", nil })
	}
	dissent.handle("status", func(json.RawMessage) (any, *Error) {
		return nil, &Error{Code: -32000, Cause: &ErrorCause{Name: "UNKNOWN_ACCOUNT"}, Message: "account absent"}
	})
	release := make(chan struct{})
	slow.handle("status", func(json.RawMessage) (any, *Error) { <-release; return "x", nil })
	t.Cleanup(func() { close(release) })
	old := quorumTimeout
	quorumTimeout = 200 * time.Millisecond
	t.Cleanup(func() { quorumTimeout = old })
	c, err := NewClient([]string{a.srv.URL, b.srv.URL, dissent.srv.URL, slow.srv.URL}, "", testLogger)
	if err != nil {
		t.Fatal(err)
	}
	if answers, err := c.CallQuorum(context.Background(), "status", nil); err == nil || !strings.Contains(err.Error(), "UNKNOWN_ACCOUNT") &&
		!strings.Contains(err.Error(), "account absent") {
		t.Fatalf("error answer set aside after the deadline: %d answers, %v", len(answers), err)
	}
}

// TestCallQuorumNodeSideErrors checks that an endpoint reporting its own
// condition abstains, while a chain answer or an unrecognized cause fails
// the call.
func TestCallQuorumNodeSideErrors(t *testing.T) {
	ok := func(json.RawMessage) (any, *Error) { return "x", nil }
	a, b, odd := newFakeRPCServer(t), newFakeRPCServer(t), newFakeRPCServer(t)
	a.handle("query", ok)
	b.handle("query", ok)
	c, err := NewClient([]string{a.srv.URL, odd.srv.URL, b.srv.URL}, "", testLogger)
	if err != nil {
		t.Fatal(err)
	}
	cause := func(name string) *Error {
		return &Error{Name: "HANDLER_ERROR", Code: -32000, Message: "Server error", Cause: &ErrorCause{Name: name}}
	}
	abstain := map[string]*Error{
		"internal error":               {Name: "INTERNAL_ERROR", Code: -32000, Message: "Server error", Cause: &ErrorCause{Name: "INTERNAL_ERROR"}},
		"internal error without cause": {Name: "INTERNAL_ERROR", Code: -32000, Message: "Server error"},
		"unknown block":                cause("UNKNOWN_BLOCK"),
		"garbage collected block":      cause("GARBAGE_COLLECTED_BLOCK"),
		"unavailable shard":            cause("UNAVAILABLE_SHARD"),
		"not synced yet":               cause("NOT_SYNCED_YET"),
		"no synced blocks":             cause("NO_SYNCED_BLOCKS"),
		"timeout":                      cause("TIMEOUT_ERROR"),
	}
	for name, e := range abstain {
		odd.handle("query", func(json.RawMessage) (any, *Error) { return nil, e })
		if answers, err := c.CallQuorum(context.Background(), "query", nil); err != nil || len(answers) != 2 {
			t.Errorf("%s: %d answers, %v; want an abstention", name, len(answers), err)
		}
	}
	fail := map[string]*Error{
		"unknown account":             cause("UNKNOWN_ACCOUNT"),
		"contract error":              cause("CONTRACT_EXECUTION_ERROR"),
		"unrecognized cause":          cause("SOMETHING_NEW"),
		"validation error":            {Name: "REQUEST_VALIDATION_ERROR", Code: -32700, Message: "Parse error", Cause: &ErrorCause{Name: "PARSE_ERROR"}},
		"handler error without cause": {Name: "HANDLER_ERROR", Code: -32000, Message: "Server error"},
	}
	for name, e := range fail {
		odd.handle("query", func(json.RawMessage) (any, *Error) { return nil, e })
		if answers, err := c.CallQuorum(context.Background(), "query", nil); err == nil {
			t.Errorf("%s: set aside, %d answers", name, len(answers))
		}
	}
	// Two node-side abstentions leave one answer, short of the quorum.
	b.handle("query", func(json.RawMessage) (any, *Error) { return nil, cause("NOT_SYNCED_YET") })
	odd.handle("query", func(json.RawMessage) (any, *Error) { return nil, cause("UNAVAILABLE_SHARD") })
	if _, err := c.CallQuorum(context.Background(), "query", nil); err == nil {
		t.Fatal("one answer accepted after two abstentions")
	}
}
