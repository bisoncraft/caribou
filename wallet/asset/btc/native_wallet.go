// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package btc

// Package-level note: this file implements NativeWallet, a standalone
// asset.Wallet shared by the btc and ltc packages and used for both the electrum
// and SPV wallet types — they differ only in the chain backend it builds. All
// UTXO operations are delegated to wallet.Wallet (the in-tree utxowallet) which
// owns and manages its chain backend. Swap / FindRedemption methods are
// intentionally absent.

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/feeratefetcher"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/txdb"
	"github.com/bisoncraft/caribou/wallet/utxowallet/assets"
	"github.com/bisoncraft/caribou/wallet/utxowallet/bisonwire"
	"github.com/bisoncraft/caribou/wallet/utxowallet/netparams"
	"github.com/bisoncraft/caribou/wallet/utxowallet/wallet"
	"github.com/bisoncraft/caribou/wallet/utxowallet/wallet/txauthor"
	"github.com/bisoncraft/caribou/wallet/utxowallet/walletdb"
	_ "github.com/bisoncraft/caribou/wallet/utxowallet/walletdb/bdb" // bdb init() registers the walletdb driver
	"github.com/bisoncraft/caribou/wallet/utxowallet/wtxmgr"
	"github.com/btcsuite/btcd/btcjson"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"
)

// dbTimeout is the bbolt open timeout for the wallet and neutrino databases.
const dbTimeout = 20 * time.Second

// defaultAcctNum is the wallet's default account number.
const defaultAcctNum = 0

// wAddrMgrBkt is the waddrmgr namespace bucket key in the wallet database.
var wAddrMgrBkt = []byte("waddrmgr")

// extendAddresses pre-derives extIdx external and intIdx internal addresses
// on the wallet's primary key scope so recovery scans cover previously-used
// addresses. The primary scope is chain-dependent (BIP84 for BTC/LTC, BIP44
// for non-segwit chains like Dash), so it must not be hardcoded — extending a
// non-primary scope would leave the branches actually used for derivation at
// index 0.
func extendAddresses(extIdx, intIdx uint32, btcw *wallet.Wallet) error {
	scopedKeyManager, err := btcw.Manager.FetchScopedKeyManager(btcw.PrimaryScope())
	if err != nil {
		return err
	}

	return walletdb.Update(btcw.Database(), func(dbtx walletdb.ReadWriteTx) error {
		ns := dbtx.ReadWriteBucket(wAddrMgrBkt)
		if extIdx > 0 {
			if err := scopedKeyManager.ExtendExternalAddresses(ns, defaultAcctNum, extIdx); err != nil {
				return err
			}
		}
		if intIdx > 0 {
			return scopedKeyManager.ExtendInternalAddresses(ns, defaultAcctNum, intIdx)
		}
		return nil
	})
}

// ChainConfig carries the per-chain values that parameterize the shared
// NativeWallet, so the btc and ltc asset packages can share one asset.Wallet
// implementation across both the electrum and SPV wallet types. (The
// implementation lives here in asset/btc for now; it will move to a neutral home
// later, together with the other shared wallet.Wallet stack. asset/ltc imports it.)
// ElectrumRecoveryWindow is the default address-recovery window (gap limit)
// for electrum-backed wallets. It drives the address-probe discovery scan
// (chain.AddressProber) that runs during syncWithChain: on a fresh-seed
// restore the scan discovers used addresses branch-wide; on an ordinary
// reconnect it probes only this many addresses beyond each branch's pool top,
// so the per-connect cost is bounded regardless of wallet age. 20 is the
// standard BIP44/electrum gap limit.
const ElectrumRecoveryWindow = 20

type ChainConfig struct {
	Chain       bisonwire.Chain
	ChainParams *chaincfg.Params
	NetParams   *netparams.ChainParams
	Info        *asset.WalletInfo
	// BackendKind selects the chain backend the wallet.Wallet builds and owns.
	// Electrum wallets use BackendElectrum (default); SPV wallets use
	// BackendNeutrino. The wallet constructs the backend from its chainParams and
	// dataDir on the first Synchronize() call.
	BackendKind wallet.BackendKind
	// RecoveryWindow is the default address-recovery window. Electrum sets
	// ElectrumRecoveryWindow, driving the address-probe discovery scan; neutrino
	// sets it >0 so btcwallet's recovery drives the compact-filter scan. The
	// "recoverywindow" wallet setting, when present, overrides this ("0"
	// disables recovery).
	RecoveryWindow uint32
	// FeeRateSources are the external fee-rate APIs the wallet composites into
	// its FeeRate estimate, consulted before the electrum-server fallback. The
	// lean native wallet has no local fee-estimation RPC, so with an empty
	// list FeeRate depends on the electrum fallback alone.
	FeeRateSources []*feeratefetcher.SourceConfig
	// OnTip, if set, is called with the new height each time blocks attach.
	// It runs on the notification loop and must not block.
	OnTip func(height int32)
	// AdjustBalance, if set, can change the balance Balance is about to
	// return, so that what a chain adds (a staked amount) is in every balance
	// the wallet reports, including the ones it pushes itself. It must not
	// block.
	AdjustBalance func(*asset.Balance)
	// Leases is set by a wallet whose outputs are leased with LeaseOutput. Only
	// then does Balance read the leased amount, which it does not otherwise.
	Leases bool
	// OnOpen, if set, is called with the wallet once it is open and before it
	// synchronizes with the chain, so a subscriber sees every transaction the
	// synchronization records. It must not block.
	OnOpen func(*wallet.Wallet)
}

// btcElectrumChainConfig returns the ChainConfig for the BTC electrum wallet.
func btcElectrumChainConfig(chainParams *chaincfg.Params) ChainConfig {
	return ChainConfig{
		Chain:          bisonwire.ChainBTC,
		ChainParams:    chainParams,
		NetParams:      btcTableNetParams(chainParams),
		Info:           WalletInfo,
		BackendKind:    wallet.BackendElectrum,
		FeeRateSources: BitcoinFeeSources(),
		RecoveryWindow: ElectrumRecoveryWindow,
	}
}

// btcTableNetParams looks up the *netparams.ChainParams for chainParams from the
// assets table, which carries ElectrumServers and NeutrinoSeeds. It does NOT
// call chaincfg.Register; registration is only done when explicitly required
// (e.g. assets.NetParams) and must not happen on every wallet open.
func btcTableNetParams(chainParams *chaincfg.Params) *netparams.ChainParams {
	switch chainParams.Name {
	case "testnet3":
		return assets.BTCParams["testnet"]
	case "regtest":
		return assets.BTCParams["simnet"]
	default:
		return assets.BTCParams["mainnet"]
	}
}

// electrumWalletDefinition is the WalletDefinition for the electrum-backed
// seeded BTC wallet. No user-configurable server/proxy knobs; the server is
// chosen automatically from the built-in per-network defaults.
var electrumWalletDefinition = &asset.WalletDefinition{
	Type:        walletTypeElectrum,
	Tab:         "Electrum",
	Description: "Use the built-in electrum-backed light wallet.",
	ConfigOpts:  nil,
	Seeded:      true,
}

// CreateElectrumWallet creates the on-disk btcwallet database for a NativeWallet
// of the chain described by cc — the same database serves the electrum and SPV
// wallet types. No chain backend is started here. Shared by the btc and ltc
// asset packages. opts are forwarded to the underlying loader; production
// callers should leave them empty (default scrypt params), tests may pass
// wallet.WithScryptOptions(&waddrmgr.FastScryptOptions) to avoid paying the
// full KDF cost per wallet.
func CreateElectrumWallet(cc ChainConfig, privPass, seed []byte, bday time.Time, walletDir string, log util.Logger, extIdx, intIdx uint32, opts ...wallet.LoaderOption) error {

	loader := wallet.NewLoader(cc.NetParams, walletDir, true, dbTimeout, 0, opts...) // recovery_window=0; see Connect
	pubPass := []byte(wallet.InsecurePubPassphrase)

	btcw, err := loader.CreateNewWallet(pubPass, privPass, seed, bday)
	if err != nil {
		return fmt.Errorf("CreateNewWallet error: %w", err)
	}

	bail := func() {
		if err := loader.UnloadWallet(); err != nil {
			log.Errorf("Error unloading wallet after createElectrumWallet error: %v", err)
		}
	}

	if extIdx > 0 || intIdx > 0 {
		if err = extendAddresses(extIdx, intIdx, btcw); err != nil {
			bail()
			return fmt.Errorf("failed to set starting address indexes: %w", err)
		}
	}

	if err := loader.UnloadWallet(); err != nil {
		return fmt.Errorf("error unloading wallet: %w", err)
	}
	return nil
}

// createElectrumWallet creates the on-disk btcwallet database for a BTC
// NativeWallet (electrum or SPV).
func createElectrumWallet(privPass, seed []byte, bday time.Time, walletDir string, log util.Logger, extIdx, intIdx uint32, net *chaincfg.Params) error {
	return CreateElectrumWallet(btcElectrumChainConfig(net), privPass, seed, bday, walletDir, log, extIdx, intIdx)
}

// NativeWallet is an asset.Wallet backed by an in-process chain backend — an
// electrumx connection (electrum wallets) or a neutrino chain service (SPV
// wallets). It does NOT embed any ExchangeWallet type. The chain backend is owned
// by the underlying wallet.Wallet, which builds and starts it on Synchronize().
type NativeWallet struct {
	cfg         ChainConfig
	log         util.Logger
	dir         string
	chainParams *chaincfg.Params
	netParams   *netparams.ChainParams
	emit        *asset.WalletEmitter
	peersChange func(uint32, error)
	torProxy    string

	// networkID and assetID identify this wallet's chain in the master
	// transaction database records. This wallet type serves the clone assets
	// (ltc, dash) too, so records must carry the configured chain's identity
	// from ChainConfig.Info, never the btc package's own BipID.
	networkID uint32
	assetID   uint32

	// ctx is the wallet's lifetime context, set in Connect. It is used for
	// on-demand fee-rate fetches so they cancel with the wallet. It is
	// atomic because FeeRate is reachable from request goroutines that have
	// no happens-before edge to an in-flight Connect.
	ctx atomic.Value // context.Context

	// feeFetcher composites external fee-rate sources for FeeRate. The
	// mainnet sources are configured on every network for BTC and LTC; it is
	// nil only for a chain configured without sources.
	feeFetcher *feeratefetcher.Fetcher

	// recoveryWindow is the address-recovery window: the address-probe gap
	// limit for electrum (default ElectrumRecoveryWindow), the block-walk
	// recovery window for neutrino. 0 disables recovery. See
	// wallet.syncWithChain.
	recoveryWindow uint32

	// watchDepths carries the "externalquietdepth" and "sweepinterval"
	// settings (0 = default) into the loader; test knobs for the watch
	// policy's cold-address lifecycle.
	watchDepths [2]int32

	// populated during Connect
	btcw   *wallet.Wallet
	loader *wallet.Loader
	// rescanMtx serializes Rescan, which stops and restarts the wallet and the
	// chain backend underneath the running notification goroutines.
	rescanMtx sync.Mutex
	// txdb is the master transaction database handle, scoped to this wallet's
	// network and supplied by Core via the wallet config. Core owns its lifecycle.
	txdb txdb.NetworkTxDB

	// pendingTxs caches unconfirmed transactions.
	pendingMtx sync.RWMutex
	pendingTxs map[chainhash.Hash]txdb.WalletTransaction

	// receiveTxLastQuery is the block height at which the last history scan
	// of this connection completed; 0 means none has. Connect and Rescan zero
	// it, so the first scan after either is a full one, and SyncStatus reports
	// synced only once a scan has stored it.
	receiveTxLastQuery atomic.Uint64
	// scanFloor is a pending downward override for the next history scan's
	// floor; 0 means none. Both backends normally deliver relevant
	// transactions while they are still unmined, but delivery is not
	// guaranteed to outrun mining: a reconnect, a lagging or restarted
	// server, or a subscription racing a block (routine on simnet, where the
	// harness electrumx pushes lazily and blocks mine within seconds) makes
	// the transaction arrive as an already-mined import, which the
	// coalescing NotificationServer reports under a block below
	// receiveTxLastQuery. The register holds the lowest such height armed
	// since the last scan claimed it. A scan claims it before taking its
	// snapshot and, if it fails or stops early, puts the claimed height back,
	// so every armed height is either scanned by a snapshot taken after it
	// was armed or left armed for the next scan.
	scanFloor atomic.Uint64
	// txHistorySync runs one syncTxHistory pass at a time and reruns it for
	// requests made while a pass is running.
	txHistorySync rerunGuard
	// updatingPending guards updatePendingTransactions, which is reachable both
	// from syncTxHistory and from pendingTxLoop; without it the two could
	// process the same pending tx concurrently and emit duplicate notes.
	updatingPending atomic.Bool

	// chainStateFn, when set, replaces readChainState. Tests set it to drive
	// the history gate without a chain backend.
	chainStateFn func() (chainState, bool)

	// lifeMtx serializes the parts of the wallet's lifecycle that open,
	// restart or unload the live wallet: Connect from opening the wallet
	// until its workers are running, Rescan's restart, and the connection's
	// teardown from the unload on. It guards conn and the replacement of
	// btcw and loader. Where both are held, lifeMtx is taken before histMtx.
	lifeMtx sync.Mutex
	// conn is the current connection, set by Connect and cleared by its
	// teardown. Rescan restarts the wallet only for the connection it
	// entered on.
	conn *walletConn

	// histMtx guards histClosed, histGen and histAnnounce, registers
	// admitted history passes in histPasses, and serializes a scan's final
	// generation check with its cursor store, its history note and its
	// completed sequence against Rescan's reset. Rescan closes admission
	// (histClosed) and bumps histGen, so a pass admitted before the reset can
	// neither store a cursor nor count as completed, and passes are not
	// admitted until the restarted wallet is running again. histPasses gains
	// a member only under histMtx while admission is open, so Rescan can wait
	// for it once admission is closed. Where both are held, histMtx is taken
	// after lifeMtx.
	histMtx    sync.Mutex
	histClosed bool
	histGen    uint64
	histPasses sync.WaitGroup
	// histAnnounce is set when a current-generation scan completes and
	// cleared when Rescan commits to its restart; Connect leaves it alone.
	// While it is clear, scans record rows without a note for each: the
	// first scan since the wallet was constructed and the first after a
	// Rescan import history the user already has, while a reconnect's scan
	// announces the rows new to the transaction database.
	histAnnounce bool
	// scanStarts numbers history scans in the order they begin, before each
	// claims the scan floor and takes its snapshot. histRequested is the
	// lowest start number that a scan must have to pay what is owed, raised
	// by markOwed to one past the scans begun so far; histCompleted is the
	// highest start number of a current-generation scan that completed. A
	// pass is owed while histCompleted < histRequested. All three only rise.
	scanStarts    atomic.Uint64
	histRequested atomic.Uint64
	histCompleted atomic.Uint64
	// histWake wakes the history watcher when a pass becomes owed, a scan
	// completes, or Rescan reopens admission.
	histWake chan struct{}
}

// walletConn identifies one connection of the wallet.
type walletConn struct {
	ctx context.Context
}

// chainState is what the history gate and SyncStatus read from the wallet
// and its chain backend.
type chainState struct {
	// localTip and targetTip are the backend's header tip and the height
	// it is syncing toward; backendSynced is whether it reports itself
	// current.
	localTip, targetTip int32
	backendSynced       bool
	// rescanDone is the wallet's ChainSynced latch: set when this
	// connection's startup rescan, which follows recovery, has finished.
	rescanDone bool
	// syncedTo is the height of the wallet's Manager.SyncedTo block.
	syncedTo int32
}

// synced reports whether the wallet has processed the chain up to the
// backend's tip, after this connection's recovery and rescan. A history scan
// taken then holds everything the session's sync recorded.
func (s chainState) synced() bool {
	return s.backendSynced && s.rescanDone && s.syncedTo > 0 && s.syncedTo >= s.localTip
}

var _ asset.Wallet = (*NativeWallet)(nil)
var _ asset.Authenticator = (*NativeWallet)(nil)
var _ asset.PeerManager = (*NativeWallet)(nil)

// Peers returns the wallet's network peers when the backend manages peers
// (neutrino/SPV); the electrum backend has no peer concept. Satisfies
// asset.PeerManager.
func (w *NativeWallet) Peers() ([]*asset.WalletPeer, error) {
	if w.btcw == nil {
		return nil, nil
	}
	walletPeers, err := w.btcw.Peers()
	if err != nil {
		return nil, err
	}
	return walletPeersToAsset(walletPeers), nil
}

// AddPeer adds a persistent peer, when the backend manages peers.
func (w *NativeWallet) AddPeer(addr string) error {
	if w.btcw == nil {
		return errors.New("native: wallet not connected")
	}
	return w.btcw.AddPeer(addr)
}

// RemovePeer removes a peer added with AddPeer, when the backend manages peers.
func (w *NativeWallet) RemovePeer(addr string) error {
	if w.btcw == nil {
		return errors.New("native: wallet not connected")
	}
	return w.btcw.RemovePeer(addr)
}

// walletPeersToAsset maps []wallet.Peer to []*asset.WalletPeer at the
// asset-package boundary.
func walletPeersToAsset(peers []wallet.Peer) []*asset.WalletPeer {
	if len(peers) == 0 {
		return nil
	}
	out := make([]*asset.WalletPeer, len(peers))
	for i, p := range peers {
		out[i] = &asset.WalletPeer{
			Addr:      p.Addr,
			Connected: p.Connected,
			Source:    walletPeerSourceToAsset(p.Source),
		}
	}
	return out
}

// walletPeerSourceToAsset maps wallet.PeerSource → asset.PeerSource.
func walletPeerSourceToAsset(s wallet.PeerSource) asset.PeerSource {
	switch s {
	case wallet.PeerDefault:
		return asset.WalletDefault
	case wallet.PeerUserAdded:
		return asset.UserAdded
	default:
		return asset.Discovered
	}
}

var _ asset.Rescanner = (*NativeWallet)(nil)

// Rescan drops the wallet's transaction history and re-scans the chain from the
// seed birthday, rediscovering all funds. It satisfies asset.Rescanner; the
// caller should poll SyncStatus to follow progress. The bday argument is ignored
// — the wallet rescans from the birthday stored with its seed.
//
// The mechanics mirror the previous SPV wallet's RescanAsync: stop the wallet
// (which stops the chain client — for neutrino only the client, leaving the
// synced chain service running; for electrum the network), drop the transaction
// history and reset the synced-to height, then restart and re-synchronize so the
// next sync recovers from the birthday. rescanMtx serializes this against itself.
func (w *NativeWallet) Rescan(_ context.Context, _ uint64) error {
	// The request belongs to the connection current when it is made, not to
	// one that replaces it while the request waits for an earlier Rescan.
	w.lifeMtx.Lock()
	conn, btcw := w.conn, w.btcw
	w.lifeMtx.Unlock()

	w.rescanMtx.Lock()
	defer w.rescanMtx.Unlock()

	if conn == nil || btcw == nil {
		return errors.New("native: cannot rescan, wallet not connected")
	}
	if !btcw.CanRescan() {
		// The electrum backend can't restart its network in place, and electrum
		// rediscovers funds by re-querying address history on every sync anyway,
		// so an explicit rescan isn't offered.
		return errors.New("this wallet's backend does not support rescanning")
	}

	return w.withHistoryReset(conn, w.restartForRescan)
}

// withHistoryReset runs restart with history passes shut out, for the
// connection conn. Under histMtx it closes admission, bumps the generation
// and zeroes the cursor and the scan floor, so no pass admitted before can
// store a cursor, send the history note or count as completed. It then waits
// for admitted passes to finish, without holding histMtx, so none reads the
// wallet while restart drops its history, and keeps admission closed through
// restart. Row writes and live notes that an overtaken pass made before the
// wait are kept; they describe transactions the wallet held at the time.
//
// The reset happens only if conn is the current connection and its context
// is live, checked under lifeMtx with the reset, so a request from an ended
// connection leaves the history state of the next one alone. restart runs
// under lifeMtx after the same check is repeated: a connection that ended
// during the wait may already be unloading the wallet, or a new one may have
// replaced it. Either check that fails returns an error, and history is not
// dropped. When restart runs, history notes go silent (histAnnounce) before
// it starts, so the full pass that follows does not announce rediscovered
// history even if restart fails part-way.
//
// Once closed, admission reopens whatever the outcome, and the reopening owes
// a pass under the same lock, so no scan of the new generation begins before
// the mark. The watcher runs that pass as a full scan once the wallet is
// synced.
//
// pendingTxLoop is not shut out. It stores no cursor, sends no history note
// and completes no scan, but a reconciliation can read a transaction's
// details from the wallet before the reset and store the updated row after
// restart, and one during restart can compute confirmations from a SyncedTo
// that recovery has moved back. Such a row records what the chain showed at
// the read, or holds a pending row pending; later reconciliation against the
// restarted wallet's tip corrects it. A transaction that restart has not yet
// rediscovered has no details and is skipped without a write.
func (w *NativeWallet) withHistoryReset(conn *walletConn, restart func() error) error {
	w.lifeMtx.Lock()
	if !w.connCurrent(conn) {
		w.lifeMtx.Unlock()
		return errRescanAbandoned
	}
	w.histMtx.Lock()
	w.histClosed = true
	w.histGen++
	w.receiveTxLastQuery.Store(0)
	w.scanFloor.Store(0)
	w.histMtx.Unlock()
	w.lifeMtx.Unlock()
	defer func() {
		w.histMtx.Lock()
		w.histClosed = false
		w.markOwed()
		w.histMtx.Unlock()
	}()
	w.histPasses.Wait()

	w.lifeMtx.Lock()
	defer w.lifeMtx.Unlock()
	if !w.connCurrent(conn) {
		return errRescanAbandoned
	}
	w.histMtx.Lock()
	w.histAnnounce = false
	w.histMtx.Unlock()
	return restart()
}

// errRescanAbandoned is returned by a Rescan whose connection ended or was
// replaced before the restart.
var errRescanAbandoned = errors.New("native: rescan abandoned, the wallet disconnected")

// connCurrent reports whether conn is the current connection and still live.
// It is called with lifeMtx held.
func (w *NativeWallet) connCurrent(conn *walletConn) bool {
	return conn != nil && w.conn == conn && conn.ctx.Err() == nil
}

// restartForRescan stops the wallet, drops its transaction history, and
// restarts it so it recovers from the seed birthday. The ChainSynced latch is
// cleared once the old notification handlers have stopped, so the history
// gate stays shut until the restarted wallet's own rescan finishes: neutrino
// recovery moves SyncedTo back up to the tip before that rescan completes.
func (w *NativeWallet) restartForRescan() error {
	w.log.Info("Stopping wallet for full rescan...")
	w.btcw.Stop() // also stops the chain client (neutrino: client only)
	w.btcw.WaitForShutdown()
	w.btcw.SetChainSynced(false)

	if err := w.forceRescan(); err != nil {
		// Press on and restart so the wallet isn't left stopped.
		w.log.Errorf("rescan: %v", err)
	}

	w.log.Info("Restarting wallet to perform rescan...")
	w.btcw.Start()
	if err := w.btcw.Synchronize(); err != nil {
		return fmt.Errorf("native: restarting chain backend for rescan: %w", err)
	}
	return nil
}

// forceRescan drops the wallet's transaction history and resets its synced-to
// height to nil, so the next synchronization recovers from the seed birthday.
// The wallet must be stopped.
func (w *NativeWallet) forceRescan() error {
	wdb := w.btcw.Database()
	if err := wallet.DropTransactionHistory(wdb, false); err != nil {
		return fmt.Errorf("dropping transaction history: %w", err)
	}
	return walletdb.Update(wdb, func(dbtx walletdb.ReadWriteTx) error {
		ns := dbtx.ReadWriteBucket(wAddrMgrBkt)
		return w.btcw.Manager.SetSyncedTo(ns, nil)
	})
}

// NewNativeWallet constructs a NativeWallet for the chain and backend described
// by cc, without opening or starting anything. Shared by the btc and ltc asset
// packages for both the electrum and SPV wallet types.
func NewNativeWallet(cc ChainConfig, cfg *asset.WalletConfig, log util.Logger) *NativeWallet {
	recoveryWindow := cc.RecoveryWindow
	if s := cfg.Settings["recoverywindow"]; s != "" {
		if n, err := strconv.ParseUint(s, 10, 32); err == nil {
			recoveryWindow = uint32(n)
		} else {
			log.Errorf("native: ignoring invalid recoverywindow setting %q: %v", s, err)
		}
	}
	var feeFetcher *feeratefetcher.Fetcher
	if len(cc.FeeRateSources) > 0 {
		feeFetcher = feeratefetcher.New(cc.FeeRateSources, maxFeeRate(cc.Info), log.SubLogger("FEE"))
	}
	var watchDepths [2]int32
	for i, key := range []string{"externalquietdepth", "sweepinterval"} {
		if s := cfg.Settings[key]; s != "" {
			if n, err := strconv.ParseInt(s, 10, 32); err == nil {
				watchDepths[i] = int32(n)
			} else {
				log.Errorf("native: ignoring invalid %s setting %q: %v", key, s, err)
			}
		}
	}
	return &NativeWallet{
		cfg:            cc,
		log:            log,
		dir:            filepath.Join(cfg.DataDir, cc.ChainParams.Name),
		chainParams:    cc.ChainParams,
		netParams:      cc.NetParams,
		emit:           cfg.Emit,
		peersChange:    cfg.PeersChange,
		torProxy:       cfg.TorProxy,
		networkID:      cc.Info.Network.ID,
		assetID:        cc.Info.Network.NativeAssetID,
		feeFetcher:     feeFetcher,
		recoveryWindow: recoveryWindow,
		watchDepths:    watchDepths,
		txdb:           cfg.NetworkTxDB,
		pendingTxs:     make(map[chainhash.Hash]txdb.WalletTransaction),
		histWake:       make(chan struct{}, 1),
	}
}

// openElectrumWallet constructs a BTC NativeWallet. Called by NewWallet for
// walletTypeElectrum.
func openElectrumWallet(cfg *asset.WalletConfig, chainParams *chaincfg.Params, log util.Logger) *NativeWallet {
	return NewNativeWallet(btcElectrumChainConfig(chainParams), cfg, log)
}

// openSPVWallet constructs a NativeWallet driven by the neutrino
// (BIP-157/158) backend. Called by NewWallet for walletTypeSPV.
func openSPVWallet(cfg *asset.WalletConfig, chainParams *chaincfg.Params, log util.Logger) *NativeWallet {
	return NewNativeWallet(btcSPVChainConfig(chainParams), cfg, log)
}

// Info returns the WalletInfo for the wallet's chain.
func (w *NativeWallet) Info() *asset.WalletInfo {
	return w.cfg.Info
}

// InnerWallet returns the underlying wallet, which is nil until Connect opens
// it. It is for a chain's wrapper to reach what the shared wallet does not
// expose.
func (w *NativeWallet) InnerWallet() *wallet.Wallet {
	return w.btcw
}

// Unlock unlocks the underlying wallet for spending. A nil lock channel keeps
// it unlocked until Lock is called explicitly. Satisfies asset.Authenticator.
func (w *NativeWallet) Unlock(pw []byte) error {
	if w.btcw == nil {
		return errors.New("native: wallet not connected")
	}
	return w.btcw.Unlock(pw, nil)
}

// Lock locks the underlying wallet. Satisfies asset.Authenticator.
func (w *NativeWallet) Lock() error {
	if w.btcw == nil {
		return errors.New("native: wallet not connected")
	}
	w.btcw.Lock()
	return nil
}

// Locked reports whether the underlying wallet is locked. Satisfies
// asset.Authenticator.
func (w *NativeWallet) Locked() bool {
	return w.btcw == nil || w.btcw.Locked()
}

// Connect opens the btcwallet database, wires the chain backend (which is built
// and started inside wallet.Wallet via Synchronize), and launches background
// goroutines for tx-history sync and peer monitoring. Satisfies util.Connector.
func (w *NativeWallet) Connect(ctx context.Context) (*sync.WaitGroup, error) {
	w.ctx.Store(ctx)

	// The wallet is opened and replaced under lifeMtx, so a Rescan from an
	// earlier connection cannot restart it underneath (see withHistoryReset).
	w.lifeMtx.Lock()
	defer w.lifeMtx.Unlock()

	// recoveryWindow drives on-open address recovery, and the two backends use
	// it differently. Recovery only runs when the window is > 0 (syncWithChain).
	// For neutrino it gates the block-walk that scans compact filters for the
	// wallet's addresses (default neutrinoRecoveryWindow). For electrum it
	// drives the AddressProber path (per-address GetHistory probing, not an
	// O(chain length) block walk; default ElectrumRecoveryWindow): a fresh-seed
	// restore's empty pool gets a branch-wide discovery scan, while an ordinary
	// reconnect probes only the window beyond each branch's pool top. The
	// "recoverywindow" setting overrides either default ("0" disables).
	loaderOpts := []wallet.LoaderOption{
		wallet.WithBackendKind(w.cfg.BackendKind),
		wallet.WithTorProxy(w.torProxy),
	}
	// Undocumented test knobs: shrink the watch policy's depths so harness
	// tests can exercise the cold-address lifecycle in a few blocks.
	if w.watchDepths[0] > 0 || w.watchDepths[1] > 0 {
		loaderOpts = append(loaderOpts,
			wallet.WithWatchDepths(w.watchDepths[0], w.watchDepths[1]))
	}
	w.loader = wallet.NewLoader(
		w.netParams, w.dir, true, dbTimeout, w.recoveryWindow,
		loaderOpts...,
	)
	exists, err := w.loader.WalletExists()
	if err != nil {
		return nil, fmt.Errorf("native: error checking wallet existence: %w", err)
	}
	if !exists {
		return nil, errors.New("native: wallet not found")
	}

	btcw, err := w.loader.OpenExistingWallet([]byte(wallet.InsecurePubPassphrase))
	if err != nil {
		return nil, fmt.Errorf("native: couldn't open wallet: %w", err)
	}
	w.btcw = btcw
	if w.cfg.OnOpen != nil {
		w.cfg.OnOpen(btcw)
	}

	errCloser := util.NewErrorCloser()
	defer errCloser.Done(w.log)
	errCloser.Add(w.loader.UnloadWallet)

	// Each connection starts its history from a full scan, before the chain
	// sync can record anything for it.
	w.resetHistoryForConnect()

	// Synchronize builds the chain backend (if not built), starts it, and wires
	// it as the wallet's chain client. The wallet owns the backend lifecycle.
	w.log.Info("Synchronizing wallet with the chain backend...")
	if err = w.btcw.Synchronize(); err != nil {
		return nil, fmt.Errorf("native: synchronize: %w", err)
	}
	errCloser.Add(func() error {
		w.btcw.Shutdown()
		return nil
	})

	// Restore unconfirmed transactions from previous sessions.
	if w.txdb != nil {
		pendingTxs, err := w.txdb.GetPendingTxs()
		if err != nil {
			return nil, fmt.Errorf("native: loading pending txs: %w", err)
		}
		w.pendingMtx.Lock()
		for _, tx := range pendingTxs {
			h, err := chainhash.NewHashFromStr(tx.ID)
			if err != nil {
				w.log.Errorf("Invalid txid %q in pending txs: %v", tx.ID, err)
				continue
			}
			w.pendingTxs[*h] = *tx
		}
		w.pendingMtx.Unlock()
	}

	errCloser.Success()

	conn := &walletConn{ctx: ctx}
	w.conn = conn
	loader := w.loader

	var wg sync.WaitGroup

	// hist holds every goroutine that reads the wallet's database for history
	// or pending-transaction work. All of them are added before the teardown
	// goroutine below can wait on hist; blockLoop adds the passes it spawns
	// while it is itself a member, so hist never gains a member after its
	// count has reached zero.
	hist := new(sync.WaitGroup)

	// Block-notification goroutine — watches the wallet's NtfnServer and
	// triggers tx-history syncs on each new block.
	hist.Add(1)
	go func() {
		defer hist.Done()
		w.blockLoop(ctx, hist)
	}()

	// Pending-tx reconciliation goroutine.
	hist.Add(1)
	go func() {
		defer hist.Done()
		w.pendingTxLoop(ctx)
	}()

	// History watcher: runs the passes that are owed, starting with this
	// connection's first, full one once the chain sync completes.
	if w.txdb != nil {
		hist.Add(1)
		go func() {
			defer hist.Done()
			w.historyWatcher(ctx)
		}()
	}

	// Peer monitoring goroutine.
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.peerLoop(ctx)
	}()

	// Tie wallet and backend teardown to the Connect context. The history
	// workers are joined first, so none reads the database after it closes.
	// Then unload the wallet (it stops btcwallet and closes its db), then fully
	// shut down the backend — mirroring the previous SPV wallet's Stop.
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.shutdownAfter(conn, hist, func() {
			if err := loader.UnloadWallet(); err != nil {
				w.log.Errorf("native: error unloading wallet on shutdown: %v", err)
			}
			btcw.Shutdown()
			btcw.WaitForShutdown()
		})
	}()

	return &wg, nil
}

// shutdownAfter waits for conn's context to end and for every member of hist
// to return, then ends the connection and runs unload under lifeMtx, so a
// Rescan's restart never overlaps the unload.
func (w *NativeWallet) shutdownAfter(conn *walletConn, hist *sync.WaitGroup, unload func()) {
	<-conn.ctx.Done()
	hist.Wait()
	w.lifeMtx.Lock()
	defer w.lifeMtx.Unlock()
	if w.conn == conn {
		w.conn = nil
	}
	unload()
}

// resetHistoryForConnect zeroes the history cursor and the scan floor and
// owes a pass, so the first pass of a connection is a full scan. That scan
// announces rows new to the transaction database unless no scan has completed
// since the wallet was constructed or last rescanned (histAnnounce). The
// previous connection's history workers have all returned by now: Disconnect
// waits for the WaitGroup Connect returned, which waits for them (see
// shutdownAfter). Connect calls it under lifeMtx.
func (w *NativeWallet) resetHistoryForConnect() {
	w.histMtx.Lock()
	defer w.histMtx.Unlock()
	w.receiveTxLastQuery.Store(0)
	w.scanFloor.Store(0)
	w.markOwed()
}

// Balance returns the wallet's available, immature, and locked balances.
func (w *NativeWallet) Balance() (*asset.Balance, error) {
	if w.btcw == nil {
		return nil, errors.New("native: wallet not connected")
	}
	// minconf 0: an unconfirmed (0-conf) output is spendable immediately — a
	// standard mempool tx is usable right away — so it counts toward Available.
	// Send() uses the same minconf for coin selection so what we report as
	// available is exactly what we can actually spend.
	bals, err := w.btcw.CalculateAccountBalances(0, 0)
	if err != nil {
		return nil, fmt.Errorf("native: balance error: %w", err)
	}
	// Leased outputs are set aside, so they are in neither Spendable nor the
	// totals above: they are locked.
	var leased btcutil.Amount
	if w.cfg.Leases {
		leased, err = w.btcw.LeasedBalance()
		if err != nil {
			return nil, fmt.Errorf("native: leased balance error: %w", err)
		}
	}
	bal := &asset.Balance{
		Available: uint64(bals.Spendable),
		Immature:  uint64(bals.ImmatureReward),
		Locked:    uint64(leased),
		Other:     make(map[asset.BalanceCategory]asset.CustomBalance),
	}
	if w.cfg.AdjustBalance != nil {
		w.cfg.AdjustBalance(bal)
	}
	return bal, nil
}

// DepositAddress returns the next unused external address.
func (w *NativeWallet) DepositAddress() (string, error) {
	if w.btcw == nil {
		return "", errors.New("native: wallet not connected")
	}
	scope := w.btcw.PrimaryScope()
	addr, err := w.btcw.NewAddress(0, scope)
	if err != nil {
		return "", fmt.Errorf("native: new address: %w", err)
	}
	return addr.EncodeAddress(), nil
}

// OwnsDepositAddress returns true if the address belongs to this wallet.
func (w *NativeWallet) OwnsDepositAddress(address string) (bool, error) {
	if w.btcw == nil {
		return false, errors.New("native: wallet not connected")
	}
	addr, err := btcutil.DecodeAddress(address, w.chainParams)
	if err != nil {
		return false, nil
	}
	return w.btcw.HaveAddress(addr)
}

// ValidateAddress reports whether address is a valid Bitcoin address for the
// active network.
func (w *NativeWallet) ValidateAddress(address string) bool {
	_, err := btcutil.DecodeAddress(address, w.chainParams)
	return err == nil
}

// Send sends exactly value satoshis to address, paying feeRate sat/byte.
// Coin selection is handled by wallet.SendOutputs internally.
func (w *NativeWallet) Send(address string, value, feeRate uint64) (asset.Coin, error) {
	if w.btcw == nil {
		return nil, errors.New("native: wallet not connected")
	}
	// The caller-approved rate is used exactly as given (no fallback), so a
	// zero rate is a hard error rather than a zero-fee transaction.
	if feeRate == 0 {
		return nil, errors.New("native: no fee rate specified")
	}

	addr, err := btcutil.DecodeAddress(address, w.chainParams)
	if err != nil {
		return nil, fmt.Errorf("native: invalid address %q: %w", address, err)
	}
	pkScript, err := txscript.PayToAddrScript(addr)
	if err != nil {
		return nil, fmt.Errorf("native: pay-to-addr script: %w", err)
	}

	txOut := wire.NewTxOut(int64(value), pkScript)
	scope := w.btcw.PrimaryScope()
	satPerKB := btcutil.Amount(feeRate * 1000)

	msgTx, err := w.btcw.SendOutputs(
		[]*wire.TxOut{txOut},
		&scope,
		0,        // account
		0,        // minconf: spend unconfirmed (0-conf) outputs too, matching Balance
		satPerKB, // fee rate as sat/kB
		wallet.CoinSelectionLargest,
		"",
	)
	if err != nil {
		return nil, fmt.Errorf("native: SendOutputs: %w", err)
	}

	txHash := msgTx.TxHash()
	addrCopy := address

	// SendOutputs builds the payment and change outputs in no guaranteed order,
	// so locate the payment output by its script and value rather than assuming
	// index 0 — otherwise the returned coin can point at the change output.
	vout := uint32(0)
	for i, out := range msgTx.TxOut {
		if out.Value == int64(value) && bytes.Equal(out.PkScript, pkScript) {
			vout = uint32(i)
			break
		}
	}

	// Record in tx history. Fee will be updated by the next syncTxHistory pass.
	wt := &txdb.WalletTransaction{
		NetworkID: w.networkID,
		AssetID:   w.assetID,
		Type:      txdb.Send,
		ID:        txHash.String(),
		Amount:    value,
		Fees:      0,
		Recipient: &addrCopy,
		Timestamp: uint64(time.Now().Unix()),
		Confirms:  &txdb.Confirms{Target: confTxFinality},
	}
	w.storePendingTx(&txHash, wt)

	return &electrumCoin{
		txHash: txHash,
		vout:   vout,
		value:  value,
	}, nil
}

// StandardSendFee returns the fee for a standard send (1-in 2-out), sized for
// the wallet's address type: legacy P2PKH for non-segwit chains (Dash), native
// segwit P2WPKH otherwise (BTC/LTC).
func (w *NativeWallet) StandardSendFee(feeRate uint64) uint64 {
	var sz uint64
	if w.netParams.KeyPurposes[0] == 44 {
		// legacy: 1 P2PKH input + 2 P2PKH outputs
		sz = uint64(MinimumTxOverhead) + uint64(RedeemP2PKHInputSize) + P2PKHOutputSize*2
	} else {
		// segwit: 1 P2WPKH input + 2 P2WPKH outputs
		inputSize := uint64(RedeemP2WPKHInputSize) + uint64((RedeemP2PKSigScriptSize+2+3)/4)
		sz = uint64(MinimumTxOverhead) + inputSize + P2WPKHOutputSize*2
	}
	return feeRate * sz
}

// FeeRate satisfies asset.Wallet, returning a fee-rate estimate in sats/vByte.
// The lean native wallet has no local estimatesmartfee RPC, so it composites the
// configured external sources first, then falls back to an electrum server
// estimate via the underlying wallet. It returns zero only when neither can
// provide a rate, in which case fee-dependent operations like sends error
// rather than proceed at a made-up rate.
func (w *NativeWallet) FeeRate() uint64 {
	ctx, _ := w.ctx.Load().(context.Context)
	if ctx == nil {
		return 0 // not connected
	}
	if w.feeFetcher != nil {
		if r := w.feeFetcher.Rate(ctx); r != 0 {
			return r
		}
	}
	// Fall back to an electrum fee estimate from the wallet's configured servers,
	// available regardless of the chain backend (including neutrino). It is an
	// estimatesmartfee-derived value of variable quality, so it is used only when
	// the external sources above yield nothing. Like a source's rate, an
	// estimate above the asset's MaxFeeRate is not used.
	if w.btcw != nil {
		if r, err := w.btcw.FeeRate(ctx); err == nil {
			if limit := maxFeeRate(w.cfg.Info); limit > 0 && r > limit {
				w.log.Errorf("native: electrum fee estimate %d is above the maximum of %d", r, limit)
				return 0
			}
			return r
		}
	}
	return 0
}

// maxFeeRate returns the asset's MaxFeeRate, or zero for no limit.
func maxFeeRate(info *asset.WalletInfo) uint64 {
	if info == nil {
		return 0
	}
	return info.MaxFeeRate
}

var _ asset.TxFeeEstimator = (*NativeWallet)(nil)

// EstimateSendTxFee estimates the network fee, in atoms, for sending value to
// address at feeRate (atoms/byte). It satisfies asset.TxFeeEstimator. The
// estimate runs the same coin-selection and tx-construction path Send uses, but
// without signing or broadcasting, so it matches what a subsequent Send at this
// rate would pay. The caller supplies the rate (core sources it from FeeRate),
// and the estimate prices at exactly that rate — a zero rate is an error, never
// a cue to substitute a different rate than the one the caller will report and
// validate against. With subtract or maxWithdraw the fee comes out of value
// rather than on top of it; maxWithdraw additionally means value is the whole
// balance, so the estimate is for the changeless transaction that spends every
// eligible output.
func (w *NativeWallet) EstimateSendTxFee(address string, value, feeRate uint64, subtract, maxWithdraw bool) (fee uint64, isValidAddress bool, err error) {
	if w.btcw == nil {
		return 0, false, errors.New("native: wallet not connected")
	}
	if value == 0 {
		return 0, false, errors.New("native: cannot estimate fee for zero value")
	}
	if feeRate == 0 {
		return 0, false, errors.New("native: no fee rate specified")
	}

	// A dummy P2WPKH script keeps the size estimate realistic while the user is
	// still typing an incomplete address.
	pkScript := append([]byte{txscript.OP_0, txscript.OP_DATA_20}, make([]byte, 20)...)
	if addr, decErr := btcutil.DecodeAddress(address, w.chainParams); decErr == nil {
		if s, scriptErr := txscript.PayToAddrScript(addr); scriptErr == nil {
			pkScript = s
			isValidAddress = true
		}
	}

	txOut := wire.NewTxOut(int64(value), pkScript)
	scope := w.btcw.PrimaryScope()
	satPerKB := btcutil.Amount(feeRate * 1000)

	sendAllFee := func() (uint64, error) {
		f, err := w.btcw.EstimateSendAllFee(&scope, 0, 0, satPerKB, []*wire.TxOut{txOut})
		if err != nil {
			return 0, fmt.Errorf("native: fee estimation: %w", err)
		}
		if uint64(f) >= value {
			return 0, fmt.Errorf("native: fee %d consumes the send value %d", f, value)
		}
		return uint64(f), nil
	}

	// A max withdraw sends the whole balance minus the fee: every eligible
	// output is consumed and there is no change.
	if maxWithdraw {
		fee, err = sendAllFee()
		return fee, isValidAddress, err
	}

	// CreateSimpleTx's final argument builds the transaction without signing it
	// and rolls back the wallet db, so this is safe to call on a locked wallet
	// (e.g. while the send form is being filled in).
	authoredTx, err := w.btcw.CreateSimpleTx(&scope, 0, []*wire.TxOut{txOut}, 0, satPerKB, wallet.CoinSelectionLargest, true)
	if err != nil {
		// A subtract send takes the fee out of value, so it needs inputs
		// covering only value, not value + fee. When value is at or near the
		// whole balance, the regular funding attempt above comes up one fee
		// short — that send is the changeless spend-all shape, so estimate it
		// as such. For any other subtract value the regular estimate below is
		// the right one: the transaction differs only in the output being
		// reduced by the fee, which doesn't change its size.
		var insufficient txauthor.InputSourceError
		if subtract && errors.As(err, &insufficient) {
			fee, err = sendAllFee()
			return fee, isValidAddress, err
		}
		return 0, isValidAddress, fmt.Errorf("native: fee estimation: %w", err)
	}

	var out uint64
	for _, o := range authoredTx.Tx.TxOut {
		out += uint64(o.Value)
	}
	return uint64(authoredTx.TotalInput) - out, isValidAddress, nil
}

// SyncStatus returns the wallet's sync state. Synced means the chain is
// processed up to the backend's tip after this connection's recovery and
// rescan (chainState.synced), and the connection's first history scan has
// completed, so the transaction history holds what that sync recorded. A
// wallet with no transaction database runs no history scan and is synced with
// the chain.
func (w *NativeWallet) SyncStatus() (*asset.SyncStatus, error) {
	// localTip is our synced header tip; targetTip is the height the backend is
	// syncing toward (the electrum server's reported best, the neutrino sync
	// target). targetTip is always >= localTip, so progress climbs from near-0%
	// to 100% as headers download rather than pinning at ~100%.
	st, ok := w.readChainState()
	if !ok || st.localTip < 0 {
		return &asset.SyncStatus{}, nil
	}

	targetHeight := st.targetTip
	if targetHeight <= 0 {
		targetHeight = st.localTip
	}

	historySynced := w.txdb == nil || w.receiveTxLastQuery.Load() != 0
	return &asset.SyncStatus{
		Synced:       st.synced() && historySynced,
		TargetHeight: uint64(targetHeight),
		Blocks:       uint64(st.syncedTo),
	}, nil
}

// readChainState reads the chain state the history gate and SyncStatus use.
// ok is false while the wallet is not open.
func (w *NativeWallet) readChainState() (st chainState, ok bool) {
	if w.chainStateFn != nil {
		return w.chainStateFn()
	}
	if w.btcw == nil {
		return chainState{}, false
	}
	localTip, targetTip, backendSynced := w.btcw.SyncHeight()
	return chainState{
		localTip:      localTip,
		targetTip:     targetTip,
		backendSynced: backendSynced,
		rescanDone:    w.btcw.ChainSynced(),
		syncedTo:      w.btcw.Manager.SyncedTo().Height,
	}, true
}

// readGateState reads the chain state for the history gate. Until the
// wallet's ChainSynced latch is set the gate is shut whatever the heights, so
// it checks the latch first and skips the backend's height and peer queries
// while it is clear, as it is through a long first sync.
func (w *NativeWallet) readGateState() (st chainState, ok bool) {
	if w.chainStateFn == nil && w.btcw != nil && !w.btcw.ChainSynced() {
		return chainState{}, true
	}
	return w.readChainState()
}

// chainSynced reports whether the history gate is open: see chainState.synced.
func (w *NativeWallet) chainSynced() bool {
	st, ok := w.readGateState()
	return ok && st.synced()
}

// TxHistory returns paginated transaction history from the local txdb.
func (w *NativeWallet) TxHistory(req *txdb.TxHistoryRequest) (*txdb.TxHistoryResponse, error) {
	if w.txdb == nil {
		return nil, errors.New("native: tx database not initialized")
	}
	return w.txdb.GetTxs(req)
}

// WalletTransaction looks up a single transaction. If it is confirmed it is
// served from the local txdb; otherwise the chain client is queried.
func (w *NativeWallet) WalletTransaction(ctx context.Context, txID string) (*txdb.WalletTransaction, error) {
	// Accept either a plain txid or a hex-encoded coin ID.
	coinID, err := hex.DecodeString(txID)
	if err == nil {
		txHash, _, err2 := decodeCoinID(coinID)
		if err2 == nil {
			txID = txHash.String()
		}
	}

	if w.txdb != nil {
		tx, err := w.txdb.GetTx(txID)
		if err == nil && tx != nil && tx.Confirmed {
			return tx, nil
		}
	}
	if w.btcw == nil {
		return nil, errors.New("native: wallet not connected")
	}

	// Fall through to wallet database lookup.
	txHash, err := chainhash.NewHashFromStr(txID)
	if err != nil {
		return nil, fmt.Errorf("native: invalid txid %q: %w", txID, err)
	}
	details, err := wallet.UnstableAPI(w.btcw).TxDetails(txHash)
	if err != nil {
		return nil, fmt.Errorf("native: TxDetails: %w", err)
	}
	if details == nil {
		return nil, asset.CoinNotFoundError
	}

	wt := &txdb.WalletTransaction{
		NetworkID:   w.networkID,
		AssetID:     w.assetID,
		Type:        txdb.Unknown,
		ID:          txID,
		BlockNumber: blockNumberFromHeight(details.Block.Height),
		Confirmed:   details.Block.Height > 0,
	}
	return wt, nil
}

// PendingTransactions returns unconfirmed transactions tracked by this wallet.
func (w *NativeWallet) PendingTransactions(_ context.Context) []*txdb.WalletTransaction {
	w.pendingMtx.RLock()
	defer w.pendingMtx.RUnlock()
	txs := make([]*txdb.WalletTransaction, 0, len(w.pendingTxs))
	for _, tx := range w.pendingTxs {
		if tx.Confirmed {
			continue
		}
		cp := tx
		txs = append(txs, &cp)
	}
	return txs
}

// blockNumberFromHeight converts a wtxmgr block height to the txdb BlockNumber
// representation. wtxmgr uses -1 as the "unmined" sentinel, so a naive
// uint64(details.Block.Height) becomes ~1.8e19 for any unmined tx; persisting
// that as the tx's block height corrupts history sorting/grouping. Any
// non-positive height (unmined, or the genesis sentinel) maps to 0, matching the
// "Height > 0" convention used to decide Confirmed elsewhere.
func blockNumberFromHeight(h int32) uint64 {
	if h <= 0 {
		return 0
	}
	return uint64(h)
}

// btcToSats converts a BTC-denominated float (as returned by btcjson results)
// to satoshis, rounding to the nearest satoshi. A raw uint64(v*1e8) truncates
// (e.g. 0.29 → 28999999 instead of 29000000) because the product is not exactly
// representable; btcutil.NewAmount rounds. Negative/NaN inputs map to 0.
func btcToSats(v float64) uint64 {
	amt, err := btcutil.NewAmount(v)
	if err != nil || amt < 0 {
		return 0
	}
	return uint64(amt)
}

// storePendingTx records a sent transaction in the txdb and the in-memory
// pending map.
func (w *NativeWallet) storePendingTx(txHash *chainhash.Hash, wt *txdb.WalletTransaction) {
	if w.txdb == nil {
		return
	}
	w.pendingMtx.Lock()
	w.pendingTxs[*txHash] = *wt
	w.pendingMtx.Unlock()
	if err := w.txdb.StoreTx(wt); err != nil {
		w.log.Errorf("native: storePendingTx %s: %v", txHash, err)
	}
	w.emit.TransactionNote(wt, true)
}

// blockLoop watches the wallet's NtfnServer for transaction and block events,
// relays them to core, and triggers tx-history syncs.
//
// btcwallet's wtxmgr learns about received funds (via the chain backend's
// address watching — electrum scripthash subscriptions or neutrino filter scans)
// and confirmations (via block connects) on its own, but nothing reaches core
// unless we emit it here. TipChange drives core's per-block balance
// re-poll and updates the displayed sync height; BalanceChange surfaces balance
// movement that isn't tied to a new block (e.g. an outgoing send that spends
// inputs while still unconfirmed). Without these, a balance change the wallet
// already sees never propagates to the UI, even on a manual refresh — core only
// re-reads its cached balance, which these notifications are what update.
//
// hist is the connection's group of history workers, of which blockLoop is a
// member; each pass it spawns joins it, so the wallet is not unloaded under a
// running pass.
func (w *NativeWallet) blockLoop(ctx context.Context, hist *sync.WaitGroup) {
	cl := w.btcw.NtfnServer.TransactionNotifications()
	defer cl.Done()
	spawn := func(f func()) {
		hist.Add(1)
		go func() {
			defer hist.Done()
			f()
		}()
	}
	for {
		select {
		case note := <-cl.C:
			// CRITICAL: NtfnServer delivers on an UNBUFFERED channel and
			// broadcasts with a blocking send while holding its lock and a live
			// db transaction (see notifyUnminedTransaction / notifyAttachedBlock
			// in utxowallet/wallet/notifications.go). This loop must receive and
			// move on without blocking. Blocking here back-pressures btcwallet's
			// notification dispatch, which stops it draining the chain client,
			// which stalls delivery of new transactions and blocks — i.e.
			// delayed or missing tx detection. So all real work (balance reads,
			// tx-history scans) runs in goroutines; emit calls are themselves
			// non-blocking (they drop on a full channel).
			switch {
			case len(note.AttachedBlocks) > 0:
				last := note.AttachedBlocks[len(note.AttachedBlocks)-1]
				// The batch can carry transactions in blocks well below the
				// scan cursor (see scanFloor); arm the floor with the lowest
				// tx-bearing height so the next scan reaches them.
				for i := range note.AttachedBlocks {
					blk := &note.AttachedBlocks[i]
					if len(blk.Transactions) > 0 && blk.Height > 0 {
						w.armScanFloor(uint64(blk.Height))
					}
				}
				// New block(s): advance the tip so core re-polls the balance
				// and updates the sync height, then refresh tx history.
				w.emit.TipChange(uint64(last.Height))
				if w.cfg.OnTip != nil {
					w.cfg.OnTip(last.Height)
				}
				spawn(func() { w.syncTxHistory(ctx) })
			case len(note.UnminedTransactions) > 0:
				// A new unconfirmed tx: an incoming receive still in the
				// mempool, or an outgoing send. Surface it and push the balance.
				spawn(func() { w.handleUnminedTxChange(ctx) })
			}
		case <-ctx.Done():
			return
		}
	}
}

// LeaseOutput leases the output for duration, which sets it aside from the
// spendable balance, and pushes the balance now and again when the lease ends,
// as the wallet has no notification for either. It is for a wallet whose
// ChainConfig has Leases set.
func (w *NativeWallet) LeaseOutput(id wtxmgr.LockID, op wire.OutPoint, duration time.Duration) (time.Time, error) {
	if w.btcw == nil {
		return time.Time{}, errors.New("native: wallet not connected")
	}
	expiry, err := w.btcw.LeaseOutput(id, op, duration)
	if err != nil {
		return time.Time{}, err
	}
	w.PushBalance()
	time.AfterFunc(time.Until(expiry)+time.Second, func() {
		if ctx, _ := w.ctx.Load().(context.Context); ctx != nil && ctx.Err() == nil {
			w.PushBalance()
		}
	})
	return expiry, nil
}

// PushBalance reads the balance and emits it, for a change the wallet's own
// notifications do not carry.
func (w *NativeWallet) PushBalance() {
	bal, err := w.Balance()
	if err != nil {
		w.log.Errorf("native: balance: %v", err)
		return
	}
	w.emit.BalanceChange(bal)
}

// handleUnminedTxChange records newly-seen unconfirmed transactions and pushes
// an updated balance. It records and emits the unconfirmed tx so it surfaces in
// the UI immediately instead of waiting for a block: scanNewTransactions'
// ListSinceBlock includes mempool txs (end height -1) and recordBtcjsonTx skips
// any already recorded, so an outgoing send that storePendingTx already emitted
// is not duplicated while an incoming receive (which has no other emit path
// until mined) now surfaces. The balance push lets an outgoing spend reflect
// before it confirms.
//
// This MUST run off blockLoop (see the comment there): it does blocking db work
// and the NtfnServer channel that drives blockLoop is unbuffered.
func (w *NativeWallet) handleUnminedTxChange(ctx context.Context) {
	w.syncTxHistory(ctx)
	if bal, err := w.Balance(); err != nil {
		w.log.Errorf("native: balance after unmined tx change: %v", err)
	} else {
		w.emit.BalanceChange(bal)
	}
}

// pendingTxLoop periodically reconciles unconfirmed transactions while any are
// tracked, flipping them to confirmed (and emitting the updated TransactionNote)
// as they reach finality. btcwallet learns of a confirmation from the chain
// backend but coalesces the resulting notification and only flushes it on a
// subsequent block connect, which on mainnet can be ~10 minutes away; polling
// here surfaces the confirmed status within the interval instead. Spendable
// balance does not depend on this — 0-conf outputs already count as available
// (see Balance) — so this is purely about timely confirmation status. The loop
// is idle when there are no pending txs.
// pendingTxLoopInterval is a var, not a const, so tests can shorten it and
// observe a tick without a multi-second real-time wait.
var pendingTxLoopInterval = 5 * time.Second

func (w *NativeWallet) pendingTxLoop(ctx context.Context) {
	ticker := time.NewTicker(pendingTxLoopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.pendingMtx.RLock()
			n := len(w.pendingTxs)
			w.pendingMtx.RUnlock()
			if n == 0 {
				continue
			}
			w.updatePendingTransactions(ctx, uint64(w.btcw.Manager.SyncedTo().Height))
		}
	}
}

// peerLoop periodically checks network connectivity and calls peersChange.
func (w *NativeWallet) peerLoop(ctx context.Context) {
	const interval = 5 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastCount uint32
	check := func() {
		if w.btcw == nil {
			return
		}
		var count uint32
		if w.btcw.Connected() {
			count = 1
		}
		if count != lastCount {
			lastCount = count
			w.peersChange(count, nil)
		}
	}

	for {
		check()
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// syncTxHistory scans for new wallet transactions since the last query and
// updates pending transactions.
//
// A request that arrives while a pass is running is not dropped: the running
// pass goes again before it returns (see rerunGuard). Receives delivered
// together, such as several in one electrum status diff, each trigger a
// request within milliseconds, and a pass that took its ListSinceBlock
// snapshot before the later ones were stored would otherwise leave them
// unrecorded until the next block. Each scan covers the scan floor it claims,
// and the next scan reaches any height armed after that claim, whatever its
// value, provided it runs and its read succeeds (see takeScanFloor). Callers
// share the wallet's connection context, under which a rerun runs.
//
// Each pass, rerun or not, is admitted (see histMtx), then checks the chain
// gate and takes the wallet's synced height from that check as its tip, so a
// pass never stores a mined row at or below the wallet's height as pending
// for want of a current tip. A pass the gate refuses, and a scan that does not
// complete, owe a pass to the history watcher (markOwed).
//
// It returns the outcome of the last pass it ran, or passNotRun when it ran
// none because a running pass took the request as a rerun.
func (w *NativeWallet) syncTxHistory(ctx context.Context) passOutcome {
	if w.txdb == nil || w.btcw == nil {
		return passNotRun
	}
	out := passNotRun
	w.txHistorySync.do(ctx, func(bool) {
		out = w.historyPass(ctx)
	})
	return out
}

// passOutcome is what became of a history pass.
type passOutcome int

const (
	// passNotRun: no scan ran. The request was queued behind a running
	// pass, admission was closed, or the chain gate refused it.
	passNotRun passOutcome = iota
	// passCompleted: the scan completed and stored its cursor.
	passCompleted
	// passReadFailed: the scan's read of the wallet's transactions failed.
	passReadFailed
	// passStopped: the scan stopped early, cancelled or overtaken by Rescan.
	passStopped
)

// historyPass runs one admitted pass of syncTxHistory.
func (w *NativeWallet) historyPass(ctx context.Context) passOutcome {
	gen, admitted := w.admitPass()
	if !admitted {
		// Rescan has admission closed; reopening it owes a pass.
		return passNotRun
	}
	defer w.histPasses.Done()
	st, ok := w.readGateState()
	if !ok || !st.synced() {
		w.markOwed()
		return passNotRun
	}
	tip := uint64(st.syncedTo)
	out := w.scanNewTransactions(ctx, tip, gen)
	if w.passCurrent(gen) {
		w.updatePendingTransactions(ctx, tip)
	}
	return out
}

// admitPass registers a history pass in histPasses and returns the generation
// it runs under, or reports false while Rescan has admission closed. The
// admission test, the generation read and the registration happen under one
// lock, so Rescan's wait covers every pass admitted before it closed
// admission.
func (w *NativeWallet) admitPass() (gen uint64, admitted bool) {
	w.histMtx.Lock()
	defer w.histMtx.Unlock()
	if w.histClosed {
		return 0, false
	}
	w.histPasses.Add(1)
	return w.histGen, true
}

// passCurrent reports whether a pass admitted under gen may still write:
// admission is open and no Rescan has reset the history since.
func (w *NativeWallet) passCurrent(gen uint64) bool {
	w.histMtx.Lock()
	defer w.histMtx.Unlock()
	return !w.histClosed && w.histGen == gen
}

// markOwed records that a history scan beginning after this call is owed, and
// wakes an idle watcher. The requested sequence only rises, so a mark made
// while an earlier one is unpaid is kept, not merged into it.
func (w *NativeWallet) markOwed() {
	want := w.scanStarts.Load() + 1
	for {
		cur := w.histRequested.Load()
		if cur >= want || w.histRequested.CompareAndSwap(cur, want) {
			break
		}
	}
	w.wakeWatcher()
}

// wakeWatcher wakes the history watcher without blocking.
func (w *NativeWallet) wakeWatcher() {
	select {
	case w.histWake <- struct{}{}:
	default:
	}
}

// historyMark is the progress the history watcher compares to decide whether
// a wait has been overtaken: the completed scan sequence and the generation.
type historyMark struct {
	completed, gen uint64
}

func (w *NativeWallet) historyMark() historyMark {
	w.histMtx.Lock()
	defer w.histMtx.Unlock()
	return historyMark{w.histCompleted.Load(), w.histGen}
}

// historyOwed reports whether a history scan is owed: no current-generation
// scan that began after the latest mark has completed.
func (w *NativeWallet) historyOwed() bool {
	return w.histCompleted.Load() < w.histRequested.Load()
}

// historyPollInterval is how often the history watcher retries while a pass
// is owed but none could run: the gate is shut, admission is closed, or a
// running pass took the request as a rerun. It is also the first retry delay
// after a failed read. historyRetryMax caps the retry delay, which doubles with
// each failed read in a row. Variables so tests can shorten them.
var (
	historyPollInterval = 500 * time.Millisecond
	historyRetryMax     = 30 * time.Second
)

// historyWatcher runs the history passes that are owed: the first, full pass
// of a connection or after a Rescan, once the chain gate opens; a pass the
// gate refused, such as a block's request that arrived between the header and
// the block's processing; and a scan that failed. A refusal records the debt
// itself, so a gate that is shut for less than the poll interval still gets
// its pass. While nothing is owed the watcher sleeps until it is woken.
//
// While something is owed and no pass of its own can run, it retries every
// poll interval. Only a pass of its own whose read failed lengthens the
// delay, which doubles to historyRetryMax and returns to the poll interval
// once a scan completes. A wait ends early only when another scan completes
// or a Rescan starts a new generation; other wake-ups, such as a burst of
// refused requests or the debt a failing pass marks, leave the deadline in
// place.
func (w *NativeWallet) historyWatcher(ctx context.Context) {
	backoff := historyPollInterval
	var retryAt time.Time
	var mark historyMark
	for {
		if !w.historyOwed() {
			backoff, retryAt = historyPollInterval, time.Time{}
			select {
			case <-w.histWake:
			case <-ctx.Done():
				return
			}
			continue
		}
		if !retryAt.IsZero() {
			alive, overtaken := w.waitRetry(ctx, retryAt, mark)
			if !alive {
				return
			}
			retryAt = time.Time{}
			if overtaken {
				backoff = historyPollInterval
			}
			continue
		}
		// Progress since the last attempt resets the delay, even when the
		// wait that followed it ended on its timer before seeing it.
		if m := w.historyMark(); m != mark {
			backoff, mark = historyPollInterval, m
		}
		if !w.chainSynced() {
			retryAt = time.Now().Add(historyPollInterval)
			continue
		}
		out := w.syncTxHistory(ctx)
		if ctx.Err() != nil {
			return
		}
		switch {
		case !w.historyOwed():
			backoff = historyPollInterval
		case out == passReadFailed:
			retryAt = time.Now().Add(backoff)
			backoff = min(2*backoff, historyRetryMax)
		default:
			retryAt = time.Now().Add(historyPollInterval)
		}
	}
}

// waitRetry waits until the deadline. It returns early with overtaken true
// when a wake-up finds the history moved on from mark, and reports alive
// false if ctx ends.
func (w *NativeWallet) waitRetry(ctx context.Context, until time.Time, mark historyMark) (alive, overtaken bool) {
	t := time.NewTimer(time.Until(until))
	defer t.Stop()
	for {
		select {
		case <-t.C:
			return true, false
		case <-ctx.Done():
			return false, false
		case <-w.histWake:
			if w.historyMark() != mark {
				return true, true
			}
		}
	}
}

// rerunGuard runs one pass of a job at a time without losing a request made
// while a pass is running. Such a request is recorded for the running pass,
// which goes again before it releases the guard. Recording a request and
// releasing the guard happen under one lock, so every request is either seen
// by the running pass or finds the guard free and runs its own. Requests made
// during one pass share a single rerun.
type rerunGuard struct {
	mtx   sync.Mutex
	busy  bool
	rerun bool
}

// do runs pass if the guard is free, then again for each round of requests
// made while it ran; rerun is false only for the first pass. If a pass is
// already running, do records the request for it and returns. No pass starts
// if ctx is already done, and between passes do stops once it observes the
// cancellation; a cancellation that races that check can still be followed
// by one more pass. A pass that panics releases the guard as it unwinds.
func (g *rerunGuard) do(ctx context.Context, pass func(rerun bool)) {
	if ctx.Err() != nil {
		return
	}
	g.mtx.Lock()
	if g.busy {
		g.rerun = true
		g.mtx.Unlock()
		return
	}
	g.busy = true
	g.mtx.Unlock()
	// The fallback runs only when a pass panics. The normal release below
	// disarms it under the lock, so it cannot clear the state of an owner
	// that acquires the guard after that release.
	released := false
	defer func() {
		if released {
			return
		}
		g.mtx.Lock()
		g.busy, g.rerun = false, false
		g.mtx.Unlock()
	}()
	for rerun := false; ; rerun = true {
		pass(rerun)
		g.mtx.Lock()
		if !g.rerun || ctx.Err() != nil {
			g.busy, g.rerun = false, false
			released = true
			g.mtx.Unlock()
			return
		}
		g.rerun = false
		g.mtx.Unlock()
	}
}

// armScanFloor lowers the pending scan-floor override to h if it is below the
// currently armed value (0 = none armed). An h of 0 names no block and changes
// nothing. See the scanFloor field docs.
func (w *NativeWallet) armScanFloor(h uint64) {
	if h == 0 {
		return
	}
	for {
		cur := w.scanFloor.Load()
		if cur != 0 && cur <= h {
			return
		}
		if w.scanFloor.CompareAndSwap(cur, h) {
			return
		}
	}
}

// takeScanFloor claims the armed override (0 for none) for a scan that would
// otherwise start from lastQuery, leaving the register empty, and returns the
// height the scan should start from along with the claimed value. An override
// never raises the start height, and a never-scanned wallet (lastQuery 0)
// already scans from the beginning.
//
// The claim must come before the scan's snapshot. A transaction is stored
// before the notification that arms its height, so a height claimed here is
// stored by the time the snapshot is taken, and a height armed after the claim
// lands in the empty register for the next scan, whatever its value. A scan
// that does not complete puts the claimed value back with armScanFloor, which
// merges it with anything armed since by keeping the minimum.
func (w *NativeWallet) takeScanFloor(lastQuery uint64) (from, floor uint64) {
	floor = w.scanFloor.Swap(0)
	if floor != 0 && lastQuery != 0 && floor < lastQuery {
		return floor, floor
	}
	return lastQuery, floor
}

// scanNewTransactions queries the wallet for transactions since the last scan
// and records any unknown ones in the txdb.
//
// gen is the generation the pass was admitted under. The scan stores its
// cursor, sends the history note and publishes its start number as completed
// only if gen is still current and ctx is live, all under histMtx, so a scan
// overtaken by Rescan leaves no cursor, completion or history note behind;
// rows it stored and notes it sent before Rescan's reset remain. A scan that
// does not complete puts its claimed floor back and then owes a pass, so the
// retry scans the floor.
//
// Rows are recorded without a note each while histAnnounce is clear (see the
// field). The first scan of each connection sends the history note.
func (w *NativeWallet) scanNewTransactions(ctx context.Context, tip, gen uint64) passOutcome {
	const blockQueryBuffer = 3

	// The start number comes before the floor claim and the snapshot, so a
	// debt marked before this scan began is paid only by a scan whose
	// snapshot follows the mark.
	seq := w.scanStarts.Add(1)
	lastQuery, floor := w.takeScanFloor(w.receiveTxLastQuery.Load())
	// Every return before the cursor advance leaves the cursor where it was,
	// so the claimed floor goes back for the next scan. Dropping it would
	// leave blocks below the cursor that no scan reaches again.
	scanned := false
	defer func() {
		if !scanned {
			w.armScanFloor(floor)
			w.markOwed()
		}
	}()
	var fromHeight int32
	if lastQuery > blockQueryBuffer {
		fromHeight = int32(lastQuery - blockQueryBuffer)
	}

	syncHeight := w.btcw.Manager.SyncedTo().Height
	txs, err := w.btcw.ListSinceBlock(fromHeight, -1, syncHeight)
	if err != nil {
		w.log.Errorf("native: ListSinceBlock(%d): %v", fromHeight, err)
		return passReadFailed
	}

	w.histMtx.Lock()
	silent := !w.histAnnounce
	w.histMtx.Unlock()

	for i := range txs {
		if ctx.Err() != nil {
			return passStopped
		}
		w.recordBtcjsonTx(ctx, &txs[i], tip, silent)
	}

	w.histMtx.Lock()
	defer w.histMtx.Unlock()
	if w.histClosed || w.histGen != gen || ctx.Err() != nil {
		return passStopped
	}
	scanned = true
	w.receiveTxLastQuery.Store(tip)
	w.histAnnounce = true
	if seq > w.histCompleted.Load() {
		w.histCompleted.Store(seq)
	}
	if lastQuery == 0 {
		w.emit.TransactionHistorySyncedNote()
	}
	w.wakeWatcher()
	return passCompleted
}

// recordBtcjsonTx processes one btcjson.ListTransactionsResult and stores it in
// the txdb if not already present. When silent, it sends no transaction note.
func (w *NativeWallet) recordBtcjsonTx(_ context.Context, tx *btcjson.ListTransactionsResult, tip uint64, silent bool) {
	txHash, err := chainhash.NewHashFromStr(tx.TxID)
	if err != nil {
		w.log.Errorf("native: invalid txid %q: %v", tx.TxID, err)
		return
	}

	// Skip if already recorded — except to backfill the fee onto a send
	// stored at broadcast time: Send records with zero fee on the promise
	// that this pass supplies it, and skipping unconditionally would keep
	// that promise unmet forever.
	if existing, err := w.txdb.GetTx(txHash.String()); err == nil && existing != nil {
		if existing.Type == txdb.Send && existing.Fees == 0 && tx.Fee != nil && *tx.Fee < 0 {
			existing.Fees = btcToSats(-*tx.Fee)
			if err := w.txdb.StoreTx(existing); err != nil {
				w.log.Errorf("native: StoreTx fee backfill %s: %v", txHash, err)
				return
			}
			// The pending-confirmation tracker re-stores its own copy;
			// keep it fee-consistent so a later confirmation update
			// cannot clobber the backfill.
			w.pendingMtx.Lock()
			if p, ok := w.pendingTxs[*txHash]; ok {
				p.Fees = existing.Fees
				w.pendingTxs[*txHash] = p
			}
			w.pendingMtx.Unlock()
			if !silent {
				w.emit.TransactionNote(existing, false)
			}
		}
		return
	} else if err != nil && !errors.Is(err, asset.CoinNotFoundError) {
		w.log.Errorf("native: GetTx %s: %v", txHash, err)
		return
	}

	txType := txdb.Receive
	if tx.Category == "send" {
		txType = txdb.Send
	}

	amount := tx.Amount
	if amount < 0 {
		amount = -amount
	}
	amtSats := btcToSats(amount)

	var feeSats uint64
	if tx.Fee != nil && *tx.Fee < 0 {
		feeSats = btcToSats(-*tx.Fee)
	}

	var blockNumber uint64
	var ts uint64
	if tx.BlockHeight != nil && *tx.BlockHeight > 0 {
		blockNumber = uint64(*tx.BlockHeight)
		ts = uint64(tx.BlockTime)
	} else {
		ts = uint64(time.Now().Unix())
	}

	// A row mined at or below the pass's tip with confTxFinality
	// confirmations is stored final, with its block and block time, so it is
	// written once and the pending reconciliation that follows the scan has
	// nothing to change or announce. Storing it pending instead would make
	// that reconciliation re-store it and emit a TransactionNote for every
	// mined row, which defeats the silent first pass. A row above the tip (a
	// block that connected after the pass read its tip) or short of finality
	// stays pending, as does an unmined one, and the reconciliation settles
	// it.
	if blockNumber > 0 && (blockNumber > tip || tip-blockNumber+1 < confTxFinality) {
		blockNumber = 0
	}

	addrCopy := tx.Address
	wt := &txdb.WalletTransaction{
		NetworkID:   w.networkID,
		AssetID:     w.assetID,
		Type:        txType,
		ID:          txHash.String(),
		Amount:      amtSats,
		Fees:        feeSats,
		BlockNumber: blockNumber,
		Timestamp:   ts,
		Confirmed:   blockNumber > 0,
		Recipient:   &addrCopy,
	}
	if blockNumber == 0 {
		wt.Confirms = &txdb.Confirms{Target: confTxFinality}
	}

	if err = w.txdb.StoreTx(wt); err != nil {
		w.log.Errorf("native: StoreTx %s: %v", txHash, err)
		return
	}
	if wt.BlockNumber == 0 {
		w.pendingMtx.Lock()
		w.pendingTxs[*txHash] = *wt
		w.pendingMtx.Unlock()
	}
	if !silent {
		w.emit.TransactionNote(wt, false)
	}
}

// updatePendingTransactions refreshes confirmation status for all tracked
// pending transactions. It is reachable from both syncTxHistory and
// pendingTxLoop, so a CAS guard keeps concurrent invocations from processing the
// same tx twice (which would emit duplicate notes and double-write the txdb); a
// skipped run loses nothing — the next trigger reconciles.
func (w *NativeWallet) updatePendingTransactions(ctx context.Context, tip uint64) {
	if !w.updatingPending.CompareAndSwap(false, true) {
		return
	}
	defer w.updatingPending.Store(false)

	w.pendingMtx.RLock()
	snapshot := make(map[chainhash.Hash]txdb.WalletTransaction, len(w.pendingTxs))
	for k, v := range w.pendingTxs {
		snapshot[k] = v
	}
	w.pendingMtx.RUnlock()

	for txHash, tx := range snapshot {
		if ctx.Err() != nil {
			return
		}

		details, err := wallet.UnstableAPI(w.btcw).TxDetails(&txHash)
		if err != nil || details == nil {
			// Transaction not known to wallet yet; leave pending.
			continue
		}

		blockHeight := blockNumberFromHeight(details.Block.Height)
		var confs uint64
		if blockHeight > 0 && tip >= blockHeight {
			confs = tip - blockHeight + 1
		}

		var updated bool
		if tx.BlockNumber != blockHeight {
			tx.BlockNumber = blockHeight
			if details.Block.Time != (time.Time{}) {
				tx.Timestamp = uint64(details.Block.Time.Unix())
			}
			updated = true
		}

		if confs >= confTxFinality {
			if !tx.Confirmed {
				tx.Confirmed = true
				tx.Confirms = nil
				updated = true
			}
		} else {
			newConfs := &txdb.Confirms{Current: uint32(confs), Target: confTxFinality}
			if tx.Confirms == nil || tx.Confirms.Current != newConfs.Current {
				tx.Confirms = newConfs
				tx.Confirmed = false
				updated = true
			}
		}

		if updated {
			if err := w.txdb.StoreTx(&tx); err != nil {
				w.log.Errorf("native: updating pending tx %s: %v", txHash, err)
				continue
			}
			w.pendingMtx.Lock()
			if tx.Confirmed {
				delete(w.pendingTxs, txHash)
			} else {
				w.pendingTxs[txHash] = tx
			}
			w.pendingMtx.Unlock()
			w.emit.TransactionNote(&tx, false)
		}
	}
}

// electrumCoin implements asset.Coin for a sent UTXO.
type electrumCoin struct {
	txHash chainhash.Hash
	vout   uint32
	value  uint64
}

func (c *electrumCoin) ID() util.Bytes {
	return ToCoinID(&c.txHash, c.vout)
}

func (c *electrumCoin) String() string {
	return fmt.Sprintf("%s:%d", c.txHash, c.vout)
}

func (c *electrumCoin) Value() uint64 { return c.value }

func (c *electrumCoin) TxID() string { return c.txHash.String() }
