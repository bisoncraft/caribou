// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// Package nearrpc is a NEAR JSON-RPC client with ranked-endpoint failover,
// and a read-only view client built on it. It registers no asset, so
// importing it does not add NEAR to the asset registry.
package nearrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/dexnet"
)

const (
	// rpcRequestTimeout bounds a single request to a single endpoint. Kept
	// short so a dead provider delays failover by seconds, not the full
	// former 30-second client timeout.
	rpcRequestTimeout = 10 * time.Second
	// corroborationSweepTimeout bounds a whole NoEndpointServes sweep across
	// every configured endpoint, not each endpoint individually -- without
	// it, a sweep over several endpoints that each take close to
	// rpcRequestTimeout to answer (a slow but live node, not a dead one)
	// could run for the better part of a minute. This runs on the
	// tipPoller goroutine, so an unbounded sweep also delays tip updates
	// and pending-tx reconciliation.
	corroborationSweepTimeout = 5 * time.Second
	// endpointCooldown is how long an endpoint sits out after a transport
	// or server failure before it is retried.
	endpointCooldown = time.Minute
)

// rpcEndpoint tracks the health of a single RPC provider URL.
type rpcEndpoint struct {
	url     string
	downTil time.Time
}

// Client is a minimal NEAR JSON-RPC client with ranked-endpoint failover.
// Requests go to the most recently successful endpoint first; endpoints that
// fail at the transport or HTTP layer are placed in a cooldown and skipped
// while any alternative is available.
type Client struct {
	httpClient *http.Client
	log        util.Logger

	mtx       sync.Mutex
	endpoints []*rpcEndpoint
	active    int

	// singleQuorum lets one answering endpoint satisfy CallQuorum. It is
	// set only for simnet, whose harness runs a single node.
	singleQuorum bool
}

// NewClient creates a Client over endpoints, ranked best first. torProxy
// is the address (host:port) of a SOCKS5 proxy; empty dials directly.
func NewClient(endpoints []string, torProxy string, log util.Logger) (*Client, error) {
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("no RPC endpoints provided")
	}

	// torproxy: dialer is replaced with the SOCKS5 dialer when a proxy is set
	transport := &http.Transport{
		MaxIdleConns:       2,
		IdleConnTimeout:    90 * time.Second,
		DisableCompression: true,
	}

	// Nil without a proxy, so the transport dials directly.
	transport.DialContext = dexnet.ProxyDialContext(torProxy)

	eps := make([]*rpcEndpoint, len(endpoints))
	for i, u := range endpoints {
		eps[i] = &rpcEndpoint{url: u}
	}

	return &Client{
		endpoints: eps,
		// torproxy: uses the transport above, proxied when configured
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   rpcRequestTimeout,
		},
		log: log,
	}, nil
}

// rpcRequestID is the JSON-RPC request id sent with every call. NEAR
// echoes it back unused; it is a fixed client identifier.
const rpcRequestID = "caribou"

type jsonRPCRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      string      `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *Error          `json:"error"`
}

type Error struct {
	Name    string          `json:"name"`
	Cause   *ErrorCause     `json:"cause"`
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type ErrorCause struct {
	Name string `json:"name"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("NEAR RPC error %d: %s: %s", e.Code, e.Message, string(e.Data))
}

// MethodNotFound is the standard JSON-RPC code for an unsupported
// method. Some public providers proxy only a subset of the NEAR API, so this
// is treated as an endpoint problem, not an authoritative response.
const MethodNotFound = -32601

// ResponseSizeLimit caps how much of an RPC response body is read. The
// largest legitimate response is a chunk, well under 1 MiB in practice;
// the cap keeps a broken or hostile public endpoint from ballooning memory
// while leaving generous headroom.
const ResponseSizeLimit = 1 << 22 // 4 MiB

// doRequest posts the request body to a single endpoint. endpointBad reports
// whether a failure should be attributed to the endpoint (failover candidate)
// rather than being an authoritative server-side response.
func (c *Client) doRequest(ctx context.Context, url string, body []byte) (_ json.RawMessage, endpointBad bool, _ error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, true, fmt.Errorf("error creating RPC request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("error posting RPC request: %w", err)
	}
	defer resp.Body.Close()

	// Read one byte past the cap so truncation is distinguishable from a
	// response that is exactly the cap.
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, ResponseSizeLimit+1))
	if err != nil {
		return nil, true, fmt.Errorf("error reading response: %w", err)
	}
	if len(respBody) > ResponseSizeLimit {
		return nil, true, fmt.Errorf("response exceeds the %d-byte limit", ResponseSizeLimit)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, true, fmt.Errorf("HTTP status %d: %s", resp.StatusCode, string(respBody))
	}

	var rpcResp jsonRPCResponse
	if err := json.Unmarshal(respBody, &rpcResp); err != nil {
		return nil, true, fmt.Errorf("error decoding response: %w", err)
	}

	if rpcResp.Error != nil {
		// A JSON-RPC error is an authoritative answer (e.g. UNKNOWN_ACCOUNT),
		// except when the provider simply doesn't serve the method.
		return nil, rpcResp.Error.Code == MethodNotFound, rpcResp.Error
	}

	return rpcResp.Result, false, nil
}

func (c *Client) Call(ctx context.Context, method string, params interface{}) (json.RawMessage, error) {
	reqBody := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      rpcRequestID,
		Method:  method,
		Params:  params,
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("error marshaling request: %w", err)
	}

	// Build the try order: endpoints not in cooldown first (starting from the
	// active one), then cooling endpoints as a fallback. Each endpoint is
	// tried at most once, so a mix of one cooling and one transiently-failing
	// endpoint still reaches the cooling one — which may have recovered, since
	// the cooldown is not a proof of unavailability.
	c.mtx.Lock()
	start := c.active
	n := len(c.endpoints)
	now := time.Now()
	order := make([]int, 0, n)
	var cooling []int
	for i := 0; i < n; i++ {
		idx := (start + i) % n
		if c.endpoints[idx].downTil.After(now) {
			cooling = append(cooling, idx)
		} else {
			order = append(order, idx)
		}
	}
	order = append(order, cooling...)
	c.mtx.Unlock()

	var lastErr error
	for _, idx := range order {
		c.mtx.Lock()
		ep := c.endpoints[idx]
		c.mtx.Unlock()

		result, endpointBad, err := c.doRequest(ctx, ep.url, body)
		if err == nil {
			c.mtx.Lock()
			ep.downTil = time.Time{}
			c.active = idx
			c.mtx.Unlock()
			return result, nil
		}
		// A cancelled or expired context is the caller's verdict, not the
		// endpoint's: bail without failing over or poisoning cooldowns.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !endpointBad {
			return nil, err
		}
		lastErr = err
		c.mtx.Lock()
		ep.downTil = time.Now().Add(endpointCooldown)
		c.mtx.Unlock()
		c.log.Warnf("NEAR RPC endpoint %s failed (%s): %v", ep.url, method, err)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no NEAR RPC endpoints available")
	}
	return nil, fmt.Errorf("all NEAR RPC endpoints failed: %w", lastErr)
}

// CallActive sends the request to the active endpoint only: the last one to
// answer a call. It never fails over, for requests such as a transaction
// broadcast where a transport failure after the request left the client
// cannot be told apart from acceptance, and a second endpoint could
// double-broadcast. endpointBad reports whether a failure is attributable to
// the endpoint rather than an authoritative server response.
func (c *Client) CallActive(ctx context.Context, method string, params any) (_ json.RawMessage, endpointBad bool, _ error) {
	body, err := json.Marshal(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      rpcRequestID,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, false, fmt.Errorf("error marshaling %s request: %w", method, err)
	}
	c.mtx.Lock()
	ep := c.endpoints[c.active]
	c.mtx.Unlock()
	return c.doRequest(ctx, ep.url, body)
}

// NoEndpointServes reports whether every configured endpoint was actually
// reached and every one of them agrees the request produces no result. It
// is used to corroborate a negative (UNKNOWN_BLOCK, UNKNOWN_TRANSACTION)
// that is about to be acted on irreversibly: a height treated as skipped is
// never scanned again, and a transaction treated as unknown is eventually
// written off as dead. Any endpoint that returns a result contradicts the
// negative, so the sweep stops there. An endpoint that fails transport-wise
// (timeout, connection refused, rate-limited), or that the sweep doesn't
// reach before corroborationSweepTimeout elapses, is evidence for nothing
// -- it might just as easily have contradicted the negative had it answered
// in time -- so it makes the whole sweep inconclusive rather than silently
// counting as agreement; a single-endpoint configuration where that one
// endpoint answers promptly behaves exactly as before. Cooldowns are
// ignored and every endpoint is asked, including the one that already
// answered: re-asking it costs one request and cannot manufacture a
// contradiction.
func (c *Client) NoEndpointServes(ctx context.Context, method string, params interface{}) bool {
	reqBody := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      rpcRequestID,
		Method:  method,
		Params:  params,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return true
	}

	c.mtx.Lock()
	eps := make([]*rpcEndpoint, len(c.endpoints))
	copy(eps, c.endpoints)
	c.mtx.Unlock()

	sweepCtx, cancel := context.WithTimeout(ctx, corroborationSweepTimeout)
	defer cancel()

	for _, ep := range eps {
		_, endpointBad, err := c.doRequest(sweepCtx, ep.url, body)
		if err == nil {
			return false
		}
		if endpointBad || sweepCtx.Err() != nil {
			// This endpoint's opinion is unknown, not negative -- either it
			// could have contradicted the original negative had it been
			// reachable, or the sweep ran out of time before reaching it --
			// so the sweep cannot conclude anything.
			return false
		}
	}
	return true
}

// allAnswerUnknownTx reports whether every endpoint of c, each asked once,
// answers the transaction status request body with UNKNOWN_TRANSACTION. Any
// other answer, an error included, or an empty endpoint list reports false.
func (c *Client) allAnswerUnknownTx(ctx context.Context, body []byte) bool {
	c.mtx.Lock()
	eps := make([]*rpcEndpoint, len(c.endpoints))
	copy(eps, c.endpoints)
	c.mtx.Unlock()
	if len(eps) == 0 {
		return false
	}
	for _, ep := range eps {
		if _, _, err := c.doRequest(ctx, ep.url, body); !IsUnknownTransaction(err) {
			return false
		}
	}
	return true
}

// endpointKey normalizes an endpoint URL for duplicate detection: the
// scheme and host compared without regard to case, a default port
// dropped, and trailing slashes removed from the path. An unparsable URL
// is its own key.
func endpointKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return raw
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if (scheme == "https" && strings.HasSuffix(host, ":443")) || (scheme == "http" && strings.HasSuffix(host, ":80")) {
		host = host[:strings.LastIndexByte(host, ':')]
	}
	return scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/") + "?" + u.RawQuery
}

// QuorumAnswer is one endpoint's answer to a quorum call.
type QuorumAnswer struct {
	Endpoint string
	Result   json.RawMessage
}

// quorumTimeout bounds a whole quorum call. The endpoints are asked
// concurrently, so it covers the slowest endpoint's single request with
// some margin; an endpoint still silent when it elapses abstains.
var quorumTimeout = 15 * time.Second

// minQuorum is the number of distinct endpoints that must answer a quorum
// call in production. Fewer answers mean the call is retried later; the
// quorum is never lowered to fit the endpoints that answered.
const minQuorum = 2

// CallQuorum sends the request to every distinct configured endpoint (one
// listed twice, after endpointKey normalization, is asked and counted
// once) concurrently, ignoring cooldowns, under one overall deadline, and
// returns the answers of the endpoints that answered, in configuration
// order. Every endpoint is asked and awaited; the call never returns early
// on the first answers.
//
// An endpoint abstains when it fails at the transport or HTTP layer, does
// not answer before the deadline, does not serve the method, or reports a
// node-side failure (nodeSideError): it has not seen the block, has
// collected it, does not track the shard, is not synced, timed out, or
// failed internally. Its silence is evidence for nothing either way. Any
// other JSON-RPC error, an unrecognized cause included, is a chain answer
// (UNKNOWN_ACCOUNT, a contract error) that cannot agree, so it fails the
// call. The call also fails when fewer than the
// quorum (two endpoints; one only on a client built for simnet) answer.
// Callers corroborating a chain fact require every returned answer to
// agree, so one dissenting endpoint defeats the conclusion while one
// silent endpoint does not.
func (c *Client) CallQuorum(ctx context.Context, method string, params any) ([]*QuorumAnswer, error) {
	body, err := json.Marshal(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      rpcRequestID,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, fmt.Errorf("error marshaling request: %w", err)
	}
	// One endpoint listed twice is one voter.
	c.mtx.Lock()
	urls := make([]string, 0, len(c.endpoints))
	seen := make(map[string]bool, len(c.endpoints))
	for _, ep := range c.endpoints {
		if k := endpointKey(ep.url); !seen[k] {
			seen[k] = true
			urls = append(urls, ep.url)
		}
	}
	c.mtx.Unlock()

	qctx, cancel := context.WithTimeout(ctx, quorumTimeout)
	defer cancel()
	type reply struct {
		result      json.RawMessage
		endpointBad bool
		err         error
	}
	replies := make([]reply, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := &replies[i]
			r.result, r.endpointBad, r.err = c.doRequest(qctx, u, body)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	answers := make([]*QuorumAnswer, 0, len(urls))
	var abstained []string
	for i, u := range urls {
		r := replies[i]
		switch {
		case r.err == nil:
			answers = append(answers, &QuorumAnswer{Endpoint: u, Result: r.result})
		// Each reply is judged by its own error. A request cut off by the
		// deadline fails at the transport layer (endpointBad), so the
		// deadline passing never turns another endpoint's error answer
		// into an abstention.
		case r.endpointBad || nodeSideError(r.err):
			abstained = append(abstained, fmt.Sprintf("%s: %v", u, r.err))
		default:
			return nil, fmt.Errorf("%s answered %s with an error: %w", u, method, r.err)
		}
	}
	need := minQuorum
	if c.singleQuorum {
		need = 1
	}
	if len(answers) < need {
		first := "none"
		if len(abstained) > 0 {
			first = abstained[0]
		}
		return nil, fmt.Errorf("%d of %d endpoints answered %s, %d needed (first abstention: %s)",
			len(answers), len(urls), method, need, first)
	}
	if len(abstained) > 0 {
		c.log.Debugf("NEAR RPC quorum %s: %d endpoints abstained (first: %s)", method, len(abstained), abstained[0])
	}
	return answers, nil
}

// nodeSideCauses are the JSON-RPC error causes that report the answering
// node's own condition rather than the chain's state.
var nodeSideCauses = map[string]bool{
	"UNKNOWN_BLOCK":           true,
	"GARBAGE_COLLECTED_BLOCK": true,
	"UNAVAILABLE_SHARD":       true,
	"NOT_SYNCED_YET":          true,
	"NO_SYNCED_BLOCKS":        true,
	"TIMEOUT_ERROR":           true,
}

// nodeSideError reports whether err is a JSON-RPC error about the answering
// node rather than the chain: a top-level INTERNAL_ERROR, or a cause in
// nodeSideCauses. A HANDLER_ERROR or REQUEST_VALIDATION_ERROR with any other
// cause is a chain answer.
func nodeSideError(err error) bool {
	var rpcErr *Error
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Name == "INTERNAL_ERROR" {
		return true
	}
	return rpcErr.Cause != nil && nodeSideCauses[rpcErr.Cause.Name]
}

// BlockUnservedEverywhere reports whether every configured endpoint fails to
// serve a block query at height, corroborating a single endpoint's
// UNKNOWN_BLOCK on that same query before it is trusted as proof the height
// was skipped.
func (c *Client) BlockUnservedEverywhere(ctx context.Context, height uint64) bool {
	return c.NoEndpointServes(ctx, "block", map[string]interface{}{
		"block_id": height,
	})
}

// TxUnknownEverywhere reports whether every configured endpoint fails to
// find txHash, corroborating a single endpoint's UNKNOWN_TRANSACTION before
// it is trusted as proof the transaction never executed.
func (c *Client) TxUnknownEverywhere(ctx context.Context, txHash, senderID string) bool {
	return c.NoEndpointServes(ctx, "tx", map[string]interface{}{
		"tx_hash":           txHash,
		"sender_account_id": senderID,
		"wait_until":        "NONE",
	})
}

// IsCause reports whether err is an Error whose cause name matches
// name -- NEAR's way of distinguishing a specific, well-known failure from
// an opaque server error. errors.As is used so the classification survives
// error wrapping.
func IsCause(err error, name string) bool {
	var rpcErr *Error
	if !errors.As(err, &rpcErr) {
		return false
	}
	return rpcErr.Cause != nil && rpcErr.Cause.Name == name
}

// IsGarbageCollectedBlock checks if an RPC error indicates the requested
// block height once existed but is older than a non-archival RPC node's
// garbage-collection horizon (~5 epochs), distinct from isUnknownBlock's
// "no block was ever produced here".
func IsGarbageCollectedBlock(err error) bool {
	return IsCause(err, "GARBAGE_COLLECTED_BLOCK")
}

// IsTimeout reports whether an error is the RPC server's indication
// that a transaction did not reach the requested execution level within the
// wait window. The transaction remains in flight and may still complete.
// errors.As is used so the classification survives error wrapping.
func IsTimeout(err error) bool {
	var rpcErr *Error
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Name == "TIMEOUT_ERROR" || strings.Contains(rpcErr.Message, "Timeout") {
		return true
	}
	return rpcErr.Cause != nil && rpcErr.Cause.Name == "TIMEOUT_ERROR"
}
