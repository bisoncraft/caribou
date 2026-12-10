// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package near

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/util/keygen"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/asset/keystore"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/txdb"
	"github.com/decred/base58"
	"github.com/decred/dcrd/hdkeychain/v3"
)

const (
	walletTypeRPC = "rpc"
	keyFileName   = "near-keyfile.json"

	// tipPollInterval is how often to check for new blocks.
	tipPollInterval = 5 * time.Second

	// transactionValidityPeriod is the protocol's
	// transaction_validity_period genesis parameter: a transaction
	// referencing block R can only be included while the chain head is
	// within this many blocks of R. It is 86400 on both mainnet and
	// testnet (per EXPERIMENTAL_genesis_config). A pending transaction the
	// network still does not know this far past its reference block can
	// never be included.
	transactionValidityPeriod = 86400

	// pendingExpiryMargin pads transactionValidityPeriod before a pending
	// transaction is declared dead, absorbing any boundary ambiguity in
	// the inclusion rule. At ~1-second blocks the margin costs about two
	// minutes.
	pendingExpiryMargin = 100

	// refHeightKey is the WalletTransaction.AdditionalData key holding the
	// height of the block a sent transaction referenced — the tip at send
	// time. The pending-transaction poller uses it to prove a
	// still-unknown transaction dead once the validity period has lapsed.
	refHeightKey = "refHeight"
)

var (
	rpcWalletDefinition = &asset.WalletDefinition{
		Seeded:      true,
		Type:        walletTypeRPC,
		Tab:         "Native",
		Description: "NEAR Protocol wallet",
		ConfigOpts: []*asset.ConfigOption{{
			Key:         "rpcprovider",
			DisplayName: "RPC Providers",
			Description: "Comma-separated list of NEAR RPC endpoint URLs. Leave empty to use the built-in providers.",
		}},
	}

	WalletInfo = asset.WalletInfo{
		Name:             "NEAR Protocol",
		AssetClass:       util.AssetClassCoins,
		UnitInfo:         UnitInfo,
		AvailableWallets: []*asset.WalletDefinition{rpcWalletDefinition},
		Network: &asset.Network{
			ID:            BipID,
			NativeAssetID: BipID,
			Priority:      true,
		},
	}

	seedDerivationPath = []uint32{
		hdkeychain.HardenedKeyStart + 44,  // purpose 44'
		hdkeychain.HardenedKeyStart + 397, // NEAR coin type 397'
		hdkeychain.HardenedKeyStart,       // account 0'
		hdkeychain.HardenedKeyStart,       // 0' (hardened for ed25519)
		hdkeychain.HardenedKeyStart,       // 0' (hardened for ed25519)
	}

	// namedAccountRE matches NEAR's protocol-level account ID grammar
	// (NEP-0006): lowercase-alphanumeric parts separated by '.', each part
	// internally separated by '-'/'_'. There is no required top-level
	// suffix -- this accepts every valid named account, including the small
	// set of legacy top-level accounts registered before NEAR restricted
	// top-level account creation to .near/.testnet (e.g. "aurora"), which a
	// stricter .near/.testnet-only check used to reject outright. NEAR has
	// no address checksum at the protocol level (unlike ETH's EIP-55 or
	// BTC's base58check), so no syntax check here can catch a truncation or
	// transposition that still happens to form a valid-looking name (e.g.
	// "bo.near" for "bob.near") -- a stricter suffix requirement only ever
	// caught one narrow truncation shape (dropping the whole suffix) at the
	// cost of rejecting every legitimate account outside it. Overall length
	// (2-64) is checked separately in ValidateAddress.
	namedAccountRE = regexp.MustCompile(`^(([a-z0-9]+[-_])*[a-z0-9]+\.)*([a-z0-9]+[-_])*[a-z0-9]+$`)
)

func init() {
	asset.Register(BipID, &Driver{})
	registerToken(usdcTokenID, "Circle's USDC NEP-141 token on NEAR.", util.Mainnet, util.Testnet)
}

// Driver implements asset.Driver and asset.Creator.
type Driver struct{}

var _ asset.Driver = (*Driver)(nil)
var _ asset.Creator = (*Driver)(nil)

func (d *Driver) Open(cfg *asset.WalletConfig, logger util.Logger, network util.Network) (asset.Wallet, error) {
	return newWallet(cfg, logger, network)
}

func (d *Driver) DecodeCoinID(coinID []byte) (string, error) {
	return decodeCoinID(coinID)
}

func (d *Driver) Info() *asset.WalletInfo {
	wi := WalletInfo
	return &wi
}

func (d *Driver) Exists(walletType, dataDir string, settings map[string]string, net util.Network) (bool, error) {
	if walletType != walletTypeRPC {
		return false, fmt.Errorf("unknown wallet type %q", walletType)
	}
	keyFile := filepath.Join(dataDir, keyFileName)
	_, err := os.Stat(keyFile)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func (d *Driver) Create(_ context.Context, params *asset.CreateWalletParams) error {
	if params.Type != walletTypeRPC {
		return fmt.Errorf("unknown wallet type %q", params.Type)
	}
	if len(params.Seed) == 0 {
		return fmt.Errorf("wallet seed cannot be empty")
	}
	privKey, zero, err := privKeyFromSeed(params.Seed)
	if err != nil {
		return err
	}
	defer zero()

	if err := os.MkdirAll(params.DataDir, 0700); err != nil {
		return fmt.Errorf("error creating data directory: %w", err)
	}

	seed := privKey.Seed()
	defer encode.ClearBytes(seed)
	pubKey := privKey.Public().(ed25519.PublicKey)
	return keystore.Save(filepath.Join(params.DataDir, keyFileName), seed, pubKey, params.Pass)
}

// NearWallet implements asset.Wallet and asset.Authenticator for the NEAR
// Protocol.
type NearWallet struct {
	log         util.Logger
	net         util.Network
	emit        *asset.WalletEmitter
	peersChange func(uint32, error)
	dataDir     string
	settings    map[string]string
	torProxy    string

	keyMtx    sync.RWMutex
	privKey   ed25519.PrivateKey // nil when locked
	pubKey    ed25519.PublicKey
	accountID string // hex-encoded public key (implicit account)

	// ctx is set in Connect and cancelled on shutdown. Interface methods
	// that take no context of their own use it so their RPC calls abort
	// with the wallet instead of running to the client timeout.
	ctx       context.Context
	ctxCancel context.CancelFunc

	// rpc is set on Connect. It is accessed atomically because the
	// trait-exposed fee-estimate methods can be reached (via Core) before
	// or concurrently with Connect. Read it through client().
	rpc  atomic.Pointer[rpcClient]
	txDB txdb.NetworkTxDB

	tipMtx  sync.RWMutex
	tipHash [32]byte
	tip     uint64
	tipTime time.Time

	nonceMtx sync.Mutex
	nonce    uint64

	// gasMtx guards the cached network gas price used for fee estimates.
	gasMtx        sync.Mutex
	gasPrice      *big.Int
	gasPriceStamp time.Time

	// lastScannedHeight is the last block height that was scanned for
	// incoming transactions.
	lastScannedHeight uint64

	// prevBacklog is the scan backlog (newTip - lastScannedHeight) observed
	// at the end of the previous scanIncomingTxs call, so a backlog that is
	// growing across polls (the drain rate has gone non-positive) can be
	// logged rather than discovered only when it becomes severe.
	prevBacklog uint64

	// stallCount tracks how many consecutive polls scanIncomingTxs has
	// failed to make any progress past stalledHeight, so a single
	// permanently-failing height cannot wedge the watermark forever.
	stallCount    uint64
	stalledHeight uint64

	// tokenContracts maps every known NEP-141 token contract address on
	// this wallet's network (regardless of whether the user has added the
	// token) to its asset ID, so the receive scan can recognize an
	// incoming token transfer's target contract and its history is
	// already present the moment the token is added.
	tokenContracts map[string]uint32

	// tokenWalletsMtx guards tokenWallets.
	tokenWalletsMtx sync.RWMutex
	// tokenWallets holds the currently open TokenWallets, keyed by asset
	// ID, so the receive scan can notify a token wallet's own emitter
	// when it detects an incoming transfer for it.
	tokenWallets map[uint32]*TokenWallet

	// lastChunkHash tracks the most recently processed chunk hash for
	// each shard, keyed by shard ID. NEAR reuses a shard's previous
	// chunk hash for any block in which that shard produced no new
	// chunk, so skipping an already-seen hash avoids a wasted getChunk
	// call without missing any transactions (the chunk's contents cannot
	// have changed since last time).
	lastChunkHash map[int]string

	// metaTable holds the persisted scan cursor. Set in Connect; nil (and
	// the cursor helpers below are no-ops) if a wallet is never connected,
	// which unit tests that call scanIncomingTxs directly rely on.
	metaTable txdb.StoreTable
	// scanBackoff cools down the incoming-transfer scan after a failure, so
	// a persistently broken RPC path doesn't get hammered every tipPoller
	// tick. Zero value is ready to use.
	scanBackoff scanBackoff
}

var _ asset.Wallet = (*NearWallet)(nil)
var _ asset.Authenticator = (*NearWallet)(nil)
var _ asset.Withdrawer = (*NearWallet)(nil)
var _ asset.TxFeeEstimator = (*NearWallet)(nil)

func newWallet(cfg *asset.WalletConfig, logger util.Logger, network util.Network) (*NearWallet, error) {
	keyFile := filepath.Join(cfg.DataDir, keyFileName)
	pubKeyB, err := keystore.PubKey(keyFile)
	if err != nil {
		return nil, fmt.Errorf("error loading key file: %w", err)
	}

	pubKey := ed25519.PublicKey(pubKeyB)
	accountID := hex.EncodeToString(pubKey)

	tokenContracts := make(map[string]uint32, len(Tokens))
	for id, tok := range Tokens {
		if addr, ok := tok.NetContracts[network]; ok {
			tokenContracts[addr] = id
		}
	}

	return &NearWallet{
		log:            logger,
		net:            network,
		emit:           cfg.Emit,
		peersChange:    cfg.PeersChange,
		dataDir:        cfg.DataDir,
		settings:       cfg.Settings,
		torProxy:       cfg.TorProxy,
		pubKey:         pubKey,
		accountID:      accountID,
		txDB:           cfg.NetworkTxDB,
		tokenContracts: tokenContracts,
		lastChunkHash:  make(map[int]string),
	}, nil
}

// errNotConnected is returned by client() when the wallet's RPC client has
// not been set (Connect not yet run).
var errNotConnected = errors.New("wallet not connected")

// client returns the wallet's RPC client, or errNotConnected if Connect has
// not run. It reads the pointer atomically, so it is safe to call
// concurrently with Connect.
func (w *NearWallet) client() (*rpcClient, error) {
	rpc := w.rpc.Load()
	if rpc == nil {
		return nil, errNotConnected
	}
	return rpc, nil
}

// Unlock decrypts the private key using the wallet password.
func (w *NearWallet) Unlock(pw []byte) error {
	keyFile := filepath.Join(w.dataDir, keyFileName)
	seed, err := keystore.Open(keyFile, pw)
	if err != nil {
		return fmt.Errorf("error decrypting key: %w", err)
	}
	defer encode.ClearBytes(seed)

	privKey := ed25519.NewKeyFromSeed(seed)

	// Verify the decrypted key matches the stored public key.
	derivedPub := privKey.Public().(ed25519.PublicKey)
	if !derivedPub.Equal(w.pubKey) {
		encode.ClearBytes(privKey)
		return fmt.Errorf("decrypted key does not match stored public key")
	}

	w.keyMtx.Lock()
	w.privKey = privKey
	w.keyMtx.Unlock()
	return nil
}

// Lock zeros the private key.
func (w *NearWallet) Lock() error {
	w.keyMtx.Lock()
	defer w.keyMtx.Unlock()
	if w.privKey != nil {
		encode.ClearBytes(w.privKey)
		w.privKey = nil
	}
	return nil
}

// Locked returns true if the private key is not loaded.
func (w *NearWallet) Locked() bool {
	w.keyMtx.RLock()
	defer w.keyMtx.RUnlock()
	return w.privKey == nil
}

func (w *NearWallet) Connect(ctx context.Context) (_ *sync.WaitGroup, err error) {
	w.ctx, w.ctxCancel = context.WithCancel(ctx)
	defer func() {
		if err != nil {
			w.ctxCancel()
		}
	}()

	rpc, err := newRPCClient(w.rpcEndpoints(), w.torProxy, w.log)
	if err != nil {
		return nil, fmt.Errorf("error creating RPC client: %w", err)
	}
	w.rpc.Store(rpc)

	// The transaction database (w.txDB) is the master tx DB handle supplied by
	// Core via WalletConfig.NetworkTxDB; the wallet does not own its lifecycle.

	// Fetch initial block.
	block, err := rpc.getBlock(w.ctx, "final")
	if err != nil {
		if w.peersChange != nil {
			w.peersChange(0, err)
		}
		return nil, fmt.Errorf("error fetching initial block: %w", err)
	}
	if w.peersChange != nil {
		w.peersChange(1, nil)
	}
	w.tipMtx.Lock()
	w.tip = block.Header.Height
	w.tipTime = time.Unix(0, int64(block.Header.Timestamp))
	copy(w.tipHash[:], decodeBlockHash(block.Header.Hash))
	w.tipMtx.Unlock()

	// lastScannedHeight resumes from a persisted cursor across restarts, so
	// a wallet that was closed and reopened doesn't silently skip scanning
	// whatever arrived in between. Only a genuine first run (no cursor ever
	// written) seeds at the current tip; pre-existing history is not
	// backfilled.
	if w.txDB != nil {
		metaTable, err := w.txDB.Table(scanMetaTableName)
		if err != nil {
			return nil, fmt.Errorf("error opening scan meta table: %w", err)
		}
		w.metaTable = metaTable

		cursor, err := w.getScanCursor()
		if err != nil {
			return nil, fmt.Errorf("error reading scan cursor: %w", err)
		}
		if cursor != 0 {
			w.lastScannedHeight = cursor
		} else {
			w.lastScannedHeight = block.Header.Height
			if err := w.setScanCursor(w.lastScannedHeight); err != nil {
				w.log.Errorf("Error seeding scan cursor: %v", err)
			}
		}
	} else {
		w.lastScannedHeight = block.Header.Height
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.tipPoller(ctx)
	}()

	return &wg, nil
}

func (w *NearWallet) Info() *asset.WalletInfo {
	wi := WalletInfo
	return &wi
}

func (w *NearWallet) Balance() (*asset.Balance, error) {
	rpc, err := w.client()
	if err != nil {
		return nil, err
	}
	info, err := rpc.viewAccount(w.ctx, w.accountID)
	if err != nil {
		// Account may not exist yet (no funds received). Return zero balance.
		if isAccountNotFound(err) {
			return &asset.Balance{}, nil
		}
		return nil, fmt.Errorf("error querying account: %w", err)
	}

	available, ok := parseYoctoNEAR(info.Amount)
	if !ok {
		return nil, fmt.Errorf("error parsing account balance %q", info.Amount)
	}

	locked, ok := parseYoctoNEAR(info.Locked)
	if !ok {
		return nil, fmt.Errorf("error parsing locked balance %q", info.Locked)
	}

	// info.Amount includes the yoctoNEAR staked for the account's own storage
	// (roughly 182 bytes for a bare implicit account, more with access keys
	// and contract state), which is not spendable: a transfer that leaves the
	// account under this amount is rejected on-chain with
	// LackBalanceForState. It also includes the fee a transfer that spends
	// this balance would burn, reserved here at the same 1x transferGas the
	// pre-flight in sendActions charges (spendableYoctoMarginAtGas with
	// margin=1) -- without it Available reports an amount that this
	// wallet's own pre-flight then rejects, so a caller that sends exactly
	// Available (the max-fill every UI offers) gets ErrInsufficientBalance
	// on a balance the wallet just called spendable. Move both into Locked,
	// mirroring how xrp reports its reserve, so Available reflects what can
	// actually be sent while Available+Locked still equals the on-chain
	// total.
	reserve := new(big.Int).Add(storageReserve(info), w.estimateFeeYocto())
	availableAfterStorage := new(big.Int).Sub(available, reserve)
	if availableAfterStorage.Sign() < 0 {
		availableAfterStorage.SetUint64(0)
	}
	movedToLocked := new(big.Int).Sub(available, availableAfterStorage)
	locked = new(big.Int).Add(locked, movedToLocked)

	return &asset.Balance{
		Available: YoctoToDrops(availableAfterStorage),
		Locked:    YoctoToDrops(locked),
	}, nil
}

func (w *NearWallet) DepositAddress() (string, error) {
	return w.accountID, nil
}

func (w *NearWallet) OwnsDepositAddress(address string) (bool, error) {
	// Exact match, not case-insensitive: w.accountID is always the lowercase
	// hex encoding of the public key, and NEAR account IDs are lowercase
	// only, so an EqualFold match would also accept an uppercase variant
	// that ValidateAddress itself would reject.
	return address == w.accountID, nil
}

// reserveNonce reserves the next access-key nonce for a transaction. Callers
// must hold nonceMtx. It advances past both the network's current view of
// the account's nonce and any nonce already reserved by an earlier call, so
// two sends issued back-to-back don't compute the same nonce while the
// first transaction has yet to be reflected in the final access-key view.
func (w *NearWallet) reserveNonce(ctx context.Context, rpc *rpcClient) (uint64, error) {
	akInfo, err := rpc.viewAccessKey(ctx, w.accountID, w.pubKeyBase58(), "final")
	if err != nil {
		return 0, fmt.Errorf("error querying access key: %w", err)
	}
	nonce := akInfo.Nonce + 1
	if w.nonce+1 > nonce {
		nonce = w.nonce + 1
	}
	w.nonce = nonce
	return nonce, nil
}

func (w *NearWallet) Send(address string, value, _ uint64) (asset.Coin, error) {
	if !w.ValidateAddress(address) {
		return nil, fmt.Errorf("invalid NEAR address %q", address)
	}
	if value == 0 {
		return nil, fmt.Errorf("cannot send zero value")
	}
	// The balance pre-flight lives in sendActions, inside nonceMtx, so it
	// covers every send path (native, token, storage deposit) against a
	// balance read that a concurrent send can't invalidate out from under it.
	return w.sendYocto(address, DropsToYocto(value))
}

// sendYocto signs and broadcasts a transfer, retrying once with a refreshed
// nonce if the network rejects the first attempt for a stale nonce. On-chain
// execution failures are returned as errors; only transfers that executed
// (or may yet execute, when the broadcast wait times out) are recorded.
func (w *NearWallet) sendYocto(address string, yoctoAmount *big.Int) (asset.Coin, error) {
	w.keyMtx.RLock()
	if w.privKey == nil {
		w.keyMtx.RUnlock()
		return nil, fmt.Errorf("wallet is locked")
	}
	privKey := w.privKey
	w.keyMtx.RUnlock()

	rpc, err := w.client()
	if err != nil {
		return nil, err
	}

	result, hash, refHeight, err := w.sendActions(w.ctx, rpc, privKey, address, []action{transferAction(yoctoAmount)}, yoctoAmount, transferGas)

	var rejected bool
	var failureMsg string
	switch {
	case err == nil:
		if result.Status.Failure != nil {
			// The transaction executed but its actions failed: terminal, and
			// the nonce was consumed. Record it as confirmed-and-rejected so
			// the burnt gas is visible in history, then report the failure.
			rejected = true
			failureMsg = string(result.Status.Failure)
		}
	case errors.Is(err, errBroadcastAmbiguous):
		// The broadcast may or may not have been accepted. Record the
		// transaction as pending; the reserved nonce is not reused. The tip
		// poller resolves the final status. Returning an error here would
		// invite a retry that could double-send.
		w.log.Warnf("Transfer %s broadcast outcome unknown; recording as pending: %v", base58.Encode(hash[:]), err)
	default:
		return nil, fmt.Errorf("error broadcasting transaction: %w", err)
	}

	// Prefer the actual fee burnt; fall back to an estimate only when the
	// execution outcome is not yet known (ambiguous broadcast).
	var fees uint64
	if err == nil {
		fees = result.feeDrops()
	}
	if fees == 0 {
		fees = w.estimateFee()
	}

	value := YoctoToDrops(yoctoAmount)
	txID := base58.Encode(hash[:])
	recipient := address
	wtx := &txdb.WalletTransaction{
		Type:      txdb.Send,
		ID:        txID,
		Amount:    value,
		Fees:      fees,
		NetworkID: BipID,
		AssetID:   BipID,
		Recipient: &recipient,
		Confirmed: rejected,
		Rejected:  rejected,
		// The reference height lets the pending poller prove the
		// transaction dead if the network never sees it.
		AdditionalData: map[string]string{refHeightKey: strconv.FormatUint(refHeight, 10)},
	}
	if rejected {
		wtx.BlockNumber, wtx.Timestamp = w.resolveBlock(w.ctx, rpc, result.TransactionOutcome.BlockHash)
	}

	if w.txDB != nil {
		if err := w.txDB.StoreTx(wtx); err != nil {
			w.log.Errorf("Error storing send tx: %v", err)
		}
	}

	if w.emit != nil {
		w.emit.TransactionNote(wtx, true)
	}

	if rejected {
		return nil, fmt.Errorf("transfer failed on-chain: %s", failureMsg)
	}
	return &coin{txHash: hash, value: value}, nil
}

// sendActions reserves a nonce, then signs and broadcasts a transaction
// with the given receiver and actions, retrying once with a refreshed nonce
// if the network rejects the first attempt for a stale nonce. Both the
// native transfer and token paths route through here so they share the
// retry behavior and the balance pre-flight below. attachedYocto is the
// total yoctoNEAR the actions will spend from this account (a transfer
// deposit, or a token send's storage_deposit plus its 1-yoctoNEAR
// ft_transfer deposit) -- not the gas fee, which the pre-flight reserves
// separately, priced at gasBudget (the actual gas attached to actions, e.g.
// ftTransferGas+storageDepositGas for a token send -- transferGas alone
// would under-reserve a function-call transaction's gas by orders of
// magnitude).
func (w *NearWallet) sendActions(ctx context.Context, rpc *rpcClient, privKey ed25519.PrivateKey, receiverID string, actions []action, attachedYocto *big.Int, gasBudget int64) (result *txResult, hash [32]byte, refHeight uint64, err error) {
	w.nonceMtx.Lock()
	defer w.nonceMtx.Unlock()

	// Checked here, inside nonceMtx, so every send path (native Send,
	// Withdraw, TokenWallet.Send) shares one gate instead of each caller
	// duplicating it. This does not by itself close the race between two
	// rapid concurrent sends: viewAccount queries "final" finality, which
	// lags a few seconds regardless of when or how many times it's queried,
	// so back-to-back sends can still both read the same pre-send balance.
	// margin=1 (not the 2x spendableYocto reserves for Withdraw's max-sweep
	// headroom) matches the 1x fee StandardSendFee/FeeRate report to
	// callers; EstimateSendTxFee's own admission check is stricter, at 2x.
	spendable, err := w.spendableYoctoMarginAtGas(ctx, rpc, 1, gasBudget)
	if err != nil {
		return nil, hash, 0, fmt.Errorf("error checking balance: %w", err)
	}
	if attachedYocto.Cmp(spendable) > 0 {
		return nil, hash, 0, asset.ErrInsufficientBalance
	}

	nonce, err := w.reserveNonce(ctx, rpc)
	if err != nil {
		return nil, hash, 0, err
	}

	result, hash, refHeight, err = w.broadcastActions(ctx, rpc, privKey, receiverID, actions, nonce)
	if err != nil && isInvalidNonce(err) {
		// An authoritative InvalidNonce means this transaction was rejected
		// and did not execute, so a fresh-nonce retry is a new send rather
		// than a duplicate of a possibly-live transaction. (An ambiguous
		// broadcast is never an InvalidNonce error, so it cannot reach here.)
		// The nonce may have been consumed by our own lagging watermark or by
		// the same key in another wallet instance; refresh and retry once.
		akInfo, akErr := rpc.viewAccessKey(ctx, w.accountID, w.pubKeyBase58(), "optimistic")
		if akErr != nil {
			return nil, hash, 0, fmt.Errorf("nonce refresh failed after %v: %w", err, akErr)
		}
		if akInfo.Nonce >= nonce {
			nonce = akInfo.Nonce + 1
		} else {
			nonce++
		}
		w.nonce = nonce
		result, hash, refHeight, err = w.broadcastActions(ctx, rpc, privKey, receiverID, actions, nonce)
	}
	return result, hash, refHeight, err
}

// broadcastActions builds, signs, and submits a single transaction with the
// given nonce, waiting for optimistic execution. refHeight is the height of
// the block the transaction references, after which the transaction's
// validity period is measured.
func (w *NearWallet) broadcastActions(ctx context.Context, rpc *rpcClient, privKey ed25519.PrivateKey, receiverID string, actions []action, nonce uint64) (_ *txResult, hash [32]byte, refHeight uint64, _ error) {
	w.tipMtx.RLock()
	blockHash := w.tipHash
	refHeight = w.tip
	w.tipMtx.RUnlock()

	tx := &nearTransaction{
		signerID:   w.accountID,
		publicKey:  [32]byte(w.pubKey),
		nonce:      nonce,
		receiverID: receiverID,
		blockHash:  blockHash,
		actions:    actions,
	}

	txBytes := serializeTransaction(tx)
	hash = sha256.Sum256(txBytes)
	sig := ed25519.Sign(privKey, hash[:])
	signedTx := serializeSignedTransaction(txBytes, sig)

	result, err := rpc.sendTx(ctx, encodeSignedTx(signedTx))
	return result, hash, refHeight, err
}

func (w *NearWallet) ValidateAddress(address string) bool {
	// Implicit account: 64-char lowercase hex string (ed25519 pubkey). NEAR
	// account IDs are lowercase only; hex.DecodeString alone would also
	// accept A-F, which is not a valid NEAR implicit account.
	if len(address) == 64 {
		if address != strings.ToLower(address) {
			return false
		}
		_, err := hex.DecodeString(address)
		return err == nil
	}
	// Named account: length 2-64 per NEP-0006, checked separately from
	// namedAccountRE since a regex quantifier bounding the whole
	// dot-separated string is harder to read than this.
	if len(address) < 2 || len(address) > 64 {
		return false
	}
	return namedAccountRE.MatchString(address)
}

func (w *NearWallet) SyncStatus() (*asset.SyncStatus, error) {
	w.tipMtx.RLock()
	tip := w.tip
	tipTime := w.tipTime
	w.tipMtx.RUnlock()

	synced := time.Since(tipTime) < time.Duration(MaxBlockInterval)*time.Second

	return &asset.SyncStatus{
		Synced: synced,
		Blocks: tip,
	}, nil
}

// StandardSendFee returns the estimated fee in drops for a simple transfer,
// derived from the current network gas price. The feeRate argument is
// ignored; NEAR fees are protocol-priced.
func (w *NearWallet) StandardSendFee(_ uint64) uint64 {
	return w.estimateFee()
}

// estimateFee is estimateFeeYocto in drops, rounded up.
func (w *NearWallet) estimateFee() uint64 {
	return YoctoToDropsCeil(w.estimateFeeYocto())
}

// estimateFeeYocto returns the estimated cost of a simple transfer at the
// current (cached) gas price, falling back to DefaultFee when no gas price
// has ever been obtained.
func (w *NearWallet) estimateFeeYocto() *big.Int {
	return w.estimateFeeYoctoAtGas(transferGas)
}

// estimateFeeYoctoAtGas prices a gas budget at the current (cached) gas
// price, falling back to DefaultFee (calibrated for a bare transfer's
// transferGas) scaled to this budget when no gas price has ever been
// obtained.
func (w *NearWallet) estimateFeeYoctoAtGas(gasBudget int64) *big.Int {
	if gp := w.cachedGasPrice(); gp != nil {
		return new(big.Int).Mul(gp, big.NewInt(gasBudget))
	}
	return new(big.Int).Div(
		new(big.Int).Mul(DropsToYocto(DefaultFee), big.NewInt(gasBudget)),
		big.NewInt(transferGas),
	)
}

// estimateFeeAtGas prices a gas budget at the current (cached) gas price,
// in drops rounded up, falling back to DefaultFee when no gas price has
// ever been obtained. An attached budget is an upper bound on the burn —
// unused gas is refunded — so this overstates; callers use it only as a
// placeholder until the actual burn is known.
func (w *NearWallet) estimateFeeAtGas(gas int64) uint64 {
	if gp := w.cachedGasPrice(); gp != nil {
		return YoctoToDropsCeil(new(big.Int).Mul(gp, big.NewInt(gas)))
	}
	return DefaultFee
}

// gasPriceTTL is how long a fetched gas price is considered fresh. NEAR's
// gas price moves slowly (at most ~1%/block under congestion), so a short
// TTL tracks it closely without an RPC round trip per estimate.
const gasPriceTTL = time.Minute

// cachedGasPrice returns the network gas price, refreshed at most once per
// gasPriceTTL. Returns the last known price if the RPC is unavailable, or
// nil if no price was ever fetched. The RPC call is made without holding
// gasMtx, so estimate callers never serialize behind an in-flight fetch,
// and the stamp is advanced on failure too so a persistent outage backs off
// for gasPriceTTL rather than re-sweeping every endpoint on every estimate.
func (w *NearWallet) cachedGasPrice() *big.Int {
	w.gasMtx.Lock()
	cached, stamp := w.gasPrice, w.gasPriceStamp
	w.gasMtx.Unlock()
	// Back off for gasPriceTTL after any attempt, success or failure, so a
	// persistent outage does not re-sweep every endpoint on every estimate;
	// callers get the last known price (nil → DefaultFee) meanwhile.
	if !stamp.IsZero() && time.Since(stamp) < gasPriceTTL {
		return cached
	}

	rpc, err := w.client()
	if err != nil {
		return cached
	}
	gp, err := rpc.gasPrice(w.ctx)

	w.gasMtx.Lock()
	defer w.gasMtx.Unlock()
	w.gasPriceStamp = time.Now()
	if err != nil {
		w.log.Warnf("Error fetching gas price: %v", err)
		return w.gasPrice // last known (may be nil)
	}
	w.gasPrice = gp
	return gp
}

// withdrawFeeMargin scales the fee reserved when computing a maximum
// spendable amount. Gas prices can rise between estimation and the blocks
// where the transfer's receipts execute; the unspent margin simply remains
// in the account.
const withdrawFeeMargin = 2

// storageReserve returns the yoctoNEAR reserved for an account's storage
// (StorageUsed × storageAmountPerByte), which is not spendable: a transfer
// that leaves the account under this amount is rejected on-chain with
// LackBalanceForState. Shared by Balance and spendableYoctoMargin so the two
// can't drift apart.
func storageReserve(info *accountInfo) *big.Int {
	return new(big.Int).Mul(new(big.Int).SetUint64(info.StorageUsed), storageAmountPerByte)
}

// spendableYoctoMarginAtGas returns the balance available to a transaction's
// attached deposit after reserving the protocol storage stake for the
// account's current size and a fee allowance for gasBudget scaled by margin.
// ctx and rpc are threaded through explicitly (rather than using w.ctx and
// w.client()) so a caller holding its own request-scoped context and RPC
// handle -- sendActions, in particular -- gets a check that actually honors
// them.
func (w *NearWallet) spendableYoctoMarginAtGas(ctx context.Context, rpc *rpcClient, margin, gasBudget int64) (*big.Int, error) {
	info, err := rpc.viewAccount(ctx, w.accountID)
	if err != nil {
		if isAccountNotFound(err) {
			return new(big.Int), nil
		}
		return nil, fmt.Errorf("error querying account: %w", err)
	}
	bal, ok := parseYoctoNEAR(info.Amount)
	if !ok {
		return nil, fmt.Errorf("error parsing account balance %q", info.Amount)
	}
	reserve := storageReserve(info)
	fee := new(big.Int).Mul(w.estimateFeeYoctoAtGas(gasBudget), big.NewInt(margin))
	spendable := bal.Sub(bal, reserve)
	spendable.Sub(spendable, fee)
	if spendable.Sign() < 0 {
		spendable.SetUint64(0)
	}
	return spendable, nil
}

// spendableYoctoMargin is spendableYoctoMarginAtGas priced at a bare
// transfer's gas (transferGas), using the wallet's own context and RPC
// client.
func (w *NearWallet) spendableYoctoMargin(margin int64) (*big.Int, error) {
	rpc, err := w.client()
	if err != nil {
		return nil, err
	}
	return w.spendableYoctoMarginAtGas(w.ctx, rpc, margin, transferGas)
}

// spendableYocto is spendableYoctoMargin at withdrawFeeMargin (2x), used to
// cap a maximum-sweep amount (Withdraw): the extra margin absorbs a gas-price
// rise between estimation and the blocks where the transfer's receipts
// execute.
func (w *NearWallet) spendableYocto() (*big.Int, error) {
	return w.spendableYoctoMargin(withdrawFeeMargin)
}

// Withdraw sends funds to address with the fee subtracted from value. The
// amount is additionally capped so the account retains its storage stake:
// requesting the full balance withdraws the maximum the protocol allows.
func (w *NearWallet) Withdraw(address string, value, _ uint64) (asset.Coin, error) {
	if !w.ValidateAddress(address) {
		return nil, fmt.Errorf("invalid NEAR address %q", address)
	}
	if value == 0 {
		return nil, fmt.Errorf("cannot withdraw zero value")
	}
	spendable, err := w.spendableYocto()
	if err != nil {
		return nil, err
	}
	amt := DropsToYocto(value)
	amt.Sub(amt, w.estimateFeeYocto())
	if amt.Cmp(spendable) > 0 {
		amt.Set(spendable)
	}
	if amt.Sign() <= 0 {
		return nil, fmt.Errorf("withdraw value %d drops cannot cover the fee and storage reserve", value)
	}
	return w.sendYocto(address, amt)
}

// EstimateSendTxFee returns the estimated fee for a simple transfer,
// verifying that the balance covers the send. The provided feeRate is
// ignored; NEAR fees are protocol-priced.
func (w *NearWallet) EstimateSendTxFee(address string, value, _ uint64, subtract, maxWithdraw bool) (fee uint64, isValidAddress bool, err error) {
	fee = w.estimateFee()
	if value == 0 && !maxWithdraw {
		return 0, false, fmt.Errorf("cannot send zero value")
	}
	spendable, err := w.spendableYocto()
	if err != nil {
		return 0, false, err
	}
	switch {
	case maxWithdraw:
		if spendable.Sign() <= 0 {
			return 0, false, fmt.Errorf("balance cannot cover the fee and storage reserve")
		}
	case subtract:
		// Mirror Withdraw, which subtracts the fee and caps the amount at the
		// spendable balance. Erroring when value-fee exceeds spendable would
		// reject exactly the max-balance withdrawal Withdraw fulfills.
		amt := DropsToYocto(value)
		amt.Sub(amt, w.estimateFeeYocto())
		if amt.Cmp(spendable) > 0 {
			amt.Set(spendable)
		}
		if amt.Sign() <= 0 {
			return 0, false, fmt.Errorf("value %d drops cannot cover the fee and storage reserve", value)
		}
	default:
		if DropsToYocto(value).Cmp(spendable) > 0 {
			return 0, false, fmt.Errorf("insufficient balance to send %d drops plus %d fee", value, fee)
		}
	}
	return fee, w.ValidateAddress(address), nil
}

// FeeRate satisfies asset.Wallet, returning the standard per-transaction fee
// in the wallet's atomic unit.
func (w *NearWallet) FeeRate() uint64 {
	return w.StandardSendFee(0)
}

func (w *NearWallet) TxHistory(req *txdb.TxHistoryRequest) (*txdb.TxHistoryResponse, error) {
	if w.txDB == nil || req == nil {
		return &txdb.TxHistoryResponse{}, nil
	}
	// nil selects this network's native-asset records, excluding any token
	// wallet's transactions sharing this NetworkTxDB.
	return w.txDB.GetAssetTxs(nil, req)
}

func (w *NearWallet) WalletTransaction(ctx context.Context, txID string) (*txdb.WalletTransaction, error) {
	// Check the local DB first.
	if w.txDB != nil {
		wt, err := w.txDB.GetTx(txID)
		if err != nil {
			return nil, err
		}
		if wt != nil {
			return wt, nil
		}
	}

	// Try querying the RPC.
	rpc, err := w.client()
	if err != nil {
		return nil, err
	}
	result, err := rpc.txStatus(ctx, txID, w.accountID)
	if err != nil {
		if isUnknownTransaction(err) {
			return nil, asset.CoinNotFoundError
		}
		return nil, fmt.Errorf("error looking up transaction %s: %w", txID, err)
	}

	txType := txdb.Send
	if result.Transaction.ReceiverID == w.accountID && result.Transaction.SignerID != w.accountID {
		txType = txdb.Receive
	}

	fees := result.feeDrops()
	if fees == 0 {
		fees = w.estimateFee()
	}
	wt := &txdb.WalletTransaction{
		Type:      txType,
		ID:        txID,
		Amount:    result.transferAmount(),
		Fees:      fees,
		NetworkID: BipID,
		AssetID:   BipID,
		Confirmed: result.Status.isSuccess(),
	}

	if txType == txdb.Send {
		recipient := result.Transaction.ReceiverID
		wt.Recipient = &recipient
	}

	if result.Status.isSuccess() {
		wt.BlockNumber, wt.Timestamp = w.resolveBlock(ctx, rpc, result.TransactionOutcome.BlockHash)
	}

	return wt, nil
}

func (w *NearWallet) PendingTransactions(_ context.Context) []*txdb.WalletTransaction {
	if w.txDB == nil {
		return nil
	}
	pending, err := w.txDB.GetAssetPendingTxs(nil)
	if err != nil {
		w.log.Errorf("Error getting pending txs: %v", err)
		return nil
	}
	return pending
}

// tipPoller polls for new blocks and checks pending transactions. The RPC
// client is stable for the poller's lifetime — a reconfigure spawns a fresh
// Connect and poller — so it is loaded once here.
func (w *NearWallet) tipPoller(ctx context.Context) {
	ticker := time.NewTicker(tipPollInterval)
	defer ticker.Stop()

	rpc := w.rpc.Load()
	if rpc == nil {
		return
	}

	for {
		select {
		case <-ticker.C:
			block, err := rpc.getBlock(ctx, "final")
			if err != nil {
				w.log.Errorf("Error fetching block: %v", err)
				if w.peersChange != nil {
					w.peersChange(0, err)
				}
				continue
			}
			if w.peersChange != nil {
				w.peersChange(1, nil)
			}

			w.tipMtx.Lock()
			newTip := block.Header.Height > w.tip
			if newTip {
				w.tip = block.Header.Height
				w.tipTime = time.Unix(0, int64(block.Header.Timestamp))
				copy(w.tipHash[:], decodeBlockHash(block.Header.Hash))
			}
			w.tipMtx.Unlock()

			if newTip {
				if w.emit != nil {
					w.emit.TipChange(block.Header.Height)
				}
				w.checkPendingTxs(ctx, rpc, block.Header.Height)
				w.scanIncomingTick(ctx, rpc, block.Header.Height)
			}

		case <-ctx.Done():
			return
		}
	}
}

// checkPendingTxs queries the RPC for pending transactions and updates the
// database when they confirm or fail. Deliberately unfiltered (every asset
// sharing this NetworkTxDB, not just the native one): TokenWallet has no
// poller of its own, so this is the only reconciliation loop for token
// pending txs too. That's safe here (unlike SOL) because this loop never
// re-derives a tx's type/amount from the wallet's own address — it only
// updates BlockNumber/Timestamp/Confirmed/Rejected on the existing record
// looked up by the tx's own ID.
func (w *NearWallet) checkPendingTxs(ctx context.Context, rpc *rpcClient, tip uint64) {
	if w.txDB == nil {
		return
	}
	pending, err := w.txDB.GetPendingTxs()
	if err != nil {
		w.log.Errorf("Error getting pending txs: %v", err)
		return
	}
	for _, tx := range pending {
		result, err := rpc.txStatus(ctx, tx.ID, w.accountID)
		if err != nil {
			// txStatus queries with wait_until:NONE, so a genuine
			// UNKNOWN_TRANSACTION is a definitive answer -- only then is it
			// safe to age the tx out via maybeExpirePendingTx's refHeight
			// comparison. Any other error (transient RPC failure, etc.)
			// proves nothing about the transaction's existence. A single
			// endpoint's UNKNOWN_TRANSACTION isn't enough either: expiry is
			// irreversible (a fresh nonce can be issued for a retry once a
			// tx is marked dead), so corroborate against every endpoint
			// before trusting a lagging or non-canonical node's negative.
			if isUnknownTransaction(err) && rpc.txUnknownEverywhere(ctx, tx.ID, w.accountID) {
				w.maybeExpirePendingTx(tx, tip)
			} else {
				w.log.Tracef("Pending tx %s not yet available: %v", tx.ID, err)
			}
			continue
		}
		blockHeight, blockTime := w.resolveBlock(ctx, rpc, result.TransactionOutcome.BlockHash)
		if result.Status.isSuccess() {
			tx.BlockNumber = blockHeight
			tx.Timestamp = blockTime
			tx.Confirmed = true
			if fees := result.feeDrops(); fees > 0 {
				tx.Fees = fees
			}
			if err := w.txDB.StoreTx(tx); err != nil {
				w.log.Errorf("Error updating confirmed tx %s: %v", tx.ID, err)
				continue
			}
			w.log.Infof("Transaction %s confirmed at block %d", tx.ID, blockHeight)
			if w.emit != nil {
				w.emit.TransactionNote(tx, false)
			}
		} else if result.Status.Failure != nil {
			w.log.Warnf("Transaction %s failed: %s", tx.ID, string(result.Status.Failure))
			// A failed tx is terminal: it is finalized (Confirmed) and did not
			// have its intended effect (Rejected), matching the convention used
			// by the other wallets. Marking it Confirmed removes it from the
			// pending set so it is no longer monitored.
			tx.BlockNumber = blockHeight
			tx.Timestamp = blockTime
			tx.Confirmed = true
			tx.Rejected = true
			if err := w.txDB.StoreTx(tx); err != nil {
				w.log.Errorf("Error updating failed tx %s: %v", tx.ID, err)
			}
		}
	}
}

// maybeExpirePendingTx marks a pending transaction rejected once it is
// provably dead: the network has no record of it (only a definitive
// UNKNOWN_TRANSACTION reaches here — transport failures prove nothing) and
// the chain has advanced past the validity period of the block the
// transaction referenced, so it can never be included. Without this, a
// broadcast that was recorded pending on an ambiguous outcome but never
// reached the chain would be reported pending forever, with no signal that
// it is safe to re-send.
func (w *NearWallet) maybeExpirePendingTx(tx *txdb.WalletTransaction, tip uint64) {
	refHeight, err := strconv.ParseUint(tx.AdditionalData[refHeightKey], 10, 64)
	if err != nil {
		return // no reference height recorded; death cannot be proven
	}
	if tip <= refHeight+transactionValidityPeriod+pendingExpiryMargin {
		return // still inside the inclusion window
	}
	w.log.Warnf("Pending transaction %s was never observed by the network and its validity "+
		"period (reference height %d) has lapsed at height %d; marking it rejected", tx.ID, refHeight, tip)
	tx.Confirmed = true
	tx.Rejected = true
	if err := w.txDB.StoreTx(tx); err != nil {
		w.log.Errorf("Error updating dead tx %s: %v", tx.ID, err)
		return
	}
	if w.emit != nil {
		w.emit.TransactionNote(tx, false)
	}
}

// resolveBlock looks up the height and timestamp (unix seconds) for a block
// hash. Falls back to the current tip if the lookup fails.
func (w *NearWallet) resolveBlock(ctx context.Context, rpc *rpcClient, blockHash string) (height, tsSec uint64) {
	if blockHash != "" {
		block, err := rpc.getBlockByHash(ctx, blockHash)
		if err == nil {
			return block.Header.Height, block.Header.Timestamp / 1_000_000_000
		}
		w.log.Warnf("Error resolving block hash %s: %v", blockHash, err)
	}
	w.tipMtx.RLock()
	defer w.tipMtx.RUnlock()
	return w.tip, uint64(w.tipTime.Unix())
}

// maxScanBlocks limits how many blocks we scan in a single poll cycle to
// avoid excessive RPC calls after a long offline period.
const maxScanBlocks = 10

// scanBackoffMin and scanBackoffMax bound the cooldown applied after a
// scanIncomingTxs tick fails, so a persistently broken RPC path (e.g. a
// provider missing a method this scan depends on) doesn't get hammered
// every tipPoller tick forever.
const (
	scanBackoffMin = 30 * time.Second
	scanBackoffMax = 30 * time.Minute
)

// scanBackoff is the cooldown applied after a scanIncomingTxs tick fails.
// Zero value is ready to use.
type scanBackoff struct {
	mtx   sync.Mutex
	until time.Time
	delay time.Duration
}

func (b *scanBackoff) blocked(now time.Time) bool {
	b.mtx.Lock()
	defer b.mtx.Unlock()
	return now.Before(b.until)
}

func (b *scanBackoff) failed(now time.Time) {
	b.mtx.Lock()
	defer b.mtx.Unlock()
	if b.delay == 0 {
		b.delay = scanBackoffMin
	} else if b.delay *= 2; b.delay > scanBackoffMax {
		b.delay = scanBackoffMax
	}
	b.until = now.Add(b.delay)
}

func (b *scanBackoff) succeeded() {
	b.mtx.Lock()
	defer b.mtx.Unlock()
	b.delay = 0
	b.until = time.Time{}
}

// scanMetaTableName is the metaTable name holding the persisted scan cursor.
const scanMetaTableName = "meta"

// lastScannedHeightKey is the metaTable key for the persisted scan cursor.
var lastScannedHeightKey = []byte("lastScannedHeight")

// getScanCursor returns the persisted scan cursor, or 0 if metaTable is
// unset (a wallet that was never connected) or the cursor was never written.
func (w *NearWallet) getScanCursor() (uint64, error) {
	if w.metaTable == nil {
		return 0, nil
	}
	b, err := w.metaTable.Get(lastScannedHeightKey)
	if errors.Is(err, txdb.ErrKeyNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(b) < 8 {
		return 0, nil
	}
	return binary.BigEndian.Uint64(b), nil
}

// setScanCursor persists the scan cursor. A no-op if metaTable is unset.
func (w *NearWallet) setScanCursor(n uint64) error {
	if w.metaTable == nil {
		return nil
	}
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, n)
	return w.metaTable.Set(lastScannedHeightKey, b, txdb.WithReplace())
}

// scanIncomingTick runs one poll's worth of incoming-transfer scanning,
// gated by scanBackoff, and persists whatever lastScannedHeight ends up at
// -- scanIncomingTxs never advances it past a height it didn't actually (or
// provisionally) observe, so persisting is always safe, not just on
// success.
func (w *NearWallet) scanIncomingTick(ctx context.Context, rpc *rpcClient, newTip uint64) {
	if w.scanBackoff.blocked(time.Now()) {
		return
	}
	if w.scanIncomingTxs(ctx, rpc, newTip) {
		w.scanBackoff.succeeded()
	} else {
		w.scanBackoff.failed(time.Now())
	}
	if err := w.setScanCursor(w.lastScannedHeight); err != nil {
		w.log.Errorf("Error persisting scan cursor: %v", err)
	}
}

// maxStallRetries bounds how many consecutive polls scanIncomingTxs may
// fail to make any progress past the same height before that height is
// force-advanced past. This is a backstop so that a single permanently
// failing response (one this package's classifiers do not recognize) can
// not wedge the watermark forever; the failure is still logged loudly when
// this triggers.
const maxStallRetries = 120 // ~10 minutes at tipPollInterval

// scanIncomingTxs scans blocks since the last checkpoint (bounded to
// maxScanBlocks per call, oldest first) for incoming native and NEP-141
// token transfers. lastScannedHeight only ever advances past a height once
// it, and every height before it, was fully processed: any other
// block-fetch error stops the loop, and a chunk that failed to fetch or a
// receive that failed to record stops the checkpoint from advancing past
// it, so nothing is silently skipped — the remainder is retried on a
// later call instead.
//
// A NEAR block height that is not (yet) known to the queried node
// (UNKNOWN_BLOCK) is not proof the producer slot was skipped: a
// load-balanced or lagging RPC endpoint returns the same error for a
// height it simply has not received yet. Such a height is recorded as a
// provisional gap and left out of the watermark; it only folds into
// lastScannedHeight once a later height in this window is fetched
// successfully, which is positive proof the node is past it. A window
// that ends in unresolved trailing gaps stops without advancing past
// them, and is retried (against what may by then be a caught-up node) on
// the next poll. A window that is entirely unresolved gaps — nothing
// in it to confirm any of them — makes zero progress the same as a real
// failure, and is bounded by the same maxStallRetries backstop. ok is false
// when this tick made no progress (a real fetch/store failure, or a window
// of entirely unresolved gaps), so scanIncomingTick's backoff can cool down
// a persistently broken RPC path; a benign no-op (nothing new to scan) is
// not a failure.
func (w *NearWallet) scanIncomingTxs(ctx context.Context, rpc *rpcClient, newTip uint64) (ok bool) {
	if w.txDB == nil {
		return true
	}
	if w.lastChunkHash == nil {
		w.lastChunkHash = make(map[int]string)
	}

	startHeight := w.lastScannedHeight + 1
	if newTip < startHeight {
		return true
	}

	// Below maxScanBlocks, the backlog is expected to oscillate with
	// ordinary poll-to-poll timing jitter (newTip advances by roughly
	// tipPollInterval's worth of blocks each call); only above it has the
	// scan genuinely fallen behind what a single call can drain, which is
	// the condition worth surfacing.
	backlog := newTip - w.lastScannedHeight
	if backlog > maxScanBlocks && backlog > w.prevBacklog {
		w.log.Warnf("Receive scan backlog growing: %d blocks behind tip (was %d)", backlog, w.prevBacklog)
	}
	w.prevBacklog = backlog

	endHeight := newTip
	if endHeight-startHeight >= maxScanBlocks {
		endHeight = startHeight + maxScanBlocks - 1
	}

	scanned := w.lastScannedHeight
	stalled := false
	sawGap := false
	var stallHeight uint64 // first height in this window not yet confirmed
	for height := startHeight; height <= endHeight; height++ {
		block, err := rpc.getBlockByHeight(ctx, height)
		if err != nil {
			// isGarbageCollectedBlock is grouped with isUnknownBlock here:
			// both mean "this endpoint has nothing at this height", and
			// both are handled identically -- left as a provisional gap
			// that either folds in once a later height confirms, or is
			// eventually force-advanced past by the maxStallRetries
			// backstop below. A non-archival RPC node that has GC'd a
			// height this far behind newTip is not expected in practice
			// (maxScanBlocks keeps the window small), but the classifier
			// exists so it degrades the same way rather than falling into
			// the unclassified-error break below.
			if isUnknownBlock(err) || isGarbageCollectedBlock(err) {
				// A single endpoint's negative is not proof the height was
				// skipped network-wide -- a lagging or non-canonical node
				// can answer UNKNOWN_BLOCK for a height another endpoint
				// would happily serve. Corroborate before trusting it,
				// same concern as checkPendingTxs' UNKNOWN_TRANSACTION.
				if !rpc.blockUnservedEverywhere(ctx, height) {
					w.log.Warnf("Error fetching block %d for receive scan: an endpoint reported "+
						"it unavailable but another endpoint serves it", height)
					break
				}
				// Provisional gap: do not advance scanned here. If a
				// later height in this window is fetched successfully,
				// scanned will jump past this height then, which is
				// exactly the "fold in once confirmed" behavior. If
				// this is the last height(s) in the window, scanned
				// simply stays behind it for the next poll to retry.
				sawGap = true
				if stallHeight == 0 {
					stallHeight = height
				}
				w.log.Tracef("Height %d unavailable; provisional gap pending confirmation", height)
				continue
			}
			w.log.Warnf("Error fetching block %d for receive scan: %v", height, err)
			break
		}
		blockTime := block.Header.Timestamp / 1_000_000_000
		blockOK := true
		for _, chunk := range block.Chunks {
			if w.lastChunkHash[chunk.ShardID] == chunk.ChunkHash {
				// NEAR reuses a shard's previous chunk hash for any
				// block in which that shard produced no new chunk;
				// its contents were already scanned last time.
				continue
			}
			if !w.scanChunk(ctx, rpc, chunk.ChunkHash, height, blockTime) {
				blockOK = false
				continue
			}
			w.lastChunkHash[chunk.ShardID] = chunk.ChunkHash
		}
		if blockOK && !stalled {
			scanned = height
			stallHeight = 0 // this height, and any gap before it, is now confirmed
		} else {
			if stallHeight == 0 {
				stallHeight = height
			}
			stalled = true
		}
	}

	// A window that is entirely unresolved provisional gaps makes no
	// progress either, and must count toward the stall backstop the same
	// as a real fetch/store failure: otherwise a run of UNKNOWN_BLOCK
	// heights at least maxScanBlocks long would repeat this same
	// unadvancing window forever, with stalled never set (there is no
	// failure to set it) and so the backstop below would never trigger.
	noProgress := stalled || (sawGap && scanned == w.lastScannedHeight)
	if noProgress {
		// Keyed by stallHeight (the actual height that failed to
		// confirm), not scanned+1: a provisional gap ahead of the real
		// failure would otherwise be counted as the stuck point, so the
		// backstop would exhaust its retries on the gap first and only
		// then start counting toward the real failure, doubling recovery
		// time.
		if w.stalledHeight == stallHeight {
			w.stallCount++
			if w.stallCount >= maxStallRetries {
				w.log.Errorf("Receive scan stalled at height %d for %d consecutive polls; forcing watermark past it", stallHeight, w.stallCount)
				scanned = stallHeight
				w.stallCount = 0
			}
		} else {
			w.stalledHeight = stallHeight
			w.stallCount = 1
		}
	} else {
		w.stallCount = 0
	}

	w.lastScannedHeight = scanned
	return !noProgress
}

// scanChunk fetches a chunk and stores any incoming native or NEP-141
// token transfer transactions. It reports whether every transaction in
// the chunk was fully processed (recorded or definitively ruled out) —
// false means at least one needs to be retried on a later scan.
//
// chunk.Transactions catches a plain transfer or a direct ft_transfer call.
// chunk.Receipts additionally catches a native transfer that is
// contract-mediated or crosses a shard (a wrap.near unwrap, a solver
// payout, an intents withdrawal), which a transactions-only scan would
// never see: the originating transaction in those cases names the
// contract as its receiver, never this account. A NEP-366 meta-transaction's
// nested Delegate action is still not seen; tracked as a known gap, not
// fixed here.
func (w *NearWallet) scanChunk(ctx context.Context, rpc *rpcClient, chunkHash string, blockHeight, blockTime uint64) bool {
	chunk, err := rpc.getChunk(ctx, chunkHash)
	if err != nil {
		if isUnknownChunk(err) {
			// Not treated as definitive: the block that named this chunk
			// may have come from a different, better-synced endpoint than
			// the one that just answered UNKNOWN_CHUNK for it (rpcClient
			// fails over per-call, not per-height). Retried like any
			// other failure; the maxStallRetries backstop in
			// scanIncomingTxs bounds how long that retry can go on for a
			// chunk that is genuinely gone (garbage-collected).
			w.log.Warnf("Chunk %s at height %d unavailable (UNKNOWN_CHUNK): %v", chunkHash, blockHeight, err)
			return false
		}
		w.log.Warnf("Error fetching chunk %s: %v", chunkHash, err)
		return false
	}

	ok := true
	for i := range chunk.Transactions {
		ct := &chunk.Transactions[i]
		if ct.SignerID == w.accountID {
			continue // our own outgoing transaction
		}
		if ct.ReceiverID == w.accountID {
			if !w.scanNativeReceive(ctx, rpc, ct, blockHeight, blockTime) {
				ok = false
			}
			continue
		}
		if tokenID, found := w.tokenContracts[ct.ReceiverID]; found {
			if !w.scanTokenReceive(ctx, rpc, ct, tokenID, blockHeight, blockTime) {
				ok = false
			}
		}
	}

	for i := range chunk.Receipts {
		r := &chunk.Receipts[i]
		// "system" is the predecessor on gas-refund receipts, which return
		// this account's own unused gas from an outgoing send -- not an
		// incoming transfer, and recording it would double-count the send
		// in history.
		if r.ReceiverID != w.accountID || r.PredecessorID == w.accountID || r.PredecessorID == "system" {
			continue
		}
		if r.Receipt.Action == nil {
			// A data receipt carries no transfer.
			continue
		}
		// SignerID equals PredecessorID exactly when this receipt is the
		// direct, first-hop receipt produced by a transaction the signer
		// submitted -- i.e. an ordinary plain transfer, which the
		// transactions loop above already recorded (it matches on the same
		// ReceiverID == w.accountID). Without this, a plain transfer would
		// be recorded twice: once as the transaction, once as its own
		// action receipt one block later. A genuinely contract-mediated
		// credit (wrap.near unwrap, an intents payout) has SignerID fixed
		// at the chain's original caller while PredecessorID is the
		// contract that issued this specific receipt, so the two differ
		// and it is still recorded here -- that's the case the
		// transactions loop can never see.
		if r.Receipt.Action.SignerID == r.PredecessorID {
			continue
		}
		if !w.storeNativeReceive(r.ReceiptID, r.PredecessorID, r.Receipt.Action.Actions, blockHeight, blockTime) {
			ok = false
		}
	}

	return ok
}

// scanNativeReceive stores an incoming native NEAR transfer transaction, if
// not already recorded. It reports false if the transaction needs to be
// retried on a later scan (a DB error, or a not-yet-final outcome for a
// multi-action transaction).
func (w *NearWallet) scanNativeReceive(ctx context.Context, rpc *rpcClient, ct *chunkTransaction, blockHeight, blockTime uint64) bool {
	hasTransfer := false
	for _, a := range ct.Actions {
		if a.Transfer != nil {
			hasTransfer = true
			break
		}
	}
	if !hasTransfer {
		return true
	}

	// A NEAR transaction executes as a single receipt: if any action in
	// it fails, the whole receipt fails and any Transfer deposit is
	// refunded. A lone Transfer action cannot partially fail, but a
	// multi-action transaction's outcome must be confirmed before
	// crediting it, the same as a token FunctionCall.
	if len(ct.Actions) > 1 {
		result, err := rpc.txStatus(ctx, ct.Hash, ct.SignerID)
		if err != nil {
			if isUnknownTransaction(err) {
				// Not treated as definitive here: unlike checkPendingTxs
				// (which has a broadcast reference height to judge the tx
				// truly dead against), this tx was just read out of a
				// chunk, so UNKNOWN_TRANSACTION more likely reflects the
				// answering endpoint's own shard-tracking lag than the
				// network's view. Retried like any other failure, bounded
				// by scanIncomingTxs's maxStallRetries backstop.
				w.log.Warnf("Transaction %s status unavailable (UNKNOWN_TRANSACTION): %v", ct.Hash, err)
				return false
			}
			w.log.Warnf("Error checking status of tx %s: %v", ct.Hash, err)
			return false
		}
		if result.Status.isPending() {
			return false
		}
		if !result.Status.isSuccess() {
			return true // definitively failed; nothing to credit
		}
	}

	return w.storeNativeReceive(ct.Hash, ct.SignerID, ct.Actions, blockHeight, blockTime)
}

// storeNativeReceive records a native NEAR credit from actions' Transfer
// deposits under id (a transaction hash or a receipt id -- both
// CryptoHashes, both unique, so txdb's existing-tx dedup covers either
// kind), if not already recorded. It reports false only on a DB error, so
// the caller retries on a later scan.
func (w *NearWallet) storeNativeReceive(id, sender string, actions []txAction, blockHeight, blockTime uint64) bool {
	var amount uint64
	for _, a := range actions {
		if a.Transfer != nil {
			yocto, ok := parseYoctoNEAR(a.Transfer.Deposit)
			if ok {
				amount += YoctoToDrops(yocto)
			}
		}
	}
	if amount == 0 {
		return true
	}

	existing, err := w.txDB.GetTx(id)
	if err != nil {
		w.log.Warnf("Error checking for existing tx %s: %v", id, err)
		return false
	}
	if existing != nil {
		return true
	}

	recipient := w.accountID
	wtx := &txdb.WalletTransaction{
		Type:           txdb.Receive,
		ID:             id,
		Amount:         amount,
		NetworkID:      BipID,
		AssetID:        BipID,
		BlockNumber:    blockHeight,
		Timestamp:      blockTime,
		Confirmed:      true,
		Recipient:      &recipient,
		AdditionalData: map[string]string{"sender": sender},
	}

	if err := w.txDB.StoreTx(wtx); err != nil {
		w.log.Errorf("Error storing receive tx %s: %v", id, err)
		return false
	}

	w.log.Infof("Detected incoming transfer %s: %d drops from %s", id, amount, sender)
	if w.emit != nil {
		w.emit.TransactionNote(wtx, true)
	}
	return true
}

// ftTransferArgs is the subset of ft_transfer args needed to recognize an
// incoming NEP-141 transfer.
type ftTransferArgs struct {
	ReceiverID string `json:"receiver_id"`
	Amount     string `json:"amount"`
}

// scanTokenReceive checks a transaction addressed to a known NEP-141 token
// contract for an ft_transfer naming this account as the receiver, storing
// a Receive record carrying the token's AssetID if found. It reports false if the
// transaction needs to be retried on a later scan.
//
// Only ft_transfer is recognized, not ft_transfer_call: this wallet's
// account is always a plain (non-contract) account, so a ft_transfer_call
// naming it as receiver_id can never succeed — NEP-141 requires the
// receiver to implement ft_on_transfer, which a plain account cannot, so
// the transfer is always refunded in full even though the transaction
// itself reports success.
//
// A FunctionCall's receipt can fail, or not yet be finalized, independently
// of the transaction's inclusion in the chunk (e.g. the sender was never
// storage-registered, or its token balance was insufficient) — the receipt
// executes at least one block after the transaction is included — so the
// outcome is confirmed with the RPC before crediting it.
func (w *NearWallet) scanTokenReceive(ctx context.Context, rpc *rpcClient, ct *chunkTransaction, tokenID uint32, blockHeight, blockTime uint64) bool {
	amountTotal := new(big.Int)
	for _, a := range ct.Actions {
		if a.FunctionCall == nil || a.FunctionCall.MethodName != "ft_transfer" {
			continue
		}
		argsJSON, err := base64.StdEncoding.DecodeString(a.FunctionCall.Args)
		if err != nil {
			w.log.Warnf("Error base64-decoding ft_transfer args in tx %s: %v", ct.Hash, err)
			continue
		}
		var args ftTransferArgs
		if err := json.Unmarshal(argsJSON, &args); err != nil {
			w.log.Warnf("Error unmarshaling ft_transfer args in tx %s: %v", ct.Hash, err)
			continue
		}
		if args.ReceiverID != w.accountID {
			continue
		}
		amt, ok := new(big.Int).SetString(args.Amount, 10)
		if !ok {
			w.log.Warnf("Error parsing ft_transfer amount %q in tx %s", args.Amount, ct.Hash)
			continue
		}
		amountTotal.Add(amountTotal, amt)
	}
	if amountTotal.Sign() == 0 {
		return true
	}

	existing, err := w.txDB.GetTx(ct.Hash)
	if err != nil {
		w.log.Warnf("Error checking for existing tx %s: %v", ct.Hash, err)
		return false
	}
	if existing != nil {
		return true
	}

	result, err := rpc.txStatus(ctx, ct.Hash, ct.SignerID)
	if err != nil {
		if isUnknownTransaction(err) {
			// See scanNativeReceive: not treated as definitive here, for
			// the same reason.
			w.log.Warnf("Token transaction %s status unavailable (UNKNOWN_TRANSACTION): %v", ct.Hash, err)
			return false
		}
		w.log.Warnf("Error checking status of token tx %s: %v", ct.Hash, err)
		return false
	}
	if result.Status.isPending() {
		return false
	}
	if !result.Status.isSuccess() {
		return true // definitively failed; nothing to credit
	}

	if !amountTotal.IsUint64() {
		// NEP-141 amounts are u128; this wallet's history schema is not.
		// Retrying cannot fix this, so the block is still treated as
		// scanned, but it is logged loudly rather than silently dropped.
		w.log.Errorf("ft_transfer amount %s in tx %s exceeds the wallet's uint64 amount field; not recorded", amountTotal, ct.Hash)
		return true
	}
	amount := amountTotal.Uint64()

	sender := ct.SignerID
	recipient := w.accountID
	wtx := &txdb.WalletTransaction{
		Type:           txdb.Receive,
		ID:             ct.Hash,
		Amount:         amount,
		NetworkID:      BipID,
		AssetID:        tokenID,
		BlockNumber:    blockHeight,
		Timestamp:      blockTime,
		Confirmed:      true,
		Recipient:      &recipient,
		AdditionalData: map[string]string{"sender": sender},
	}

	if err := w.txDB.StoreTx(wtx); err != nil {
		w.log.Errorf("Error storing token receive tx %s: %v", ct.Hash, err)
		return false
	}

	w.log.Infof("Detected incoming token transfer %s: %d atoms (token %d) from %s", ct.Hash, amount, tokenID, sender)
	w.emitTokenReceive(wtx, tokenID)
	return true
}

// emitTokenReceive notifies the tokenID token wallet's own emitter of a
// newly detected receive, if that token wallet is currently open —
// mirroring the emitter TokenWallet.Send already uses, rather than the
// parent NearWallet's, so the receive is attributed to the token asset in
// the UI, not the native one.
func (w *NearWallet) emitTokenReceive(wtx *txdb.WalletTransaction, tokenID uint32) {
	w.tokenWalletsMtx.RLock()
	tw := w.tokenWallets[tokenID]
	w.tokenWalletsMtx.RUnlock()
	if tw != nil && tw.emit != nil {
		tw.emit.TransactionNote(wtx, true)
	}
}

// rpcEndpoints returns the RPC endpoints to use: the comma-separated
// "rpcprovider" setting when present, else the network's default provider
// ranking.
func (w *NearWallet) rpcEndpoints() []string {
	if setting, ok := w.settings["rpcprovider"]; ok {
		var eps []string
		for _, u := range strings.Split(setting, ",") {
			if u = strings.TrimSpace(u); u != "" {
				eps = append(eps, u)
			}
		}
		if len(eps) > 0 {
			return eps
		}
	}
	if eps, ok := nearrpc.DefaultRPCEndpoints[w.net]; ok {
		return eps
	}
	return nearrpc.DefaultRPCEndpoints[util.Mainnet]
}

// pubKeyBase58 returns the NEAR-formatted public key string "ed25519:<base58>".
func (w *NearWallet) pubKeyBase58() string {
	return "ed25519:" + base58.Encode(w.pubKey)
}

// privKeyFromSeed derives an ed25519 private key from the wallet seed.
func privKeyFromSeed(seed []byte) (ed25519.PrivateKey, func(), error) {
	extKey, err := keygen.GenDeepChild(seed, seedDerivationPath)
	if err != nil {
		return nil, nil, fmt.Errorf("error deriving key: %w", err)
	}

	privKeyBytes, err := extKey.SerializedPrivKey()
	if err != nil {
		extKey.Zero()
		return nil, nil, fmt.Errorf("error serializing private key: %w", err)
	}

	privKey := ed25519.NewKeyFromSeed(privKeyBytes)

	zero := func() {
		extKey.Zero()
		encode.ClearBytes(privKeyBytes)
	}

	return privKey, zero, nil
}

// decodeBlockHash decodes a base58-encoded NEAR block hash.
func decodeBlockHash(s string) []byte {
	b := base58.Decode(s)
	if len(b) < 32 {
		return make([]byte, 32)
	}
	return b[:32]
}

// isAccountNotFound checks if an RPC error indicates a missing account.
func isAccountNotFound(err error) bool {
	if err == nil {
		return false
	}
	if isRPCCause(err, "UNKNOWN_ACCOUNT") {
		return true
	}
	// errors.As, not a type assertion, so wrapping between the RPC layer
	// and callers cannot silently turn a missing account into a hard error.
	var rpcErr *rpcError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Cause != nil {
		// A categorized cause other than UNKNOWN_ACCOUNT (e.g. UNKNOWN_BLOCK,
		// GARBAGE_COLLECTED_BLOCK) is authoritative; don't let a substring
		// in its Data field masquerade as a missing account.
		return false
	}
	return strings.Contains(string(rpcErr.Data), "does not exist")
}

// isUnknownTransaction reports whether err is the node's definitive
// statement that it has no record of the transaction. Transport failures
// and timeouts do not qualify: they prove nothing about the transaction.
func isUnknownTransaction(err error) bool {
	return isRPCCause(err, "UNKNOWN_TRANSACTION")
}

// isUnknownBlock reports whether err is the node's definitive statement
// that no block exists at the requested height or hash. This is not proof
// the height was skipped by the network — see scanIncomingTxs — only that
// the queried node does not have it, which is also what a load-balanced or
// lagging endpoint, or one that has garbage-collected the block, returns.
func isUnknownBlock(err error) bool {
	return isRPCCause(err, "UNKNOWN_BLOCK")
}

// isUnknownChunk reports whether err is the node's definitive statement
// that it has no record of the requested chunk (garbage-collected or
// never tracked by that node).
func isUnknownChunk(err error) bool {
	var rpcErr *rpcError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return rpcErr.Cause != nil && rpcErr.Cause.Name == "UNKNOWN_CHUNK"
}
