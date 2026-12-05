// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package nearrpc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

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
