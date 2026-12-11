// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package near

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
)

// rpcClient is the wallet's NEAR RPC client: the nearrpc failover client
// plus the wallet's own request helpers.
type rpcClient struct {
	*nearrpc.Client
}

func newRPCClient(endpoints []string, torProxy string, log util.Logger) (*rpcClient, error) {
	c, err := nearrpc.NewClient(endpoints, torProxy, log)
	if err != nil {
		return nil, err
	}
	return &rpcClient{c}, nil
}

func (c *rpcClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.Call(ctx, method, params)
}

func (c *rpcClient) blockUnservedEverywhere(ctx context.Context, height uint64) bool {
	return c.BlockUnservedEverywhere(ctx, height)
}

func (c *rpcClient) txUnknownEverywhere(ctx context.Context, txHash, senderID string) bool {
	return c.TxUnknownEverywhere(ctx, txHash, senderID)
}

type (
	rpcError      = nearrpc.Error
	rpcErrorCause = nearrpc.ErrorCause
)

const jsonRPCMethodNotFound = nearrpc.MethodNotFound

// accountInfo holds the response from a view_account query.
type accountInfo struct {
	Amount      string `json:"amount"` // yoctoNEAR as decimal string
	Locked      string `json:"locked"` // staked yoctoNEAR
	CodeHash    string `json:"code_hash"`
	StorageUsed uint64 `json:"storage_usage"`
	BlockHeight uint64 `json:"block_height"`
	BlockHash   string `json:"block_hash"`
}

func (c *rpcClient) viewAccount(ctx context.Context, accountID string) (*accountInfo, error) {
	result, err := c.call(ctx, "query", map[string]interface{}{
		"request_type": "view_account",
		"finality":     "final",
		"account_id":   accountID,
	})
	if err != nil {
		return nil, err
	}
	var info accountInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("error decoding account info: %w", err)
	}
	return &info, nil
}

// accessKeyInfo holds the response from a view_access_key query.
type accessKeyInfo struct {
	Nonce       uint64 `json:"nonce"`
	BlockHeight uint64 `json:"block_height"`
	BlockHash   string `json:"block_hash"`
}

// viewAccessKey queries the access key's current nonce. finality is "final"
// or "optimistic"; optimistic sees recently executed transactions sooner and
// is used when refreshing a stale nonce.
func (c *rpcClient) viewAccessKey(ctx context.Context, accountID, pubKeyBase58, finality string) (*accessKeyInfo, error) {
	result, err := c.call(ctx, "query", map[string]interface{}{
		"request_type": "view_access_key",
		"finality":     finality,
		"account_id":   accountID,
		"public_key":   pubKeyBase58,
	})
	if err != nil {
		return nil, err
	}
	var info accessKeyInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("error decoding access key info: %w", err)
	}
	return &info, nil
}

// callFunction invokes a read-only ("view") contract method and returns its
// raw JSON-encoded return value.
func (c *rpcClient) callFunction(ctx context.Context, contractID, methodName string, args interface{}) (json.RawMessage, error) {
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("error marshaling args: %w", err)
	}
	result, err := c.call(ctx, "query", map[string]interface{}{
		"request_type": "call_function",
		"finality":     "final",
		"account_id":   contractID,
		"method_name":  methodName,
		"args_base64":  base64.StdEncoding.EncodeToString(argsJSON),
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		// Result is the UTF-8-encoded return value, transmitted as a JSON
		// array of byte values rather than a base64 string.
		Result []byte `json:"result"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return nil, fmt.Errorf("error decoding call_function result: %w", err)
	}
	return json.RawMessage(resp.Result), nil
}

// blockInfo holds selected fields from a block response.
type blockInfo struct {
	Header blockHeader `json:"header"`
	Chunks []chunkRef  `json:"chunks"`
}

type blockHeader struct {
	Height    uint64 `json:"height"`
	Hash      string `json:"hash"`
	Timestamp uint64 `json:"timestamp"` // nanoseconds
}

type chunkRef struct {
	ChunkHash string `json:"chunk_hash"`
	ShardID   int    `json:"shard_id"`
}

// chunkInfo holds selected fields from a chunk response.
type chunkInfo struct {
	Transactions []chunkTransaction `json:"transactions"`
	Receipts     []chunkReceipt     `json:"receipts"`
}

type chunkTransaction struct {
	Hash       string     `json:"hash"`
	SignerID   string     `json:"signer_id"`
	ReceiverID string     `json:"receiver_id"`
	Actions    []txAction `json:"actions"`
}

// chunkReceipt is one receipt listed in a chunk. Receipts, not top-level
// transactions, are what actually credit an account whenever the transfer is
// contract-mediated or crosses a shard: an unwrap from wrap.near, a solver
// payout, an intents withdrawal. The originating transaction in those cases
// names the contract as its receiver, never this account, so a
// transactions-only scan never sees the credit at all.
type chunkReceipt struct {
	ReceiptID     string `json:"receipt_id"`
	PredecessorID string `json:"predecessor_id"`
	ReceiverID    string `json:"receiver_id"`
	Receipt       struct {
		// Action is nil for a data receipt, which carries no transfer.
		Action *struct {
			Actions []txAction `json:"actions"`
			// SignerID is carried through unchanged from the transaction
			// that originated this receipt's call chain (nearcore uses it
			// to refund unused gas to the right account). It equals
			// PredecessorID exactly when this receipt is the direct,
			// first-hop receipt produced by that transaction -- see
			// scanChunk's use of it to avoid double-recording a plain
			// transfer that chunk.Transactions already caught.
			SignerID string `json:"signer_id"`
		} `json:"Action"`
	} `json:"receipt"`
}

func (c *rpcClient) getBlock(ctx context.Context, finality string) (*blockInfo, error) {
	result, err := c.call(ctx, "block", map[string]interface{}{
		"finality": finality,
	})
	if err != nil {
		return nil, err
	}
	var info blockInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("error decoding block info: %w", err)
	}
	return &info, nil
}

func (c *rpcClient) getBlockByHash(ctx context.Context, blockHash string) (*blockInfo, error) {
	result, err := c.call(ctx, "block", map[string]interface{}{
		"block_id": blockHash,
	})
	if err != nil {
		return nil, err
	}
	var info blockInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("error decoding block info: %w", err)
	}
	return &info, nil
}

func (c *rpcClient) getBlockByHeight(ctx context.Context, height uint64) (*blockInfo, error) {
	result, err := c.call(ctx, "block", map[string]interface{}{
		"block_id": height,
	})
	if err != nil {
		return nil, err
	}
	var info blockInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("error decoding block info: %w", err)
	}
	return &info, nil
}

func (c *rpcClient) getChunk(ctx context.Context, chunkHash string) (*chunkInfo, error) {
	result, err := c.call(ctx, "chunk", map[string]interface{}{
		"chunk_id": chunkHash,
	})
	if err != nil {
		return nil, err
	}
	var info chunkInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("error decoding chunk info: %w", err)
	}
	return &info, nil
}

// txResult holds the response from a transaction query or broadcast.
type txResult struct {
	Status             txStatus         `json:"status"`
	Transaction        txTransaction    `json:"transaction"`
	TransactionOutcome txOutcomeBlock   `json:"transaction_outcome"`
	ReceiptsOutcome    []txOutcomeBlock `json:"receipts_outcome"`
}

type txTransaction struct {
	Hash       string     `json:"hash"`
	SignerID   string     `json:"signer_id"`
	ReceiverID string     `json:"receiver_id"`
	Actions    []txAction `json:"actions"`
}

// txAction represents a NEAR transaction action. Transfer and FunctionCall
// actions are deserialized; other action types are ignored.
type txAction struct {
	Transfer     *txTransfer     `json:"Transfer,omitempty"`
	FunctionCall *txFunctionCall `json:"FunctionCall,omitempty"`
}

type txTransfer struct {
	Deposit string `json:"deposit"` // yoctoNEAR as decimal string
}

// txFunctionCall is a contract call action, used here to recognize
// NEP-141 ft_transfer/ft_transfer_call receipts.
type txFunctionCall struct {
	MethodName string `json:"method_name"`
	Args       string `json:"args"` // base64-encoded JSON args
}

type txOutcomeBlock struct {
	BlockHash string    `json:"block_hash"`
	Outcome   txOutcome `json:"outcome"`
}

type txOutcome struct {
	TokensBurnt string `json:"tokens_burnt"` // yoctoNEAR as decimal string
}

type txStatus struct {
	SuccessValue *string         `json:"SuccessValue,omitempty"`
	Failure      json.RawMessage `json:"Failure,omitempty"`
}

// UnmarshalJSON handles the bare-string execution status (e.g. "Started",
// "NotStarted") nearcore serializes while a transaction's outcome is
// mid-execution, in addition to the usual {"SuccessValue": ...} /
// {"Failure": ...} object shape. Neither field is set for a bare string, so
// it is treated the same as the absent-outcome case: pending.
func (s *txStatus) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		return nil
	}
	type alias txStatus
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*s = txStatus(a)
	return nil
}

func (s *txStatus) isSuccess() bool {
	return s.SuccessValue != nil && s.Failure == nil
}

// isPending reports whether the transaction is known to the node but has
// not yet reached a final outcome — neither a success value nor a failure
// is present. This is distinct from failure: the receipt(s) may still
// execute in a later block, so the caller should retry rather than treat
// it as terminal.
func (s *txStatus) isPending() bool {
	return s.SuccessValue == nil && s.Failure == nil
}

// transferAmount returns the total transfer amount in the transaction
// actions, in drops.
func (r *txResult) transferAmount() uint64 {
	var total uint64
	for _, a := range r.Transaction.Actions {
		if a.Transfer != nil {
			yocto, ok := parseYoctoNEAR(a.Transfer.Deposit)
			if ok {
				total += YoctoToDrops(yocto)
			}
		}
	}
	return total
}

// feeDrops returns the total tokens burnt across the transaction and receipt
// outcomes, in drops, or 0 if no outcome data is present.
func (r *txResult) feeDrops() uint64 {
	total := new(big.Int)
	add := func(s string) {
		if s == "" {
			return
		}
		if yocto, ok := parseYoctoNEAR(s); ok {
			total.Add(total, yocto)
		}
	}
	add(r.TransactionOutcome.Outcome.TokensBurnt)
	for _, ro := range r.ReceiptsOutcome {
		add(ro.Outcome.TokensBurnt)
	}
	return YoctoToDrops(total)
}

// sendTx broadcasts a signed transaction and waits for optimistic execution,
// returning the full execution outcome so that on-chain failures surface at
// send time. If the wait window elapses first, the error satisfies
// isTimeoutError and the transaction may still complete.
func (c *rpcClient) sendTx(ctx context.Context, signedTxBase64 string) (*txResult, error) {
	// A broadcast is sent to a single endpoint and never failed over. Once
	// the request has left the client, a transport failure (timeout, reset)
	// cannot be distinguished from an accepted-but-slow transaction, so
	// re-sending to another endpoint could double-broadcast.
	raw, endpointBad, err := c.CallActive(ctx, "send_tx", map[string]any{
		"signed_tx_base64": signedTxBase64,
		"wait_until":       "EXECUTED_OPTIMISTIC",
	})
	if err != nil {
		// Transport-level failure, or the server's own TIMEOUT_ERROR: the node
		// may or may not have accepted the transaction. Report as ambiguous so
		// the caller records it pending rather than retrying.
		if endpointBad || isTimeoutError(err) {
			return nil, fmt.Errorf("%w: %v", errBroadcastAmbiguous, err)
		}
		// Any other authoritative JSON-RPC error (e.g. InvalidNonce,
		// NotEnoughBalance) is a definitive rejection.
		return nil, err
	}
	var res txResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("error decoding send_tx result: %w", err)
	}
	return &res, nil
}

// txStatus fetches whatever the node currently knows about a transaction.
// wait_until NONE answers immediately: an unknown hash is a definitive
// UNKNOWN_TRANSACTION error (see isUnknownTransaction) rather than a
// request held open for the node's wait window, and a transaction that is
// known but not yet executed returns with no final status, which callers
// treat as still pending.
func (c *rpcClient) txStatus(ctx context.Context, txHash, senderID string) (*txResult, error) {
	result, err := c.call(ctx, "tx", map[string]interface{}{
		"tx_hash":           txHash,
		"sender_account_id": senderID,
		"wait_until":        "NONE",
	})
	if err != nil {
		return nil, err
	}
	var res txResult
	if err := json.Unmarshal(result, &res); err != nil {
		return nil, fmt.Errorf("error decoding tx status: %w", err)
	}
	return &res, nil
}

// gasPrice returns the current network gas price in yoctoNEAR per unit of
// gas, from the latest block.
func (c *rpcClient) gasPrice(ctx context.Context) (*big.Int, error) {
	result, err := c.call(ctx, "gas_price", []interface{}{nil})
	if err != nil {
		return nil, err
	}
	var res struct {
		GasPrice string `json:"gas_price"`
	}
	if err := json.Unmarshal(result, &res); err != nil {
		return nil, fmt.Errorf("error decoding gas price: %w", err)
	}
	price, ok := parseYoctoNEAR(res.GasPrice)
	if !ok {
		return nil, fmt.Errorf("error parsing gas price %q", res.GasPrice)
	}
	return price, nil
}

// errBroadcastAmbiguous indicates a broadcast whose outcome is unknown: the
// signed transaction may or may not have reached the network. The caller
// must treat the transaction as possibly live — record it as pending and
// never construct a replacement transaction — because it may still execute.
var errBroadcastAmbiguous = errors.New("broadcast outcome unknown")

// isRPCCause reports whether err is an rpcError whose cause name matches
// name.
func isRPCCause(err error, name string) bool {
	return nearrpc.IsCause(err, name)
}

// isGarbageCollectedBlock checks if an RPC error indicates the requested
// block height once existed but is older than a non-archival RPC node's
// garbage-collection horizon (~5 epochs), distinct from isUnknownBlock's
// "no block was ever produced here".
func isGarbageCollectedBlock(err error) bool {
	return nearrpc.IsGarbageCollectedBlock(err)
}

// isTimeoutError reports whether an error is the RPC server's indication
// that a transaction did not reach the requested execution level within the
// wait window.
func isTimeoutError(err error) bool {
	return nearrpc.IsTimeout(err)
}

// isInvalidNonce reports whether an error is a transaction rejection for a
// stale or reused access-key nonce. errors.As is used so the classification
// survives error wrapping.
func isInvalidNonce(err error) bool {
	var rpcErr *rpcError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return bytes.Contains(rpcErr.Data, []byte("InvalidNonce"))
}

// parseYoctoNEAR parses a decimal string of yoctoNEAR into a *big.Int.
func parseYoctoNEAR(s string) (*big.Int, bool) {
	v := new(big.Int)
	_, ok := v.SetString(s, 10)
	return v, ok
}

// encodeSignedTx base64-encodes a signed transaction for RPC submission.
func encodeSignedTx(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}
