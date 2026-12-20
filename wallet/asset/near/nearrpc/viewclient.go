// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package nearrpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bisoncraft/caribou/util"
)

// ViewClientConfig configures a ViewClient.
type ViewClientConfig struct {
	// Net selects the default endpoints.
	Net util.Network
	// Endpoints overrides DefaultRPCEndpoints[Net].
	Endpoints []string
	// QuorumEndpoints overrides DefaultQuorumEndpoints[Net]. With none
	// configured, quorum reads ask Endpoints when they are set, and
	// otherwise DefaultQuorumEndpoints[Net], falling back to the regular
	// endpoints.
	QuorumEndpoints []string
	// ArchivalEndpoints overrides DefaultArchivalRPCEndpoints[Net]. With
	// none configured, TxStatus reports old transactions as unknown.
	ArchivalEndpoints []string
	// TorProxy is the address (host:port) of a SOCKS5 proxy to route all
	// requests through. Empty means direct connections.
	TorProxy string
}

// ViewClient is a read-only NEAR RPC client for consumers that need chain
// state without an activated NEAR wallet: contract views and account state
// at a named block, block headers, and transaction receipt trees. It shares
// the wallet's endpoint failover. Responses are unauthenticated; finality
// and block references describe what the answering endpoint reported.
type ViewClient struct {
	rpc      *Client
	quorum   *Client // the voters of quorum reads
	archival *Client // nil when no archival endpoint is configured
}

// NewViewClient creates a ViewClient.
func NewViewClient(cfg *ViewClientConfig, log util.Logger) (*ViewClient, error) {
	eps := cfg.Endpoints
	if len(eps) == 0 {
		eps = DefaultRPCEndpoints[cfg.Net]
	}
	if len(eps) == 0 {
		return nil, fmt.Errorf("no NEAR RPC endpoints for network %s", cfg.Net)
	}
	rpc, err := NewClient(eps, cfg.TorProxy, log)
	if err != nil {
		return nil, err
	}
	qeps := cfg.QuorumEndpoints
	if len(qeps) == 0 && len(cfg.Endpoints) == 0 {
		qeps = DefaultQuorumEndpoints[cfg.Net]
	}
	if len(qeps) == 0 {
		qeps = eps
	}
	quorum, err := NewClient(qeps, cfg.TorProxy, log.SubLogger("QUORUM"))
	if err != nil {
		return nil, err
	}
	// The simnet harness runs one node, which is its own quorum. Every
	// other network needs two answering endpoints for a corroboration.
	quorum.singleQuorum = cfg.Net == util.Simnet
	c := &ViewClient{rpc: rpc, quorum: quorum}
	archEps := cfg.ArchivalEndpoints
	if len(archEps) == 0 {
		archEps = DefaultArchivalRPCEndpoints[cfg.Net]
	}
	if len(archEps) > 0 {
		if c.archival, err = NewClient(archEps, cfg.TorProxy, log.SubLogger("ARCHIVAL")); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// blockParams adds the block selector to query params: the named block when
// blockHash is set, otherwise finality final.
func blockParams(params map[string]any, blockHash string) map[string]any {
	if blockHash != "" {
		params["block_id"] = blockHash
	} else {
		params["finality"] = "final"
	}
	return params
}

// CallResult is the result of a view call and the block it was evaluated
// at.
type CallResult struct {
	// Result is the method's raw return value (UTF-8 JSON for contracts
	// that return JSON). A method that returns nothing yields an empty
	// slice, distinct from the JSON value null.
	Result      []byte
	Logs        []string
	BlockHeight uint64
	BlockHash   string
	// Endpoint is the answering endpoint, set on quorum reads only.
	Endpoint string
}

// CallFunction runs a view method with JSON-encoded args at the block
// named by blockHash, or at the latest final block when blockHash is empty.
// A contract panic or a missing account is returned as an error, never as
// an empty result, and so is a result for a block other than the one named.
func (c *ViewClient) CallFunction(ctx context.Context, contractID, method string, args []byte, blockHash string) (*CallResult, error) {
	return callFunction(ctx, c.rpc, contractID, method, args, blockHash)
}

// ArchivalCallFunction runs a view method at the named block on the
// archival endpoints only, for state older than the regular endpoints
// keep. Regular endpoints answer such a block with HTTP 422, which does not
// read as UNKNOWN_BLOCK, so there is no fallback from them.
func (c *ViewClient) ArchivalCallFunction(ctx context.Context, contractID, method string, args []byte, blockHash string) (*CallResult, error) {
	if c.archival == nil {
		return nil, errors.New("no archival endpoint is configured")
	}
	if blockHash == "" {
		return nil, errors.New("an archival read needs a named block")
	}
	return callFunction(ctx, c.archival, contractID, method, args, blockHash)
}

func callFunction(ctx context.Context, rpc *Client, contractID, method string, args []byte, blockHash string) (*CallResult, error) {
	if len(args) == 0 {
		args = []byte("{}")
	}
	raw, err := rpc.Call(ctx, "query", blockParams(map[string]any{
		"request_type": "call_function",
		"account_id":   contractID,
		"method_name":  method,
		"args_base64":  base64.StdEncoding.EncodeToString(args),
	}, blockHash))
	if err != nil {
		return nil, err
	}
	var resp struct {
		// Result is transmitted as a JSON array of byte values.
		Result      []byte   `json:"result"`
		Logs        []string `json:"logs"`
		BlockHeight uint64   `json:"block_height"`
		BlockHash   string   `json:"block_hash"`
		// Error is set by some nodes, instead of a JSON-RPC error, when
		// the contract call fails.
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("error decoding call_function result: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%s.%s failed: %s", contractID, method, resp.Error)
	}
	if resp.BlockHash == "" {
		return nil, fmt.Errorf("%s.%s result carries no block reference", contractID, method)
	}
	if blockHash != "" && resp.BlockHash != blockHash {
		return nil, fmt.Errorf("%s.%s read at block %s, requested %s", contractID, method, resp.BlockHash, blockHash)
	}
	if resp.Result == nil {
		resp.Result = []byte{}
	}
	return &CallResult{
		Result:      resp.Result,
		Logs:        resp.Logs,
		BlockHeight: resp.BlockHeight,
		BlockHash:   resp.BlockHash,
	}, nil
}

// CallFunctionQuorum runs a view call at the block named by blockHash on
// every quorum voter (ViewClientConfig.QuorumEndpoints; see
// Client.CallQuorum) and returns the answering endpoints' results. It is for corroborating a chain fact
// before acting on it irreversibly; the caller requires every result to
// agree. An endpoint that does not know the block abstains. An answer that
// cannot be decoded, reports a contract error, or is for another block
// fails the call.
func (c *ViewClient) CallFunctionQuorum(ctx context.Context, contractID, method string, args []byte, blockHash string) ([]*CallResult, error) {
	if blockHash == "" {
		return nil, fmt.Errorf("CallFunctionQuorum needs a named block")
	}
	if len(args) == 0 {
		args = []byte("{}")
	}
	answers, err := c.quorum.CallQuorum(ctx, "query", map[string]any{
		"request_type": "call_function",
		"account_id":   contractID,
		"method_name":  method,
		"args_base64":  base64.StdEncoding.EncodeToString(args),
		"block_id":     blockHash,
	})
	if err != nil {
		return nil, err
	}
	results := make([]*CallResult, 0, len(answers))
	for _, a := range answers {
		var resp struct {
			Result      []byte   `json:"result"`
			Logs        []string `json:"logs"`
			BlockHeight uint64   `json:"block_height"`
			BlockHash   string   `json:"block_hash"`
			Error       string   `json:"error"`
		}
		if err := json.Unmarshal(a.Result, &resp); err != nil {
			return nil, fmt.Errorf("%s: error decoding call_function result: %w", a.Endpoint, err)
		}
		if resp.Error != "" {
			return nil, fmt.Errorf("%s: %s.%s failed: %s", a.Endpoint, contractID, method, resp.Error)
		}
		if resp.BlockHash != blockHash {
			return nil, fmt.Errorf("%s: %s.%s read at block %q, requested %s", a.Endpoint, contractID, method, resp.BlockHash, blockHash)
		}
		if len(results) > 0 && resp.BlockHeight != results[0].BlockHeight {
			return nil, fmt.Errorf("%s: %s.%s read block %s at height %d, %s at height %d", a.Endpoint, contractID, method,
				blockHash, resp.BlockHeight, results[0].Endpoint, results[0].BlockHeight)
		}
		if resp.Result == nil {
			resp.Result = []byte{}
		}
		results = append(results, &CallResult{Result: resp.Result, Logs: resp.Logs, BlockHeight: resp.BlockHeight,
			BlockHash: resp.BlockHash, Endpoint: a.Endpoint})
	}
	return results, nil
}

// AccountView is an account's state at a block. GlobalContractHash is set
// for an account running NEP-591 global contract code by hash, in which
// case CodeHash is the all-zero hash "11111111111111111111111111111111".
type AccountView struct {
	Amount                  string `json:"amount"`
	Locked                  string `json:"locked"`
	CodeHash                string `json:"code_hash"`
	GlobalContractHash      string `json:"global_contract_hash"`
	GlobalContractAccountID string `json:"global_contract_account_id"`
	StorageUsage            uint64 `json:"storage_usage"`
	BlockHeight             uint64 `json:"block_height"`
	BlockHash               string `json:"block_hash"`
}

// ViewAccount reads an account at the block named by blockHash, or at the
// latest final block when blockHash is empty. A result for a block other
// than the one named is an error.
func (c *ViewClient) ViewAccount(ctx context.Context, accountID, blockHash string) (*AccountView, error) {
	raw, err := c.rpc.Call(ctx, "query", blockParams(map[string]any{
		"request_type": "view_account",
		"account_id":   accountID,
	}, blockHash))
	if err != nil {
		return nil, err
	}
	var v AccountView
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("error decoding account view: %w", err)
	}
	if v.BlockHash == "" {
		return nil, fmt.Errorf("account view carries no block reference")
	}
	if blockHash != "" && v.BlockHash != blockHash {
		return nil, fmt.Errorf("account %s read at block %s, requested %s", accountID, v.BlockHash, blockHash)
	}
	return &v, nil
}

// BlockHeader is the subset of a block header consumers need to name a
// block and its time.
type BlockHeader struct {
	Height   uint64
	Hash     string
	PrevHash string
	// Timestamp is the header's timestamp. Block timestamps are produced by
	// validators and increase monotonically along the chain.
	Timestamp time.Time
	// Endpoint is the answering endpoint, set on quorum reads only.
	Endpoint string
}

type rpcBlockHeader struct {
	Height    uint64 `json:"height"`
	Hash      string `json:"hash"`
	PrevHash  string `json:"prev_hash"`
	Timestamp uint64 `json:"timestamp"` // nanoseconds
}

func (c *ViewClient) block(ctx context.Context, params map[string]any) (*BlockHeader, error) {
	raw, err := c.rpc.Call(ctx, "block", params)
	if err != nil {
		return nil, err
	}
	return decodeBlock(raw)
}

func decodeBlock(raw json.RawMessage) (*BlockHeader, error) {
	var resp struct {
		Header rpcBlockHeader `json:"header"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("error decoding block: %w", err)
	}
	h := resp.Header
	if h.Hash == "" || h.Timestamp == 0 {
		return nil, fmt.Errorf("block response lacks a hash or timestamp")
	}
	return &BlockHeader{
		Height:    h.Height,
		Hash:      h.Hash,
		PrevHash:  h.PrevHash,
		Timestamp: time.Unix(0, int64(h.Timestamp)),
	}, nil
}

// FinalBlock returns the header of the latest final block as reported by
// the answering endpoint.
func (c *ViewClient) FinalBlock(ctx context.Context) (*BlockHeader, error) {
	return c.block(ctx, map[string]any{"finality": "final"})
}

// BlockByHash returns the header of the block with the given hash. The
// returned hash is checked against the requested one. A block the regular
// endpoints report as unknown or garbage-collected is looked up on the
// archival endpoints, as TxStatus looks up old transactions, so a block
// named by a tree read from the archival endpoints can be resolved too.
func (c *ViewClient) BlockByHash(ctx context.Context, blockHash string) (*BlockHeader, error) {
	params := map[string]any{"block_id": blockHash}
	raw, err := c.rpc.Call(ctx, "block", params)
	if err != nil && c.archival != nil && (IsCause(err, "UNKNOWN_BLOCK") || IsGarbageCollectedBlock(err)) {
		raw, err = c.archival.Call(ctx, "block", params)
	}
	if err != nil {
		return nil, err
	}
	h, err := decodeBlock(raw)
	if err != nil {
		return nil, err
	}
	if h.Hash != blockHash {
		return nil, fmt.Errorf("requested block %s, endpoint returned %s", blockHash, h.Hash)
	}
	return h, nil
}

// ArchivalBlockByHeight returns the header of the block at height from the
// archival endpoints only (see ArchivalCallFunction). A height with no
// block is an error.
func (c *ViewClient) ArchivalBlockByHeight(ctx context.Context, height uint64) (*BlockHeader, error) {
	if c.archival == nil {
		return nil, errors.New("no archival endpoint is configured")
	}
	raw, err := c.archival.Call(ctx, "block", map[string]any{"block_id": height})
	if err != nil {
		return nil, err
	}
	h, err := decodeBlock(raw)
	if err != nil {
		return nil, err
	}
	if h.Height != height {
		return nil, fmt.Errorf("requested block %d, endpoint returned %d", height, h.Height)
	}
	return h, nil
}

// BlockByHashQuorum returns the header of the block with the given hash as
// each answering endpoint reports it (see Client.CallQuorum), in
// configuration order. It is for corroborating a block's height and time
// before acting on them irreversibly; the caller requires every header to
// agree. An endpoint that does not know the block abstains. An answer that
// cannot be decoded or is for another block fails the call.
func (c *ViewClient) BlockByHashQuorum(ctx context.Context, blockHash string) ([]*BlockHeader, error) {
	if blockHash == "" {
		return nil, fmt.Errorf("BlockByHashQuorum needs a named block")
	}
	answers, err := c.quorum.CallQuorum(ctx, "block", map[string]any{"block_id": blockHash})
	if err != nil {
		return nil, err
	}
	out := make([]*BlockHeader, 0, len(answers))
	for _, a := range answers {
		h, err := decodeBlock(a.Result)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Endpoint, err)
		}
		if h.Hash != blockHash {
			return nil, fmt.Errorf("requested block %s, %s returned %s", blockHash, a.Endpoint, h.Hash)
		}
		h.Endpoint = a.Endpoint
		out = append(out, h)
	}
	return out, nil
}

// Transaction wait levels for TxStatus, in increasing order of finality.
// TxWaitNone answers with whatever the endpoint currently knows; TxWaitFinal
// holds the request until the transaction and all of its receipts are in
// final blocks, or the endpoint's wait window elapses (a TIMEOUT_ERROR).
const (
	TxWaitNone  = "NONE"
	TxWaitFinal = "FINAL"
)

// TxStatus returns the raw EXPERIMENTAL_tx_status result for a transaction:
// the transaction, every receipt with its actions, every receipt outcome,
// and final_execution_status. senderID is the transaction's signer. A
// transaction the regular endpoints report as unknown is looked up on the
// archival endpoints, since regular endpoints drop old transactions; an
// unknown transaction on both satisfies IsUnknownTransaction.
func (c *ViewClient) TxStatus(ctx context.Context, txHash, senderID, waitUntil string) (json.RawMessage, error) {
	params := map[string]any{
		"tx_hash":           txHash,
		"sender_account_id": senderID,
		"wait_until":        waitUntil,
	}
	raw, err := c.rpc.Call(ctx, "EXPERIMENTAL_tx_status", params)
	if err != nil && c.archival != nil && (IsUnknownTransaction(err) || IsGarbageCollectedBlock(err)) {
		raw, err = c.archival.Call(ctx, "EXPERIMENTAL_tx_status", params)
	}
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// unknownSweepTimeout bounds a whole TxUnknownEverywhere sweep. An endpoint
// the sweep does not reach in time makes it inconclusive.
var unknownSweepTimeout = 30 * time.Second

// TxUnknownEverywhere reports whether every configured regular and archival
// endpoint answers EXPERIMENTAL_tx_status for txHash with
// UNKNOWN_TRANSACTION. Only that answer agrees. A result, any other RPC
// error (invalid params and an unknown method included), a transport
// failure, an endpoint not reached before unknownSweepTimeout, an empty
// endpoint set, and the absence of archival endpoints each make the sweep
// inconclusive, and it reports false. Unlike nearrpc.Client's
// TxUnknownEverywhere, which counts any RPC error as agreement and sweeps
// one endpoint list, it covers the archival endpoints, which keep
// transactions the regular endpoints have garbage-collected.
//
// The answer is an observation at the time of the sweep, not proof that
// the transaction can never be included. Lookups are by hash: endpoints
// answer a transaction signed by another account than senderID (checked
// on mainnet on 2026-12-09 with sender intents.near, on both archival
// endpoints and on the FastNEAR, dRPC and near.org regular endpoints).
func (c *ViewClient) TxUnknownEverywhere(ctx context.Context, txHash, senderID string) bool {
	if c.archival == nil {
		return false
	}
	body, err := json.Marshal(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      rpcRequestID,
		Method:  "EXPERIMENTAL_tx_status",
		Params: map[string]any{
			"tx_hash":           txHash,
			"sender_account_id": senderID,
			"wait_until":        TxWaitNone,
		},
	})
	if err != nil {
		return false
	}
	sweepCtx, cancel := context.WithTimeout(ctx, unknownSweepTimeout)
	defer cancel()
	return c.rpc.allAnswerUnknownTx(sweepCtx, body) && c.archival.allAnswerUnknownTx(sweepCtx, body)
}

// IsUnknownTransaction reports whether err is an endpoint's statement that
// it does not know the transaction. A single endpoint's answer is not proof
// the transaction does not exist: it may not have seen it yet, or may have
// dropped it.
func IsUnknownTransaction(err error) bool {
	return IsCause(err, "UNKNOWN_TRANSACTION")
}
