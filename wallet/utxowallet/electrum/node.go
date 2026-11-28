// Copyright (c) 2024 The Caribou Developers
// Copyright (c) The go-electrum-client authors
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package electrum

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/bisoncraft/caribou/wallet/utxowallet/bisonwire"
)

// ErrNotConnected is returned when a Node API call is attempted on a Node
// whose underlying Server has not been started.
var ErrNotConnected = errors.New("electrum: node not connected")

const (
	// protoMin and protoMax bound the electrumx protocol versions we
	// negotiate. 1.4 is the standard for spesmilo/electrumx on regtest.
	protoMin = "1.4"
	protoMax = "1.4.2"

	// userAgent identifies the client to the server in server.version.
	userAgent = "Caribou"
)

// handshakeTimeout bounds the server.version and server.features round trips
// of a fresh connection. Elections run under the rotation mutex, so a server
// that accepts the socket but never answers must not hold rotations hostage
// on the network context. A variable so tests can tighten it.
var handshakeTimeout = 10 * time.Second

// rpcTimeout bounds a single control-path round trip after the handshake:
// the header subscription and winning-chain probe of an election candidate,
// an observer's divergence probe and audit fetch, and peer discovery. These
// run on the rotation and observer control loops, and a request only returns
// on context cancellation or socket death — a server that keeps answering
// pings but swallows one method would otherwise park the loop for the life
// of the network. Every reply is small (a tip, one header, a short batch, a
// peer list), so the bound is generous. A variable so tests can tighten it.
var rpcTimeout = 15 * time.Second

// Node is a single connected electrumx peer. It wraps a Server and exposes
// the JSON-RPC methods we use.
//
// A Node is one-shot: once its underlying Server's Done channel closes, the
// caller should discard the Node and dial a fresh one if needed.
type Node struct {
	addr   *ServerAddr
	server *Server
	// chain decides how raw transactions are decoded to check their txid.
	chain bisonwire.Chain

	// protxUnsupported is set once the server has answered a protx method
	// with "unknown method", so later calls fail without a round trip. The
	// Node is one-shot, so a server that is rotated in is probed afresh.
	protxUnsupported atomic.Bool

	softwareVersion string
	protocolVersion string
}

// NewNode dials addr and performs the electrumx handshake (server.version +
// server.features). On success the returned Node is ready for use; on failure
// any partially-opened connection is closed before returning.
//
// If torProxy is non-empty (e.g. "127.0.0.1:9050"), the connection is dialed
// through a local SOCKS5 proxy.
//
// chain is the chain the server follows, which raw transactions are decoded
// as when their txid is checked.
//
// A shipped pin (addr.Cert) is enforced by key, whatever its expiry; learned
// pins need the server pool and go through Network.dialServer.
func NewNode(ctx context.Context, addr *ServerAddr, torProxy string, expectedGenesis string,
	chain bisonwire.Chain) (*Node, error) {

	return newNodePinned(ctx, addr, torProxy, expectedGenesis, chain, shippedPolicy(addr))
}

// newNodePinned is NewNode with an explicit certificate check (see
// tlsPolicy).
func newNodePinned(ctx context.Context, addr *ServerAddr, torProxy string, expectedGenesis string,
	chain bisonwire.Chain, policy *tlsPolicy) (*Node, error) {

	if err := addr.Validate(); err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(addr.Addr)
	if err != nil {
		return nil, err
	}

	opts := &dialOptions{SOCKS5Proxy: torProxy}
	if addr.Proto == "ssl" {
		opts.TLSConfig = serverTLSConfig(addr, host, policy)
	}

	srv, err := dial(ctx, addr.Addr, opts)
	if err != nil {
		return nil, err
	}

	n := &Node{
		addr:   addr,
		server: srv,
		chain:  chain,
	}

	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	vers, err := n.serverVersion(hctx)
	if err != nil {
		srv.Close()
		return nil, fmt.Errorf("electrum: server.version: %w", err)
	}
	n.softwareVersion = vers[0]
	n.protocolVersion = vers[1]

	feats, err := n.serverFeatures(hctx)
	if err != nil {
		srv.Close()
		return nil, fmt.Errorf("electrum: server.features: %w", err)
	}
	if expectedGenesis != "" && feats.GenesisHash != expectedGenesis {
		srv.Close()
		return nil, fmt.Errorf("electrum: server genesis %s does not match expected %s",
			feats.GenesisHash, expectedGenesis)
	}

	log.Infof("electrum: connected to %s over %s (server %s, proto %s, genesis %s)",
		addr.Addr, addr.Proto, n.softwareVersion, n.protocolVersion, feats.GenesisHash)

	return n, nil
}

// serverTLSConfig builds the tls.Config for an "ssl" electrum server. A pin
// check (shipped or learned key, or a first-use enrollment) disables the
// default chain and hostname verification and runs in VerifyConnection
// instead; the pinned key is the server's identity, so the hostname is not
// separately checked. Where a learned pin applies, a certificate that
// verifies against the system roots for the hostname is accepted ahead of it
// (see certpin.go). A SkipVerify server with no pin check is not verified
// at all (testnets and loopback). Otherwise the certificate is verified
// against the system roots.
//
// ClientSessionCache stays nil: session resumption is off, so every
// connection runs a full handshake and the server proves possession of its
// key each time. VerifyConnection runs on resumed sessions as well, unlike
// VerifyPeerCertificate, so the check would hold even with a cache.
func serverTLSConfig(addr *ServerAddr, host string, policy *tlsPolicy) *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: host,
	}
	switch {
	case policy != nil && policy.mode != pinNone:
		cfg.InsecureSkipVerify = true //nolint:gosec // verified by the pin check in VerifyConnection
		cfg.VerifyConnection = policy.verify(addr.Addr)
	case addr.SkipVerify:
		cfg.InsecureSkipVerify = true //nolint:gosec // testnet/simnet self-signed certificates
	}
	return cfg
}

// peerLeaf returns the leaf certificate the server presented, or nil for a
// connection without TLS.
func (n *Node) peerLeaf() *x509.Certificate { return n.server.peerLeaf() }

// Addr returns the server address this node is connected to.
func (n *Node) Addr() *ServerAddr { return n.addr }

// Done returns a channel that closes after the node has fully shut down.
func (n *Node) Done() <-chan struct{} { return n.server.Done() }

// Close initiates shutdown.
func (n *Node) Close() { n.server.Close() }

// ----------------------------------------------------------------------------
// JSON-RPC API
// ----------------------------------------------------------------------------

// serverVersion issues `server.version`.
func (n *Node) serverVersion(ctx context.Context) ([2]string, error) {
	var out [2]string
	args := positional{userAgent, []string{protoMin, protoMax}}
	if err := n.server.request(ctx, "server.version", args, &out); err != nil {
		return out, err
	}
	return out, nil
}

// serverFeatures issues `server.features`.
func (n *Node) serverFeatures(ctx context.Context) (*ServerFeatures, error) {
	var out ServerFeatures
	if err := n.server.request(ctx, "server.features", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// BlockHeader returns the serialized block header (hex-encoded) at height.
func (n *Node) BlockHeader(ctx context.Context, height int32) (string, error) {
	var hex string
	if err := n.server.request(ctx, "blockchain.block.header", positional{height}, &hex); err != nil {
		return "", err
	}
	return hex, nil
}

// BlockHeadersResult is the result shape of `blockchain.block.headers`.
type BlockHeadersResult struct {
	// Count is the number of headers actually returned, which may be less
	// than the request count if we are near the chain tip or if the server
	// caps responses below the requested count (see Max).
	Count int `json:"count"`
	// HexConcat is the concatenated raw bytes of the returned headers,
	// hex-encoded. Length == Count * HeaderSize * 2.
	HexConcat string `json:"hex"`
	// Max is the server's maximum allowed batch size.
	Max int `json:"max"`
}

// BlockHeaders issues `blockchain.block.headers` for a batch of headers
// starting at startHeight.
func (n *Node) BlockHeaders(ctx context.Context, startHeight int32, count int) (*BlockHeadersResult, error) {
	var out BlockHeadersResult
	if err := n.server.request(ctx, "blockchain.block.headers",
		positional{startHeight, count}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SubscribeHeaders issues `blockchain.headers.subscribe` and returns the
// current tip. Subsequent tip changes arrive on the channel returned by
// HeadersNotifyChan.
func (n *Node) SubscribeHeaders(ctx context.Context) (*HeadersTip, error) {
	var out HeadersTip
	if err := n.server.request(ctx, "blockchain.headers.subscribe", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HeadersNotifyChan returns the underlying server's headers notification
// channel.
func (n *Node) HeadersNotifyChan() <-chan *HeadersTip { return n.server.HeadersNotifyChan() }

// SubscribeScripthash issues `blockchain.scripthash.subscribe` for a single
// scripthash and returns the current status.
func (n *Node) SubscribeScripthash(ctx context.Context, scripthash string) (*ScripthashStatus, error) {
	var status string
	if err := n.server.request(ctx, "blockchain.scripthash.subscribe",
		positional{scripthash}, &status); err != nil {
		return nil, err
	}
	return &ScripthashStatus{Scripthash: scripthash, Status: status}, nil
}

// UnsubscribeScripthash issues `blockchain.scripthash.unsubscribe`. Errors
// are logged but not returned; an unsubscribe failure is not interesting to
// most callers.
func (n *Node) UnsubscribeScripthash(ctx context.Context, scripthash string) {
	var ok bool
	if err := n.server.request(ctx, "blockchain.scripthash.unsubscribe",
		positional{scripthash}, &ok); err != nil {
		log.Debugf("electrum: scripthash unsubscribe %s: %v", scripthash, err)
	}
}

// ScripthashNotifyChan returns the underlying server's scripthash notification
// channel.
func (n *Node) ScripthashNotifyChan() <-chan *ScripthashStatus {
	return n.server.ScripthashNotifyChan()
}

// GetHistory issues `blockchain.scripthash.get_history`.
func (n *Node) GetHistory(ctx context.Context, scripthash string) ([]HistoryEntry, error) {
	var out []HistoryEntry
	if err := n.server.request(ctx, "blockchain.scripthash.get_history",
		positional{scripthash}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListUnspent issues `blockchain.scripthash.listunspent`.
func (n *Node) ListUnspent(ctx context.Context, scripthash string) ([]UnspentEntry, error) {
	var out []UnspentEntry
	if err := n.server.request(ctx, "blockchain.scripthash.listunspent",
		positional{scripthash}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetTransactionVerbose issues `blockchain.transaction.get` with verbose=true.
// Note: some servers do not support verbose mode; callers should fall back to
// GetRawTransaction.
func (n *Node) GetTransactionVerbose(ctx context.Context, txid string) (*VerboseTx, error) {
	var out VerboseTx
	if err := n.server.request(ctx, "blockchain.transaction.get",
		positional{txid, true}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetRawTransaction issues `blockchain.transaction.get` with verbose=false,
// returning the hex-encoded raw transaction.
//
// The returned bytes are verified to actually hash (double-SHA256, reversed)
// to the requested txid. Without this check, a hostile server can substitute
// arbitrary bytes for a real txid and we would record a transaction that was
// never on chain. This is a cheap, one-shot bound — no Merkle proof, but
// real bytes for the right id.
func (n *Node) GetRawTransaction(ctx context.Context, txid string) (string, error) {
	var out string
	if err := n.server.request(ctx, "blockchain.transaction.get",
		positional{txid, false}, &out); err != nil {
		return "", err
	}
	if err := verifyTxidMatchesHex(n.chain, txid, out); err != nil {
		return "", err
	}
	return out, nil
}

// verifyTxidMatchesHex returns nil if outHex deserializes to a transaction
// whose txid equals the requested txid. The check is a cheap defence against a
// server returning the wrong bytes for a requested txid.
//
// We must hash the no-witness serialization, not the raw bytes. electrum's
// blockchain.transaction.get returns the full network serialization, which for
// a segwit tx carries the marker/flag/witness; SHA256d of those bytes is the
// wtxid, not the txid. wire.MsgTx.TxHash hashes the witness-stripped form,
// which is exactly what the txid commits to — so this works for both legacy
// and segwit transactions.
//
// A Dash special transaction (a masternode registration, a coinbase carrying
// the chain's quorum commitment, ...) has a payload after its lock time that
// wire.MsgTx does not read, and its txid is the hash of the bytes including
// the payload, so Dash is decoded by bisonwire instead.
func verifyTxidMatchesHex(chain bisonwire.Chain, txid, outHex string) error {
	raw, err := hex.DecodeString(outHex)
	if err != nil {
		return fmt.Errorf("electrum: decode tx hex: %w", err)
	}
	if chain == bisonwire.ChainDASH {
		r := bytes.NewReader(raw)
		tx := &bisonwire.Tx{Chain: string(chain)}
		if err := tx.Deserialize(r); err != nil {
			return fmt.Errorf("electrum: deserialize tx: %w", err)
		}
		if r.Len() != 0 {
			return fmt.Errorf("electrum: tx hex has %d trailing bytes after the transaction", r.Len())
		}
		// Dash has no witness data, so the txid is the hash of the bytes as
		// received. Hashing the decoded transaction instead would accept other
		// bytes for it, because bisonwire reads encodings it writes back
		// differently (a non-minimal compact size, a version read as 16 bits).
		if got := chainhash.DoubleHashH(raw).String(); got != txid {
			return fmt.Errorf("electrum: tx hex hashes to %s, requested %s", got, txid)
		}
		return nil
	}
	// wire.MsgTx parses BTC and standard (including segwit) LTC transactions.
	// It does NOT understand LTC MWEB transactions (extension flag 0x08),
	// which fail here just as the previous SHA256d-of-raw check failed to
	// match their txid — verifying those requires chain-aware hashing
	// (bisonwire's litcoinTxHash) and remains a known limitation rather than
	// a regression.
	r := bytes.NewReader(raw)
	var msgTx wire.MsgTx
	if err := msgTx.Deserialize(r); err != nil {
		return fmt.Errorf("electrum: deserialize tx: %w", err)
	}
	// Reject trailing bytes. Deserialize stops at the transaction boundary, so
	// a server appending arbitrary bytes after a valid tx would otherwise pass
	// — the prior whole-buffer hash would have rejected it.
	if r.Len() != 0 {
		return fmt.Errorf("electrum: tx hex has %d trailing bytes after the transaction", r.Len())
	}
	got := msgTx.TxHash().String()
	if got != txid {
		return fmt.Errorf("electrum: tx hex hashes to %s, requested %s", got, txid)
	}
	return nil
}

// Broadcast issues `blockchain.transaction.broadcast` and returns the txid
// reported by the server.
func (n *Node) Broadcast(ctx context.Context, rawTxHex string) (string, error) {
	var txid string
	if err := n.server.request(ctx, "blockchain.transaction.broadcast",
		positional{rawTxHex}, &txid); err != nil {
		return "", err
	}
	return txid, nil
}

// EstimateFee issues `blockchain.estimatefee` for a given confirmation target
// and returns the fee rate in satoshis per kilobyte.
//
// The protocol returns a floating-point value in coin units per kilobyte, or
// -1 when the daemon lacks enough data. We surface -1 as an error so callers
// can fall back to a default rate.
func (n *Node) EstimateFee(ctx context.Context, confTarget int32) (int64, error) {
	var coinsPerKB float64
	if err := n.server.request(ctx, "blockchain.estimatefee",
		positional{confTarget}, &coinsPerKB); err != nil {
		return 0, err
	}
	if coinsPerKB <= 0 {
		return 0, errors.New("electrum: server cannot estimate fee for given target")
	}
	return int64(coinsPerKB * 1e8), nil
}

// maxAdvertisedPeers bounds how many peers ServerPeers parses from a single
// server.peers.subscribe reply. Honest deployments advertise a few dozen
// peers; a hostile server can pack tens of thousands of fabricated entries
// into one reply, each of which would become a stored pool candidate and a
// potential dial. Entries past the cap are ignored. (The wire-level frame
// size is separately bounded by maxFrameSize in server.go.)
const maxAdvertisedPeers = 64

// ServerPeers issues `server.peers.subscribe` (a one-shot query despite the
// name) and parses the reply into dialable ssl candidates, at most
// maxAdvertisedPeers of them. Each raw entry is [ip, hostname, [features...]]
// where features include a protocol version ("v1.4") and port tags ("s50002"
// = ssl, "t50001" = tcp). Only ssl-capable peers speaking protocol 1.4+ are
// returned; the recommendation conveys no trust — candidates prove themselves
// at handshake like any other server.
func (n *Node) ServerPeers(ctx context.Context) ([]*ServerAddr, error) {
	var raw [][]interface{}
	if err := n.server.request(ctx, "server.peers.subscribe", nil, &raw); err != nil {
		return nil, err
	}
	var out []*ServerAddr
	for _, entry := range raw {
		if len(out) == maxAdvertisedPeers {
			break
		}
		if len(entry) < 3 {
			continue
		}
		host, _ := entry[1].(string)
		feats, _ := entry[2].([]interface{})
		if host == "" || feats == nil {
			continue
		}
		var sslPort, version string
		for _, f := range feats {
			fs, _ := f.(string)
			switch {
			case strings.HasPrefix(fs, "s") && len(fs) > 1:
				sslPort = fs[1:]
			case strings.HasPrefix(fs, "v"):
				version = fs[1:]
			}
		}
		if sslPort == "" || version == "" {
			continue
		}
		if !protoAtLeast(version, 1, 4) {
			continue
		}
		out = append(out, &ServerAddr{
			Proto:      "ssl",
			Addr:       host + ":" + sslPort,
			SkipVerify: true,
		})
	}
	return out, nil
}

// protoAtLeast reports whether a server-advertised protocol version string
// ("1.4", "1.4.2", "1.10") is at least major.minor. Numeric comparison —
// lexicographic ordering would reject a future "1.10".
func protoAtLeast(version string, major, minor int) bool {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min_, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return maj > major || (maj == major && min_ >= minor)
}

// GetMerkle issues `blockchain.transaction.get_merkle`: the merkle branch
// proving a confirmed transaction's inclusion in the block at height.
func (n *Node) GetMerkle(ctx context.Context, txid string, height int32) (*MerkleProof, error) {
	var out MerkleProof
	if err := n.server.request(ctx, "blockchain.transaction.get_merkle",
		positional{txid, height}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
