// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package appserver

import (
	"context"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/util/encrypt"
	pi "github.com/bisoncraft/caribou/util/politeia/pitypes"
	"github.com/bisoncraft/caribou/util/version"
	"github.com/bisoncraft/caribou/wallet/appserver/locales"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/core"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/tor"
	"github.com/bisoncraft/caribou/wallet/txdb"
	"github.com/bisoncraft/caribou/wallet/websocket"
	"github.com/decred/dcrd/certgen"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const (
	// httpConnTimeoutSeconds is the maximum number of seconds allowed for
	// reading an http request or writing the response, beyond which the http
	// connection is terminated.
	httpConnTimeoutSeconds = 10
	// authCK is the authorization token cookie key.
	authCK = "dexauth"
	// pwKeyCK is the cookie used to unencrypt the user's password.
	pwKeyCK = "sessionkey"
	// apiTokenHeader is the request header carrying the local API token used
	// by automation clients (CLI, MCP server, scripts) in place of a browser
	// session. It is only honored for loopback requests.
	apiTokenHeader = "X-API-Token"
	// capCK is the capability token cookie key. See capabilityMiddleware.
	capCK = "capkey"
	// passFailFree is the number of consecutive wrong app passwords allowed
	// before the throttle starts delaying further attempts.
	passFailFree = 5
	// passBackoffBase and passBackoffMax bound the capped exponential lockout
	// applied to every app password check once passFailFree is exceeded.
	passBackoffBase = time.Second
	passBackoffMax  = 5 * time.Minute
	// notifyRoute is a route used for general notifications.
	notifyRoute = "notify"
	// The basis for content-security-policy. connect-src must be the final
	// directive so that it can be reliably supplemented on startup.
	baseCSP = "default-src 'none'; script-src 'self'; img-src 'self' data:; style-src 'self'; font-src 'self'; connect-src 'self'"
)

var (
	// errNoCachedPW is returned when attempting to retrieve a cached password, but the
	// cookie that should contain the cached password is not populated.
	errNoCachedPW = errors.New("no cached password")
	// shutdownTimeout bounds how long graceful shutdown waits for in-flight
	// requests before forcibly closing listeners and connections. Without a
	// bound, one wedged handler (a slow chain RPC, for example) can hang
	// shutdown indefinitely and keep core.Run from ever reaching its DB
	// teardown. A var, not a const, so tests can shrink it.
	shutdownTimeout = 10 * time.Second
)

var (
	log   util.Logger
	unbip = util.BipIDSymbol
)

// clientCore is satisfied by core.Core.
type clientCore interface {
	websocket.Core
	Network() util.Network
	Login(pw []byte) error
	InitializeClient(pw []byte, seed *string) (string, error)
	AssetBalance(assetID uint32) (*core.WalletBalance, error)
	CreateWallet(appPW, walletPW []byte, form *core.WalletForm) error
	OpenWallet(assetID uint32, pw []byte) error
	RescanWallet(assetID uint32, force bool) error
	RecoverWallet(assetID uint32, appPW []byte, force bool) error
	CloseWallet(assetID uint32) error
	ConnectWallet(assetID uint32) error
	Wallets() []*core.WalletState
	WalletState(assetID uint32) *core.WalletState
	WalletFeeState(assetID uint32) (*core.FeeState, error)
	AlertWallet(assetID uint32) error
	WalletSettings(uint32) (map[string]string, error)
	ReconfigureWallet([]byte, []byte, *core.WalletForm) error
	ToggleWalletStatus(assetID uint32, disable bool) error
	ChangeAppPass([]byte, []byte) error
	ResetAppPass(newPass []byte, seed string) error
	NewDepositAddress(assetID uint32) (string, error)
	AddressUsed(assetID uint32, addr string) (bool, error)
	AutoWalletConfig(assetID uint32, walletType string) (map[string]string, error)
	User() *core.User
	SupportedAssets() map[uint32]*core.SupportedAsset
	Send(pw []byte, assetID uint32, value uint64, address string, subtract bool, feeRate uint64, destTag *uint32) (asset.Coin, error)
	EstablishTrustline(pw []byte, assetID uint32) (string, error)
	NotificationFeed() *core.NoteFeed
	Logout() error
	IsInitialized() bool
	ExportSeed(pw []byte) (string, error)
	WalletLogFilePath(assetID uint32) (string, error)
	WalletRestorationInfo(pw []byte, assetID uint32) ([]*asset.WalletRestoration, error)
	ToggleRateSourceStatus(src string, disable bool) error
	FiatRateSources() map[string]bool
	FiatRates() map[uint32]float64
	EstimateSendTxFee(address string, assetID uint32, value uint64, subtract, maxWithdraw bool) (*core.SendFeeEstimate, error)
	ValidateAddress(address string, assetID uint32) (bool, error)
	AddressReceivers(assetID uint32, address string) (*asset.AddressReceivers, error)
	WalletPeers(assetID uint32) ([]*asset.WalletPeer, error)
	AddWalletPeer(assetID uint32, addr string) error
	RemoveWalletPeer(assetID uint32, addr string) error
	Notifications(n int) (notes, pokes []*db.Notification, _ error)
	StakeStatus(assetID uint32) (*asset.TicketStakingStatus, error)
	SetVSP(assetID uint32, addr string) error
	PurchaseTickets(assetID uint32, pw []byte, n int) error
	SetVotingPreferences(assetID uint32, choices, tSpendPolicy, treasuryPolicy map[string]string) error
	ListVSPs(assetID uint32) ([]*asset.VotingServiceProvider, error)
	TicketPage(assetID uint32, scanStart int32, n, skipN int) ([]*asset.Ticket, error)
	Masternodes(ctx context.Context, assetID uint32) ([]*asset.Masternode, error)
	MasternodeStatus(ctx context.Context, assetID uint32, proTxHash string) (*asset.MasternodeStatus, error)
	CreateMasternodeOffer(ctx context.Context, assetID uint32, pw []byte, amount uint64) (*asset.MasternodeOffer, error)
	MasternodeOffers(ctx context.Context, assetID uint32) ([]*asset.MasternodeOffer, error)
	CancelMasternodeOffer(ctx context.Context, assetID uint32, offerID string) error
	ReviewMasternodeRegistration(ctx context.Context, assetID uint32, offerID, blob string) (*asset.MasternodeRegReview, error)
	SignMasternodeRegistration(ctx context.Context, assetID uint32, pw []byte, offerID, blob, reviewID string) (*asset.MasternodeRegSigned, error)
	BroadcastMasternodeRegistration(ctx context.Context, assetID uint32, offerID, blob string) (string, error)
	TxHistory(assetID uint32, req *txdb.TxHistoryRequest) (*txdb.TxHistoryResponse, error)
	TxHistoryByTicker(ticker string, req *txdb.TxHistoryRequest) (*txdb.TxHistoryResponse, error)
	IntentsAssets(ctx context.Context) ([]*core.IntentsAsset, error)
	IntentsPreview(ctx context.Context, originAssetID, destAssetID uint32, atoms uint64, slippageBps int, exactOutput bool) (*core.IntentsPreview, error)
	IntentsPreviewSized(ctx context.Context, originAssetID, destAssetID uint32, targetMinAtomsOut, hintAtomsIn uint64, slippageBps int) (*core.IntentsPreview, error)
	IntentsExecute(pw []byte, originAssetID, destAssetID uint32, atoms uint64, slippageBps int, exactOutput bool, minAtomsOut, maxAtomsIn, targetMinAtomsOut uint64) (*core.IntentsSwap, error)
	IntentsSwaps() ([]*core.IntentsSwap, error)
	IntentsRefresh(ctx context.Context, depositAddress string) (*core.IntentsSwap, error)
	IntentsReconstruct(ctx context.Context) (int, error)
	RheaMarkets(ctx context.Context) (*core.RheaMarketsView, error)
	RheaRates(ctx context.Context) (*core.RheaRates, error)
	RheaAccount(ctx context.Context) (*core.RheaAccountView, error)
	RheaOps() ([]*core.RheaOp, error)
	RheaPortfolio() (*core.RheaPortfolio, error)
	RheaDismissOp(ctx context.Context, id string) (*core.RheaOp, error)
	RheaOverrideOp(ctx context.Context, id, acknowledge string) (*core.RheaOp, error)
	RheaSupplyPreview(ctx context.Context, sourceAssetID uint32, tokenID string, atoms uint64) (*core.RheaSupplyPreview, error)
	RheaSupplyExecute(previewID string, password core.RheaPassword) (*core.RheaOp, error)
	RheaOpByPreview(previewID string) (*core.RheaOp, error)
	RheaSettle(previewID string) (*core.RheaOp, error)
	RheaWithdrawPreview(ctx context.Context, tokenID string, destAssetID uint32, amount string) (*core.RheaWithdrawPreview, error)
	RheaWithdrawExecute(previewID string, password core.RheaPassword) (*core.RheaOp, error)
	RheaWithdrawGrossPreview(ctx context.Context, tokenID string, destAssetID uint32, amount string) (*core.RheaWithdrawPreview, error)
	RheaWithdrawResult(id string) (*core.RheaWithdrawResult, error)
	RheaSweepPreview(ctx context.Context, tokenID string, destAssetID *uint32, amount string) (*core.RheaSweepPreview, error)
	RheaSweepExecute(previewID string, password core.RheaPassword) (*core.RheaOp, error)
	FundsMixingStats(assetID uint32) (*asset.FundsMixingStats, error)
	ConfigureFundsMixer(appPW []byte, assetID uint32, enabled bool) error
	SetLanguage(string) error
	Language() string
	SetCompanionToken(token string) error
	CompanionToken() (string, error)
	SetAPIToken(token string) error
	APIToken() (string, error)
	SetSendRequiresPassword(require bool) error
	SendRequiresPassword() (bool, error)
	SetAutoLockMinutes(minutes uint32) error
	AutoLockMinutes() (uint32, error)
	SetAcceptedTermsVersion(version string) error
	AcceptedTermsVersion() (string, error)
	VerifyPassword(pw []byte) error
	TakeAction(assetID uint32, actionID string, actionB json.RawMessage) error
	BridgeFeesAndLimits(fromAssetID, toAssetID uint32, bridgeName string) (*core.BridgeFeesAndLimits, error)
	AllBridgePaths() (map[uint32]map[uint32][]string, error)
	Bridge(fromAssetID, toAssetID uint32, amt uint64, bridgeName string) (string, error)
	BridgeContractApprovalStatus(assetID uint32, bridgeName string, amt uint64) (asset.ApprovalStatus, error)
	ApproveBridgeContract(assetID uint32, bridgeName string, amt uint64) (string, error)
	UnapproveBridgeContract(assetID uint32, bridgeName string) (string, error)
	PendingBridges(assetID uint32) ([]*txdb.WalletTransaction, error)
	BridgeHistory(assetID uint32, n int, refID *string, past bool) ([]*txdb.WalletTransaction, error)
	PoliteiaDetails() (string, bool, int64)
	ProposalsAll(offset, rowsCount int, searchPhrase string, filterByVoteStatus ...int) ([]*pi.Proposal, int, error)
	Proposal(assetID uint32, token string) (*pi.Proposal, error)
	ProposalsInProgress() ([]*pi.MiniProposal, error)
	CastVote(assetID uint32, pw []byte, token, bit string) error
	AbandonTransaction(assetID uint32, txID string) error
	WalletTransaction(assetID uint32, txID string) (*txdb.WalletTransaction, error)
}

// genCertPair generates a key/cert pair to the paths provided.
func genCertPair(certFile, keyFile string, altDNSNames []string) error {
	log.Infof("Generating TLS certificates...")

	org := "dex webserver autogenerated cert"
	validUntil := time.Now().Add(390 * 24 * time.Hour) // https://blog.mozilla.org/security/2020/07/09/reducing-tls-certificate-lifespans-to-398-days/
	cert, key, err := certgen.NewTLSCertPair(elliptic.P384(), org,
		validUntil, altDNSNames)
	if err != nil {
		return err
	}

	// Write cert and key files.
	if err = os.WriteFile(certFile, cert, 0644); err != nil {
		return err
	}
	if err = os.WriteFile(keyFile, key, 0600); err != nil {
		if remErr := os.Remove(certFile); remErr != nil {
			err = fmt.Errorf("key write failed (%w), and cleanup also failed: %w", err, remErr)
		}
		return err
	}

	return nil
}

var _ clientCore = (*core.Core)(nil)

// cachedPassword consists of the serialized crypter and an encrypted password.
// A key stored in the cookies is used to deserialize the crypter, then the
// crypter is used to decrypt the password.
type cachedPassword struct {
	EncryptedPass     []byte
	SerializedCrypter []byte
}

// sessionGrant is a consumed-once mapping from a URL grant token to the session
// cookies it authorizes. See Unlock and grantMiddleware.
type sessionGrant struct {
	authToken string // dexauth cookie value
	pwKey     string // sessionkey cookie value (hex)
	// ttlTimer evicts the grant after grantTTL if it is never consumed.
	// grantMiddleware stops it when it consumes the grant so the timer and its
	// closure do not linger for the full TTL after a normal unlock.
	ttlTimer *time.Timer
}

// grantTTL bounds how long an unconsumed session grant (and the password key it
// carries) stays resident before it is evicted. The shell loads the grant URL
// immediately after Unlock, so this only fires if the shell died or never
// navigated between Unlock and consumption.
const grantTTL = 2 * time.Minute

// newGrantToken generates a one-time session grant token. It is a var so a test
// can force the post-login failure in Unlock and exercise the rollback path.
var newGrantToken = func() (string, error) { return util.RandomHex(32) }

type Config struct {
	DataDir       string
	Core          clientCore // *core.Core
	Addr          string
	CustomSiteDir string
	Language      string
	Logger        util.Logger
	UTC           bool   // for stdout http request logging
	AppVersion    string // e.g. "1.0.4-pre", "1.0.4"
	CertFile      string
	KeyFile       string
	// NoEmbed indicates to serve the UI bundle from the system disk rather
	// than the embedded files. It is a developer setting. Only embedded files
	// should be used by default since bundles from older distributions may be
	// present on the disk.
	NoEmbed         bool
	HttpProf        bool
	Tor             bool
	MainLogFilePath string
	// CapabilityToken, when non-empty, gates every request on a secret the
	// caller must present (mobile). It is handed to the WebView in the bootstrap
	// URL and exchanged for the capCK cookie on first load, so only the WebView
	// we launched can reach the loopback server, not other apps on the device
	// that can also open 127.0.0.1. Empty disables the gate, unless
	// CapabilityGate is set.
	CapabilityToken string
	// CapabilityGate turns the capability gate on with a random token
	// generated by New, when CapabilityToken is empty. The first window must
	// load BootstrapURL. The token changes on every start.
	CapabilityGate bool
	// NoBrowserBanner suppresses the "open in your browser" banner, which
	// prints BootstrapURL to stdout. A shell that opens its own windows sets
	// it: nothing reads the banner there, and with the gate on it carries the
	// token, which stdout can leak to a log other local users can read.
	NoBrowserBanner bool
}

// AppServer is a single-client http and websocket server enabling a browser
// interface to Caribou.
type AppServer struct {
	ctx      context.Context
	dataDir  string
	wsServer *websocket.Server
	mux      *chi.Mux
	siteDir  string
	lang     atomic.Pointer[string]
	langs    []string
	core     clientCore
	addr     string
	webHost  string // host part of Config.Addr, lowercased
	// https is whether srv serves TLS. It is fixed in New. Read it rather
	// than srv.TLSConfig once serving: http.Server.Serve writes TLSConfig
	// when it sets up HTTP/2.
	https bool
	csp   string
	srv   *http.Server
	tor   bool
	onion string

	capToken string // see Config.CapabilityToken
	banner   bool   // print the "open in your browser" banner on Connect

	// sessionMtx serializes the whole-session Lock and Unlock operations. Lock is
	// reachable both from the mobile App (under its own lifecycle mutex) and from
	// the HTTP apiLogout handler (which is not), so without this an HTTP logout
	// could interleave with a biometric Unlock and leave a grant referencing an
	// auth token the logout just cleared.
	sessionMtx sync.Mutex

	// lastActivity is the unix time the user was last active, for auto-lock.
	lastActivity atomic.Int64

	authMtx         sync.RWMutex
	authTokens      map[string]bool
	cachedPasswords map[string]*cachedPassword // cached passwords keyed by auth token
	// pendingGrants holds one-time session grants minted by Unlock. The mobile
	// shell hands a grant to the WebView in the bootstrap URL (?g=<grant>) and
	// grantMiddleware swaps it for the session cookies, consuming it. Guarded by
	// authMtx.
	pendingGrants map[string]*sessionGrant

	// passCheckMtx serializes app password checks, so the throttle check, the
	// key derivation and the failure accounting are one step. Without it, a
	// burst of concurrent guesses would all pass the throttle check before any
	// failure was counted. It also guards loginThrottle and routeThrottle. Take
	// it before sessionMtx, never while holding it.
	passCheckMtx sync.Mutex
	// loginThrottle counts wrong passwords at /api/login, which is reachable
	// before authentication. routeThrottle counts wrong passwords on the
	// authenticated routes that take an explicit password. They are separate
	// so an unauthenticated caller guessing at login cannot lock the
	// logged-in user out of sends and other password-gated actions.
	loginThrottle passThrottle
	routeThrottle passThrottle

	companionToken        string
	companionTokenHash    string // hex(sha256(token)), persisted to DB
	companionTokenExpiry  time.Time
	companionTokenClaimed bool
	companionExpiryTimer  *time.Timer

	// apiTokenHash is hex(sha256(token)) of the local API token, persisted
	// to the DB. It survives logout and is only accepted from a loopback
	// peer (see apiTokenAuthorized). The raw token is never stored.
	apiTokenHash string

	// termsAcceptedCache is set once the current terms version is known to be
	// accepted, so authenticated requests skip the database read. See
	// termsAccepted.
	termsAcceptedCache atomic.Bool

	appVersion string

	mainLogFilePath string
}

// New is the constructor for a new AppServer. CustomSiteDir in the Config can
// be left blank, in which case a handful of default locations will be checked.
// This will work in most cases.
func New(cfg *Config) (*AppServer, error) {

	if cfg.Logger != nil {
		log = cfg.Logger
	}

	// Only look for files on disk if NoEmbed is set. This is necessary since
	// UI bundle files from older distributions may be present.
	var siteDir string // empty signals embedded files only
	if cfg.NoEmbed {
		// Look for the UI bundle folder (site, e.g. "desktop") in the
		// executable's path, the working directory, or relative to
		// [repo root]/wallet/cmd/caribou.
		execPath, err := os.Executable() // e.g. /usr/bin/caribou
		if err != nil {
			return nil, fmt.Errorf("unable to locate executable path: %w", err)
		}
		execPath, err = filepath.EvalSymlinks(execPath) // e.g. /opt/caribou/caribou
		if err != nil {
			return nil, fmt.Errorf("unable to locate executable path: %w", err)
		}
		execPath = filepath.Dir(execPath) // e.g. /opt/caribou

		absDir, _ := filepath.Abs(site)
		for _, dir := range []string{
			cfg.CustomSiteDir,
			filepath.Join(execPath, site),
			absDir,
			filepath.Clean(filepath.Join(execPath, "../../appserver", site)),
		} {
			if dir == "" {
				continue
			}
			log.Debugf("Looking for site in %s", dir)
			if folderExists(dir) {
				siteDir = dir
				break
			}
		}

		if siteDir == "" {
			return nil, fmt.Errorf("no UI bundle found. "+
				"Place the %q folder in the executable's directory %q or the working directory, "+
				"or run caribou from within the wallet/cmd/caribou source workspace folder, or specify the "+
				"'sitedir' configuration directive to caribou", site, execPath)
		}

		log.Infof("Located the UI bundle folder at %v", siteDir)
	} else {
		// Developer should remember to rebuild the Go binary if they modify any
		// frontend files, otherwise they should run with --no-embed-site.
		log.Debugf("Using embedded site resources.")
	}

	// Create an HTTP router.
	mux := chi.NewRouter()
	httpServer := &http.Server{
		Handler:      mux,
		ReadTimeout:  httpConnTimeoutSeconds * time.Second, // slow requests should not hold connections opened
		WriteTimeout: 2 * time.Minute,                      // request to response time, must be long enough for slow handlers
		IdleTimeout:  httpConnTimeoutSeconds * time.Second,
	}

	if cfg.CertFile != "" || cfg.KeyFile != "" {
		// Find or create the key pair.
		keyExists := util.FileExists(cfg.KeyFile)
		certExists := util.FileExists(cfg.CertFile)
		if certExists != keyExists {
			return nil, fmt.Errorf("missing cert pair file")
		}
		if !keyExists {
			if err := genCertPair(cfg.CertFile, cfg.KeyFile, []string{cfg.Addr}); err != nil {
				return nil, err
			}
			// TODO: generate a separate CA certificate. Browsers don't like
			// that the site certificate is also a CA.
		}
		keyPair, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, err
		}
		log.Infof("Using HTTPS with certificate %v and key %v. "+
			"You may import the certificate as an authority (CA) in your browser, "+
			"or override the warning about a self-signed certificate. "+
			"Delete both files to regenerate them on next startup.",
			cfg.CertFile, cfg.KeyFile)
		httpServer.TLSConfig = &tls.Config{
			ServerName:   cfg.Addr,
			Certificates: []tls.Certificate{keyPair},
			MinVersion:   tls.VersionTLS12,
		}
		// Uncomment to disable HTTP/2:
		// httpServer.TLSNextProto = make(map[string]func(*http.Server, *tls.Conn, http.Handler), 0)
	}

	lang := cfg.Core.Language()

	langs := locales.Languages()

	capToken := cfg.CapabilityToken
	if capToken == "" && cfg.CapabilityGate {
		var err error
		if capToken, err = util.RandomHex(32); err != nil {
			return nil, fmt.Errorf("error generating capability token: %w", err)
		}
	}

	// Make the server here so its methods can be registered.
	s := &AppServer{
		langs:           langs,
		core:            cfg.Core,
		capToken:        capToken,
		banner:          printBrowserBanner && !cfg.NoBrowserBanner,
		siteDir:         siteDir,
		mux:             mux,
		srv:             httpServer,
		addr:            cfg.Addr,
		webHost:         hostOnly(cfg.Addr),
		https:           httpServer.TLSConfig != nil,
		dataDir:         cfg.DataDir,
		wsServer:        websocket.New(cfg.Core, log.SubLogger("WS")),
		authTokens:      make(map[string]bool),
		cachedPasswords: make(map[string]*cachedPassword),
		pendingGrants:   make(map[string]*sessionGrant),
		tor:             cfg.Tor,
		appVersion:      userAppVersion(cfg.AppVersion, false),
		mainLogFilePath: cfg.MainLogFilePath,
	}
	s.lang.Store(&lang)

	// Restore a persisted companion token hash so the companion app
	// stays paired across restarts. The raw token is not stored; it
	// will be re-established when the companion app reconnects and
	// presents its cookie or URL token.
	if h, err := cfg.Core.CompanionToken(); err != nil {
		log.Errorf("Error loading companion token hash: %v", err)
	} else if h != "" {
		s.companionTokenHash = h
		s.companionTokenClaimed = true
	}

	// Restore the persisted local API token hash so automation clients stay
	// authorized across restarts.
	if h, err := cfg.Core.APIToken(); err != nil {
		log.Errorf("Error loading API token hash: %v", err)
	} else if h != "" {
		s.apiTokenHash = h
	}

	// Middleware. securityMiddleware is outermost so its headers also cover the
	// capability gate's redirect and 404 responses. The capability gate runs
	// before the request logger so the bootstrap token in the ?k= query never
	// reaches the log, and so rejected scanner/other-app requests do not
	// generate log noise (no-op on desktop).
	mux.Use(s.securityMiddleware)
	// hostMiddleware runs before anything that answers a request, so a DNS
	// rebinding page gets nothing.
	mux.Use(s.hostMiddleware)
	mux.Use(s.capabilityMiddleware)
	// grantMiddleware runs after the capability gate (so the gate still protects
	// it) and before the logger (so a ?g= session grant never reaches the log).
	mux.Use(s.grantMiddleware)
	mux.Use(middleware.RequestLogger(&middleware.DefaultLogFormatter{
		Logger: &chiLogger{ // logs with Trace()
			Logger: util.StdOutLogger("MUX", log.Level(), cfg.UTC),
		},
		NoColor: runtime.GOOS == "windows",
	}))
	mux.Use(middleware.Recoverer)

	// Compress responses if using tor.
	if cfg.Tor {
		mux.Use(middleware.Compress(9))
	}

	// HTTP profiler
	if cfg.HttpProf {
		profPath := "/debug/pprof"
		log.Infof("Mounting the HTTP profiler on %s", profPath)
		// Option A: mount each httpprof handler directly. The caveat with this
		// is that httpprof.Index ONLY works when mounted on /debug/pprof/.
		//
		// mux.Mount(profPath, http.HandlerFunc(httppprof.Index)) // also
		// handles: goroutine, heap, threadcreate, block, allocs, mutex
		// mux.Mount(profPath+"/cmdline", http.HandlerFunc(httppprof.Cmdline))
		// mux.Mount(profPath+"/profile", http.HandlerFunc(httppprof.Profile))
		// mux.Mount(profPath+"/symbol", http.HandlerFunc(httppprof.Symbol))
		// mux.Mount(profPath+"/trace", http.HandlerFunc(httppprof.Trace))

		// Option B: http pprof uses http.DefaultServeMux, so mount it:
		mux.Mount(profPath, http.DefaultServeMux) // profPath MUST be /debug/pprof this way
	}

	// The WebSocket handler is mounted on /ws in Connect.

	// api endpoints
	mux.Route("/api", func(r chi.Router) {
		r.Use(middleware.AllowContentType("application/json"))
		r.Post("/init", s.apiInit)
		r.Get("/terms", s.apiTerms)
		r.Post("/acceptterms", s.apiAcceptTerms)
		r.Post("/validateseed", s.apiValidateSeed)
		r.Get("/isinitialized", s.apiIsInitialized)
		r.Post("/resetapppassword", s.apiResetAppPassword)
		r.Get("/user", s.apiUser)
		r.Get("/fiatrates", s.apiFiatRates)
		r.Post("/locale", s.apiLocale)
		r.Post("/setlocale", s.apiSetLocale)
		r.Get("/buildinfo", s.apiBuildInfo)

		r.Group(func(apiInit chi.Router) {
			apiInit.Use(s.rejectUninited)
			apiInit.Post("/login", s.apiLogin)
		})

		// Logout is outside the terms gate so a session can always be ended.
		r.Group(func(apiLogout chi.Router) {
			apiLogout.Use(s.rejectUnauthed)
			apiLogout.Post("/logout", s.apiLogout)
		})

		r.Group(func(apiAuth chi.Router) {
			apiAuth.Use(s.rejectUnauthed, s.rejectUnaccepted)
			apiAuth.Get("/notes", s.apiNotes)
			apiAuth.Post("/defaultwalletcfg", s.apiDefaultWalletCfg)
			apiAuth.Post("/newwallet", s.apiNewWallet)
			apiAuth.Post("/openwallet", s.apiOpenWallet)
			apiAuth.Post("/depositaddress", s.apiNewDepositAddress)
			apiAuth.Post("/addressused", s.apiAddressUsed)
			apiAuth.Post("/closewallet", s.apiCloseWallet)
			apiAuth.Post("/connectwallet", s.apiConnectWallet)
			apiAuth.Post("/rescanwallet", s.apiRescanWallet)
			apiAuth.Post("/recoverwallet", s.apiRecoverWallet)
			apiAuth.Post("/balance", s.apiGetBalance)
			apiAuth.Post("/feestate", s.apiWalletFeeState)
			apiAuth.Post("/alertwallet", s.apiAlertWallet)
			apiAuth.Post("/parseconfig", s.apiParseConfig)
			apiAuth.Post("/reconfigurewallet", s.apiReconfig)
			apiAuth.Post("/changeapppass", s.apiChangeAppPass)
			apiAuth.Post("/walletsettings", s.apiWalletSettings)
			apiAuth.Post("/togglewalletstatus", s.apiToggleWalletStatus)
			apiAuth.Post("/send", s.apiSend)
			apiAuth.Post("/setsendrequirespassword", s.apiSetSendRequirePassword)
			apiAuth.Post("/setautolock", s.apiSetAutoLock)
			apiAuth.Post("/activity", s.apiActivity)
			apiAuth.Post("/establishtrustline", s.apiEstablishTrustline)
			apiAuth.Post("/exportseed", s.apiExportSeed)
			apiAuth.Post("/restorewalletinfo", s.apiRestoreWalletInfo)
			apiAuth.Post("/toggleratesource", s.apiToggleRateSource)
			apiAuth.Post("/validateaddress", s.apiValidateAddress)
			apiAuth.Post("/addressreceivers", s.apiAddressReceivers)
			apiAuth.Post("/txfee", s.apiEstimateSendTxFee)
			apiAuth.Post("/getwalletpeers", s.apiGetWalletPeers)
			apiAuth.Post("/addwalletpeer", s.apiAddWalletPeer)
			apiAuth.Post("/removewalletpeer", s.apiRemoveWalletPeer)
			apiAuth.Post("/txhistory", s.apiTxHistory)
			apiAuth.Post("/wallettx", s.apiWalletTx)
			apiAuth.Post("/txhistoryticker", s.apiTxHistoryByTicker)
			apiAuth.Get("/intents/assets", s.apiIntentsAssets)
			apiAuth.Post("/intents/preview", s.apiIntentsPreview)
			apiAuth.Post("/intents/execute", s.apiIntentsExecute)
			apiAuth.Get("/intents/swaps", s.apiIntentsSwaps)
			apiAuth.Post("/intents/refresh", s.apiIntentsRefresh)
			apiAuth.Post("/intents/reconstruct", s.apiIntentsReconstruct)
			apiAuth.Get("/rhea/markets", s.apiRheaMarkets)
			apiAuth.Get("/rhea/rates", s.apiRheaRates)
			apiAuth.Get("/rhea/account", s.apiRheaAccount)
			apiAuth.Get("/rhea/ops", s.apiRheaOps)
			apiAuth.Get("/rhea/portfolio", s.apiRheaPortfolio)
			apiAuth.Post("/rhea/ops/dismiss", s.apiRheaDismissOp)
			apiAuth.Post("/rhea/ops/override", s.apiRheaOverrideOp)
			apiAuth.Post("/rhea/supply/preview", s.apiRheaSupplyPreview)
			apiAuth.Post("/rhea/supply/execute", s.apiRheaSupplyExecute)
			apiAuth.Post("/rhea/withdraw/preview", s.apiRheaWithdrawPreview)
			apiAuth.Post("/rhea/withdraw/execute", s.apiRheaWithdrawExecute)
			apiAuth.Post("/rhea/withdraw/result", s.apiRheaWithdrawResult)
			apiAuth.Post("/rhea/sweep/preview", s.apiRheaSweepPreview)
			apiAuth.Post("/rhea/sweep/execute", s.apiRheaSweepExecute)
			apiAuth.Post("/takeaction", s.apiTakeAction)
			apiAuth.Get("/exportapplog", s.apiExportAppLogs)

			apiAuth.Post("/stakestatus", s.apiStakeStatus)
			apiAuth.Post("/setvsp", s.apiSetVSP)
			apiAuth.Post("/purchasetickets", s.apiPurchaseTickets)
			apiAuth.Post("/setvotes", s.apiSetVotingPreferences)
			apiAuth.Post("/listvsps", s.apiListVSPs)
			apiAuth.Post("/ticketpage", s.apiTicketPage)

			apiAuth.Post("/masternodes", s.apiMasternodes)
			apiAuth.Post("/masternodestatus", s.apiMasternodeStatus)
			apiAuth.Post("/createmasternodeoffer", s.apiCreateMasternodeOffer)
			apiAuth.Post("/masternodeoffers", s.apiMasternodeOffers)
			apiAuth.Post("/cancelmasternodeoffer", s.apiCancelMasternodeOffer)
			apiAuth.Post("/reviewmasternodereg", s.apiReviewMasternodeReg)
			apiAuth.Post("/signmasternodereg", s.apiSignMasternodeReg)
			apiAuth.Post("/broadcastmasternodereg", s.apiBroadcastMasternodeReg)

			apiAuth.Post("/mixingstats", s.apiMixingStats)
			apiAuth.Post("/configuremixer", s.apiConfigureMixer)
			apiAuth.Post("/walletlogfilepath", s.apiWalletLogFilePath)

			apiAuth.Get("/allbridgepaths", s.apiAllBridgePaths)
			apiAuth.Post("/bridgefeesandlimits", s.apiBridgeFeesAndLimits)
			apiAuth.Post("/bridge", s.apiBridge)
			apiAuth.Post("/bridgeapprovalstatus", s.apiBridgeApprovalStatus)
			apiAuth.Post("/approvebridgecontract", s.apiApproveBridgeContract)
			apiAuth.Post("/unapprovebridgecontract", s.apiUnapproveBridgeContract)
			apiAuth.Post("/pendingbridges", s.apiPendingBridges)
			apiAuth.Post("/bridgehistory", s.apiBridgeHistory)
			apiAuth.Post("/castvote", s.apiCastVote)
			apiAuth.Post("/unpaircompanionapp", s.apiUnpairCompanionApp)
			apiAuth.Post("/generateapitoken", s.apiGenerateAPIToken)
			apiAuth.Post("/revokeapitoken", s.apiRevokeAPIToken)
		})
	})

	// Files. The built bundle (js/css) is served from the per-build site dir;
	// images and fonts are shared across bundles and served from the shared
	// dir. When siteDir is set (on-disk dev override), the shared dir is its
	// sibling. If that sibling is missing (an unusual --sitedir layout), fall
	// back to the embedded shared assets rather than 404ing every image/font.
	var sharedDir string
	if siteDir != "" {
		d := filepath.Join(siteDir, "..", sharedAssetsDir)
		if _, err := os.Stat(d); err == nil {
			sharedDir = d
		} else {
			log.Warnf("Shared assets dir %q not found; serving embedded img/font.", d)
		}
	}
	fileServer(mux, "/js", siteDir, staticSiteRes, site, "dist", "text/javascript")
	fileServer(mux, "/css", siteDir, staticSiteRes, site, "dist", "text/css")
	fileServer(mux, "/img", sharedDir, sharedAssets, sharedAssetsDir, "img", "")
	fileServer(mux, "/font", sharedDir, sharedAssets, sharedAssetsDir, "font", "")

	// The SPA performs its own client-side routing (/portfolio,
	// /trade, /activity, etc.). Serve the SPA shell for any unmatched
	// GET so deep-linking and refreshes work. API and asset routes
	// register their own handlers and won't reach this fallback.
	mux.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		s.serveSPAIndex(w)
	})

	return s, nil
}

// BootstrapURL is the URL a window should first load. With the capability
// gate on it carries the token, which
// capabilityMiddleware swaps for a cookie and strips from the URL, so treat it
// as a secret. Use only after Connect.
func (s *AppServer) BootstrapURL() string {
	scheme := "http"
	if s.https {
		scheme = "https"
	}
	u := scheme + "://" + s.addr
	if s.capToken != "" {
		u += "/?k=" + s.capToken
	}
	return u
}

// Addr gives the address on which AppServer is listening. Use only after
// Connect.
func (s *AppServer) Addr() string {
	return s.addr
}

// Connect starts the web server. Satisfies the util.Connector interface.
func (s *AppServer) Connect(ctx context.Context) (*sync.WaitGroup, error) {
	var wg sync.WaitGroup
	listeners := make([]net.Listener, 0)
	var success bool
	// Any listener already bound must be released if a later bind fails,
	// otherwise the returned error leaves the ports held for the caller's
	// lifetime. This has to cover every bind below, not just the tor relay's.
	defer func() {
		if !success {
			for _, ln := range listeners {
				ln.Close()
			}
		}
	}()

	if s.tor {
		if s.dataDir == "" {
			return nil, errors.New("tor enabled but no data directory was specified")
		}
		dataDir := filepath.Join(s.dataDir, "tor")
		svc, err := tor.New(dataDir, log.SubLogger("TOR"))
		if err != nil {
			return nil, fmt.Errorf("error intializing hidden service: %w", err)
		}
		cm := util.NewConnectionMaster(svc)
		if err := cm.ConnectOnce(ctx); err != nil {
			return nil, fmt.Errorf("error connecting hidden service: %w", err)
		}
		defer func() {
			if !success {
				cm.Disconnect()
			}
		}()
		wg.Add(1)
		go func() {
			cm.Wait()
			wg.Done()
		}()
		s.onion = svc.OnionAddress()
		log.Infof("Hidden service address: %s", s.onion)

		listener, err := net.Listen("tcp4", svc.ServerAddress())
		if err != nil {
			return nil, fmt.Errorf("error generating listener for tor relay: %w", err)
		}
		listeners = append(listeners, listener)

		s.srv.ConnContext = onionConnContext(listener.Addr().String())
	}

	// Start serving.
	listener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return nil, fmt.Errorf("can't listen on %s. web server quitting: %w", s.addr, err)
	}
	https := s.srv.TLSConfig != nil
	if https {
		listener = tls.NewListener(listener, s.srv.TLSConfig)
	}
	listeners = append(listeners, listener)
	s.ctx = ctx

	addr, allowInCSP := prepareAddr(listener.Addr())
	if allowInCSP {
		// Work around a webkit (safari) bug with the handling of the
		// connect-src directive of content security policy. See:
		// https://bugs.webkit.org/show_bug.cgi?id=201591. TODO: Remove this
		// workaround since the issue has been fixed in newer versions of
		// Safari. When this is removed, the allowInCSP variable can be removed
		// but prepareAddr should still return 127.0.0.1 for unspecified
		// addresses.
		scheme := "ws"
		if s.srv.TLSConfig != nil {
			scheme = "wss"
		}
		s.csp = fmt.Sprintf("%s %s://%s", baseCSP, scheme, addr)
	}
	s.addr = addr

	// Shutdown the server on context cancellation.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		err := s.srv.Shutdown(shutdownCtx)
		if err != nil {
			log.Errorf("Problem shutting down rpc gracefully, forcing closed: %v", err)
			if err := s.srv.Close(); err != nil {
				log.Errorf("Problem forcing rpc closed: %v", err)
			}
		}
		s.wsServer.Shutdown()
		log.Infof("Web server off")
	}()

	// Configure the websocket handler before starting the server. The link
	// carries every balance, wallet-state, deposit-address and send
	// notification for the life of the process, so it takes the same session
	// check as the /api routes: capabilityMiddleware is a no-op on desktop
	// (no capability token), which would otherwise leave this open to any
	// process on the machine. StampEpoch runs first so the epoch the upgrade
	// carries predates that check — see (*websocket.Server).StampEpoch.
	s.mux.With(s.wsServer.StampEpoch, s.rejectUnauthed).Get("/ws", func(w http.ResponseWriter, r *http.Request) {
		s.wsServer.HandleConnect(ctx, w, r)
	})

	for _, listener := range listeners {
		wg.Add(1)
		go func(listener net.Listener) {
			log.Infof("Server listening on %s", listener.Addr())
			err := s.srv.Serve(listener)
			if !errors.Is(err, http.ErrServerClosed) {
				log.Warnf("unexpected (http.Server).Serve error: %v", err)
			}
			log.Debugf("RPC listener done for %s", listener.Addr())
			wg.Done()
		}(listener)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		s.readNotifications(ctx)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		s.autoLockLoop(ctx)
	}()

	log.Infof("Web server listening on %s (https = %v)", s.addr, https)
	if s.banner {
		// With the capability gate on, this carries the token. It goes to
		// stdout only, never the log: a desktop shell reads it from the pipe.
		fmt.Printf("\n\t****  OPEN IN YOUR BROWSER TO LOGIN AND TRADE  --->  %s  ****\n\n",
			s.BootstrapURL())
	}

	success = true
	return &wg, nil
}

// prepareAddr prepares the listening address in case a :0 was provided.
func prepareAddr(addr net.Addr) (string, bool) {
	// If the IP is unspecified, default to `127.0.0.1`. This is a workaround
	// for an issue where all ip addresses other than exactly 127.0.0.1 will
	// always fail to match when used in CSP directives. See:
	// https://w3c.github.io/webappsec-csp/#match-hosts.
	defaultIP := net.IP{127, 0, 0, 1}
	tcpAddr, ok := addr.(*net.TCPAddr)
	if ok && (tcpAddr.IP.IsUnspecified() || tcpAddr.IP.Equal(defaultIP)) {
		return net.JoinHostPort(defaultIP.String(), strconv.Itoa(tcpAddr.Port)), true
	}

	return addr.String(), false
}

// onionConnKey tags a request context when the connection was accepted on the
// Tor hidden service's listener. See Connect.
type onionConnKey struct{}

// onionConnContext returns an http.Server ConnContext hook that tags every
// connection accepted on the hidden service's listener so handlers can tell
// onion traffic apart. The relay forwards over loopback with a peer address
// indistinguishable from a same-machine client, and the Host header is
// remote-controlled, so the listener a connection landed on — identified by the
// local address it shares with that listener — is the only trustworthy signal.
func onionConnContext(torAddr string) func(context.Context, net.Conn) context.Context {
	return func(ctx context.Context, c net.Conn) context.Context {
		if c.LocalAddr().String() == torAddr {
			return context.WithValue(ctx, onionConnKey{}, true)
		}
		return ctx
	}
}

// isOnionRequest returns true if the request was made through the Tor hidden
// service. The determination is made from the listener the connection was
// accepted on, not from the request, because everything in the request
// (including the Host header) is controlled by the remote peer, and the hidden
// service relays through loopback so the peer address cannot distinguish it
// either.
func (s *AppServer) isOnionRequest(r *http.Request) bool {
	return r.Context().Value(onionConnKey{}) != nil
}

// Lock locks wallets and tears down every session. It performs the same work as
// the POST /api/logout handler (Core.Logout followed by deauth) but without an
// HTTP context, so the mobile shell can drive the key-eviction tier through the
// bound App surface. Any pending one-time grants are dropped as well.
func (s *AppServer) Lock() error {
	s.sessionMtx.Lock()
	defer s.sessionMtx.Unlock()
	// Tear the session down even if Logout errors. Both native callers show the
	// locked UI regardless of what Lock returns, so skipping deauth on a Logout
	// failure would leave a "locked" screen sitting over a still-valid server-side
	// session (auth tokens, cached passwords, pending grants). deauth is
	// unconditional; the Logout error is still returned so the caller can surface
	// it.
	logoutErr := s.core.Logout()
	// deauth clears the auth tokens, cached passwords, and any pending grants.
	s.deauth()
	return logoutErr
}

// Unlock re-establishes a session after Lock. It logs core back in with pw,
// mints a fresh auth token and cached password, and returns a one-time grant
// token. The mobile shell hands the grant to the WebView in a bootstrap URL
// (?g=<grant>); grantMiddleware swaps it for the session cookies on first load.
// pw is treated as read-only and is not retained.
func (s *AppServer) Unlock(pw []byte) (grant string, err error) {
	s.sessionMtx.Lock()
	defer s.sessionMtx.Unlock()
	if err = s.core.Login(pw); err != nil {
		return "", err
	}
	// Core is now logged in with the wallet keys resident. If any later step
	// fails we must roll that login back: otherwise Unlock returns an error, the
	// shell mints no session and shows a locked screen, yet the wallets sit
	// decrypted in memory with no way to reach them. Re-lock and drop any auth
	// token / cached password already created so no partial session survives.
	defer func() {
		if err != nil {
			if logoutErr := s.core.Logout(); logoutErr != nil {
				log.Errorf("Unlock rollback logout failed: %v", logoutErr)
			}
			s.deauth()
		}
	}()

	authToken, err := s.authorize()
	if err != nil {
		return "", err
	}
	key, err := s.cacheAppPassword(pw, authToken)
	if err != nil {
		return "", err
	}
	defer zero(key)

	grant, err = newGrantToken()
	if err != nil {
		return "", err
	}
	// Bound the grant's lifetime: if it is not consumed within grantTTL the shell
	// never loaded the grant URL, so evict it rather than let the password key it
	// carries sit resident until the next Lock. grantMiddleware stops this timer
	// when it consumes the grant.
	sg := &sessionGrant{
		authToken: authToken,
		pwKey:     hex.EncodeToString(key),
	}
	sg.ttlTimer = time.AfterFunc(grantTTL, func() {
		s.authMtx.Lock()
		delete(s.pendingGrants, grant)
		s.authMtx.Unlock()
	})
	s.authMtx.Lock()
	s.pendingGrants[grant] = sg
	s.authMtx.Unlock()
	return grant, nil
}

// authorize creates, stores, and returns a new auth token to identify the user.
// deauth should be used to invalidate tokens on logout.
func (s *AppServer) authorize() (string, error) {
	token, err := util.RandomHex(32)
	if err != nil {
		return "", err
	}
	// A new session is activity. Recorded first, so that auto-lock can't
	// measure the new session against activity from before it.
	s.noteActivity()
	s.authMtx.Lock()
	s.authTokens[token] = true
	s.authMtx.Unlock()
	return token, nil
}

// deauth invalidates all current auth tokens. All existing sessions will need
// to login again. A claimed companion token is preserved so that the
// companion app stays paired across logout/login cycles.
func (s *AppServer) deauth() {
	var clearDB bool
	s.authMtx.Lock()
	s.authTokens = make(map[string]bool)
	s.cachedPasswords = make(map[string]*cachedPassword)
	// Drop any pending unlock grants too: they carry an auth token and password
	// key that must not outlive the session they belonged to.
	for _, sg := range s.pendingGrants {
		if sg.ttlTimer != nil {
			sg.ttlTimer.Stop()
		}
	}
	s.pendingGrants = make(map[string]*sessionGrant)
	// Preserve a claimed companion token so the pairing survives logout.
	if s.companionToken != "" && s.companionTokenClaimed {
		s.authTokens[s.companionToken] = true
	} else if s.companionToken != "" {
		// Discard any unclaimed (pending) companion token and clear
		// the DB so a stale token doesn't load on restart.
		if s.companionExpiryTimer != nil {
			s.companionExpiryTimer.Stop()
			s.companionExpiryTimer = nil
		}
		s.companionToken = ""
		s.companionTokenHash = ""
		s.companionTokenClaimed = false
		s.companionTokenExpiry = time.Time{}
		clearDB = true
	}
	s.authMtx.Unlock()
	// Drop the notification sockets along with the tokens. /ws is authorized
	// at upgrade and never re-checked, so a link opened under the session
	// being torn down here would otherwise keep streaming balances, wallet
	// state, deposit addresses and sends to a peer that can no longer
	// authenticate. Clients reconnect once a new session exists.
	s.wsServer.DisconnectAll()
	if clearDB {
		if err := s.core.SetCompanionToken(""); err != nil {
			log.Errorf("Error clearing companion token from DB: %v", err)
		}
	}
}

// getAuthToken checks the request for an auth token cookie and returns it.
// An empty string is returned if there is no auth token cookie.
func getAuthToken(r *http.Request) string {
	var authToken string
	cookie, err := r.Cookie(authCK)
	switch {
	case err == nil:
		authToken = cookie.Value
	case errors.Is(err, http.ErrNoCookie):
	default:
		log.Errorf("authToken retrieval error: %v", err)
	}

	return authToken
}

// getPWKey checks the request for a password key cookie. Returns an error
// if it does not exist or it is not valid.
func getPWKey(r *http.Request) ([]byte, error) {
	cookie, err := r.Cookie(pwKeyCK)
	switch {
	case err == nil:
		sessionKey, err := hex.DecodeString(cookie.Value)
		if err != nil {
			return nil, err
		}
		return sessionKey, nil
	case errors.Is(err, http.ErrNoCookie):
		return nil, nil
	default:
		return nil, err
	}
}

// restoreCompanionFromHash checks whether token hashes to the persisted
// companion token hash. If so it re-establishes the companion token in
// memory so subsequent requests use the fast path. This is the recovery
// path after a server restart when the raw token is no longer in memory
// but the companion app still holds it. Must be called without authMtx.
func (s *AppServer) restoreCompanionFromHash(token string) bool {
	h := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(h[:])

	s.authMtx.Lock()
	defer s.authMtx.Unlock()
	if s.companionTokenHash == "" || !s.companionTokenClaimed {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(s.companionTokenHash), []byte(tokenHash)) != 1 {
		return false
	}
	// Re-establish the companion token in memory.
	s.authTokens[token] = true
	s.companionToken = token
	return true
}

// isAuthed checks if the incoming request is from an authorized user/device.
// Requires the auth token cookie to be set in the request and for the token
// to match `AppServer.validAuthToken`. Requests through the Tor hidden
// service also require an active companion app pairing.
func (s *AppServer) isAuthed(r *http.Request) bool {
	// A valid local API token authorizes the request on its own, without a
	// browser session. It is the credential used by same-machine automation.
	if s.apiTokenAuthorized(r) {
		return true
	}

	authToken := getAuthToken(r)
	if authToken == "" {
		return false
	}
	onion := s.isOnionRequest(r)

	// Single read-lock section for the common case.
	s.authMtx.RLock()
	ok := s.authTokens[authToken]
	needsExpiryCheck := ok && authToken == s.companionToken && !s.companionTokenClaimed
	paired := s.companionToken != "" && s.companionTokenClaimed
	s.authMtx.RUnlock()

	if !ok {
		// Try to restore the companion token from the persisted
		// hash (e.g. after a server restart).
		return s.restoreCompanionFromHash(authToken)
	}
	// Reject authenticated onion requests when no companion app is paired.
	if onion && !paired {
		return false
	}
	if !needsExpiryCheck {
		return true
	}
	// Slow path: write lock to potentially revoke an expired unclaimed
	// companion token. A revocation drops the notification sockets for the same
	// reason deauth does: /ws is authorized at upgrade and never re-checked, so
	// a link opened under the token being revoked here would keep streaming past
	// it. Registered ahead of the unlock so it runs after it (defers are LIFO) -
	// DisconnectAll takes the websocket server's own lock and closes connections,
	// which has no business happening under authMtx.
	var revoked bool
	defer func() {
		if revoked {
			s.wsServer.DisconnectAll()
		}
	}()
	s.authMtx.Lock()
	defer s.authMtx.Unlock()
	// Re-check under write lock.
	if !s.authTokens[authToken] {
		return false
	}
	if authToken == s.companionToken && !s.companionTokenClaimed {
		if time.Now().After(s.companionTokenExpiry) {
			delete(s.authTokens, authToken)
			s.companionToken = ""
			revoked = true
			return false
		}
	}
	return true
}

// isLocalRequest reports whether the request originated from the same machine,
// i.e. a loopback peer over the direct (non-Tor) listener. Onion requests
// arrive over loopback too, so they are explicitly excluded.
func (s *AppServer) isLocalRequest(r *http.Request) bool {
	if s.isOnionRequest(r) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// apiTokenAuthorized reports whether the request presents a valid local API
// token. The token is supplied in the apiTokenHeader and is only honored for
// same-machine (loopback) requests, regardless of how the server is bound.
func (s *AppServer) apiTokenAuthorized(r *http.Request) bool {
	tokenStr := r.Header.Get(apiTokenHeader)
	if tokenStr == "" {
		return false
	}
	if !s.isLocalRequest(r) {
		return false
	}
	tokenHash := hashToken(tokenStr)

	s.authMtx.RLock()
	stored := s.apiTokenHash
	s.authMtx.RUnlock()
	if stored == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(tokenHash)) == 1
}

// hashToken returns the hex-encoded sha256 of a raw token. Only the hash is
// ever persisted or compared.
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// passThrottle tracks consecutive wrong app passwords for one class of
// password check. The counter is global, not per-IP. Its methods must be
// called with the AppServer's passCheckMtx held.
type passThrottle struct {
	fails     int
	lockUntil time.Time
}

// wait returns the remaining lockout duration, or 0 if a password may be tried
// now.
func (t *passThrottle) wait() time.Duration {
	if d := time.Until(t.lockUntil); d > 0 {
		return d
	}
	return 0
}

// fail records a wrong app password. Once the free-attempt budget is
// exhausted it extends a capped exponential lockout window.
func (t *passThrottle) fail() {
	t.fails++
	if n := t.fails - passFailFree; n > 0 {
		backoff := passBackoffBase << min(n-1, 20) // cap the shift well short of overflow
		if backoff <= 0 || backoff > passBackoffMax {
			backoff = passBackoffMax
		}
		t.lockUntil = time.Now().Add(backoff)
	}
}

// succeed clears the failed-password state.
func (t *passThrottle) succeed() {
	t.fails = 0
	t.lockUntil = time.Time{}
}

// passwordThrottled is returned while the password throttle is locked out.
type passwordThrottled struct{ wait time.Duration }

func (e passwordThrottled) Error() string {
	return fmt.Sprintf("too many wrong password attempts, try again in %s", e.wait.Round(time.Second))
}

// withAppPassword runs fn, which checks a caller-supplied app password, under
// the route password throttle. fn is not run while the throttle is locked out. An
// error from fn that wraps encrypt.ErrIncorrectPassword counts as a wrong
// guess and is returned as badCredentials. Other errors are not counted.
func (s *AppServer) withAppPassword(fn func() error) error {
	s.passCheckMtx.Lock()
	defer s.passCheckMtx.Unlock()
	if d := s.routeThrottle.wait(); d > 0 {
		return passwordThrottled{d}
	}
	if err := fn(); err != nil {
		if errors.Is(err, encrypt.ErrIncorrectPassword) {
			s.routeThrottle.fail()
			return badCredentials{err}
		}
		return err
	}
	s.routeThrottle.succeed()
	return nil
}

// checkAppPassword verifies a caller-supplied app password under the password
// throttle.
func (s *AppServer) checkAppPassword(pw []byte) error {
	return s.withAppPassword(func() error { return s.core.VerifyPassword(pw) })
}

// getCachedPassword retrieves the cached password for the user identified by authToken and
// presenting the specified key in their cookies.
func (s *AppServer) getCachedPassword(key []byte, authToken string) ([]byte, error) {
	s.authMtx.Lock()
	cachedPassword, ok := s.cachedPasswords[authToken]
	s.authMtx.Unlock()
	if !ok {
		// Do not include authToken here: it is a live session credential and
		// this error can reach the HTTP response body and the exportable
		// app log (see writeAPIError).
		return nil, errNoCachedPW
	}

	crypter, err := encrypt.Deserialize(key, cachedPassword.SerializedCrypter)
	if err != nil {
		return nil, fmt.Errorf("error deserializing crypter: %w", err)
	}

	pw, err := crypter.Decrypt(cachedPassword.EncryptedPass)
	if err != nil {
		return nil, fmt.Errorf("error decrypting password: %w", err)
	}

	return pw, nil
}

// getCachedPasswordUsingRequest retrieves the cached password using the information
// in the request.
func (s *AppServer) getCachedPasswordUsingRequest(r *http.Request) ([]byte, error) {
	authToken := getAuthToken(r)
	if authToken == "" {
		return nil, errNoCachedPW
	}
	pwKeyBlob, err := getPWKey(r)
	if err != nil {
		return nil, err
	}
	if pwKeyBlob == nil {
		return nil, errNoCachedPW
	}
	return s.getCachedPassword(pwKeyBlob, authToken)
}

// cacheAppPassword encrypts the app password with a random encryption key and returns the key.
// The authToken is used to lookup the encrypted password when calling getCachedPassword.
func (s *AppServer) cacheAppPassword(appPW []byte, authToken string) ([]byte, error) {
	key := encode.RandomBytes(16)
	crypter := encrypt.NewCrypter(key)
	defer crypter.Close()
	encryptedPass, err := crypter.Encrypt(appPW)
	if err != nil {
		return nil, fmt.Errorf("error encrypting password: %v", err)
	}

	s.authMtx.Lock()
	s.cachedPasswords[authToken] = &cachedPassword{
		EncryptedPass:     encryptedPass,
		SerializedCrypter: crypter.Serialize(),
	}
	s.authMtx.Unlock()
	return key, nil
}

// isPasswordCached checks if a password can be retrieved from the encrypted
// password cache using the information in the request.
func (s *AppServer) isPasswordCached(r *http.Request) bool {
	_, err := s.getCachedPasswordUsingRequest(r)
	return err == nil
}

// readNotifications reads from the Core notification channel and relays to
// websocket clients.
func (s *AppServer) readNotifications(ctx context.Context) {
	ch := s.core.NotificationFeed()
	defer ch.ReturnFeed()

	for {
		select {
		case n := <-ch.C:
			s.wsServer.Notify(notifyRoute, n)
		case <-ctx.Done():
			return
		}
	}
}

// maxRequestBody caps the size of a JSON request body readPost will accept.
// Every API request is a small form; this is sized well above the largest
// legitimate payload (mnemonic/restore forms) with headroom.
const maxRequestBody = 1 << 20 // 1 MiB

// readPost unmarshals the request body into the provided interface.
func readPost(w http.ResponseWriter, r *http.Request, thing any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			log.Debugf("request body too large: %v", err)
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		log.Debugf("Error reading request body: %v", err)
		http.Error(w, "error reading JSON message", http.StatusBadRequest)
		return false
	}
	err = json.Unmarshal(body, thing)
	if err != nil {
		// Do not log the raw body: request payloads can carry the app
		// password or a mnemonic seed, and this log is user-exportable via
		// /api/exportapplog. err already names the offending field/type.
		log.Debugf("failed to unmarshal JSON request (%d bytes): %v", len(body), err)
		http.Error(w, "failed to unmarshal JSON request", http.StatusBadRequest)
		return false
	}
	return true
}

// readEmbeddedSPAIndex reads the embedded index.html. It is a variable so
// tests, whose embedded dist holds no built page, can supply one.
var readEmbeddedSPAIndex = func() ([]byte, error) {
	return staticSiteRes.ReadFile(path.Join(site, "dist", "index.html"))
}

// serveSPAIndex serves the bundled UI index.html. Under the SPA UI, the
// page routes do not render server-side templates; they deliver the SPA
// bootstrap document and the client performs its own routing.
func (s *AppServer) serveSPAIndex(w http.ResponseWriter) {
	var data []byte
	var err error
	if s.siteDir != "" {
		// Dev-mode on-disk serving; revalidate like fileServer does.
		w.Header().Set("Cache-Control", "no-cache")
		data, err = os.ReadFile(filepath.Join(s.siteDir, "dist", "index.html"))
	} else {
		// The page is a few hundred bytes and carries no validator, so it is
		// never stored and each load gets the running build's page.
		w.Header().Set("Cache-Control", "no-store")
		data, err = readEmbeddedSPAIndex()
	}
	if err != nil {
		log.Errorf("SPA index.html read error: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html;charset=UTF-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil {
		log.Errorf("error writing SPA index.html: %v", err)
	}
}

func serveFile(w http.ResponseWriter, r *http.Request, fullFilePath string) {
	// Generate the full file system path and test for existence.
	fi, err := os.Stat(fullFilePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Deny directory listings
	if fi.IsDir() {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

	http.ServeFile(w, r, fullFilePath)
}

// embeddedETag returns the ETag of the embedded file name, computing it on
// first use and storing it in cache. The tag is weak because the compression
// middleware used under Tor changes the bytes sent; the content they decode
// to is the same.
func embeddedETag(cache *sync.Map, fsys embed.FS, name string) (string, error) {
	if tag, ok := cache.Load(name); ok {
		return tag.(string), nil
	}
	b, err := fsys.ReadFile(name)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	tag := `W/"` + hex.EncodeToString(sum[:8]) + `"`
	cache.Store(name, tag)
	return tag, nil
}

// fileServer is a file server for files in subDir. When diskDir is non-empty
// (on-disk dev override), files are read from diskDir/subDir; otherwise they are
// read from the embedded fsys at embedPrefix/subDir. The pathPrefix is stripped
// from the request path when locating the file. Embedded files are sent with
// an ETag and revalidated on each use; on-disk files are revalidated by
// modification time.
func fileServer(r chi.Router, pathPrefix, diskDir string, fsys embed.FS, embedPrefix, subDir, forceContentType string) {
	if strings.ContainsAny(pathPrefix, "{}*") {
		panic("FileServer does not permit URL parameters.")
	}

	// etags holds the ETag of each embedded file served here, keyed by its
	// path in fsys. Embedded files cannot change while the process runs, so
	// an entry never goes stale. On-disk files, which can, never use it.
	var etags sync.Map

	// Define a http.HandlerFunc to serve files but not directory indexes.
	hf := func(w http.ResponseWriter, r *http.Request) {
		// Ensure the path begins with "/".
		upath := r.URL.Path
		if strings.Contains(upath, "..") {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(upath, "/") {
			upath = "/" + upath
			r.URL.Path = upath
		}
		// Strip the path prefix and clean the path.
		upath = path.Clean(strings.TrimPrefix(upath, pathPrefix))

		// Deny directory listings (http.ServeFile recognizes index.html and
		// attempts to serve the directory contents instead).
		if strings.HasSuffix(upath, "/index.html") {
			http.NotFound(w, r)
			return
		}

		// On Windows, a common registry misconfiguration leads to
		// mime.TypeByExtension setting an incorrect type for .js files, causing
		// the browser to refuse to execute the JavaScript. The following
		// workaround may be removed when Go 1.19 becomes the minimum required
		// version: https://go-review.googlesource.com/c/go/+/406894
		// https://github.com/golang/go/issues/32350
		if forceContentType != "" {
			w.Header().Set("Content-Type", forceContentType)
		}

		// If diskDir is set, use system file system only. On-disk serving is
		// the dev iteration mode, where files change under a running server
		// and URLs carry no version, so browsers revalidate every use.
		// ServeFile's Last-Modified handling keeps unchanged files answering
		// 304, so the cost is a conditional request, not a re-download.
		if diskDir != "" {
			w.Header().Set("Cache-Control", "no-cache")
			fullFilePath := filepath.Join(diskDir, subDir, upath)
			serveFile(w, r, fullFilePath)
			return
		}

		// Use the embedded files only.
		name := path.Join(embedPrefix, subDir, upath)
		fs := http.FS(fsys) // so f is an http.File instead of fs.File
		f, err := fs.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()

		// return in case it is a directory
		stat, err := f.Stat()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if stat.IsDir() {
			http.NotFound(w, r)
			return
		}

		// Embedded files have fixed URLs in every build and no modification
		// time, so an upgraded binary must not let a browser reuse the
		// previous build's copy. The browser keeps the file but revalidates
		// it on every use against a hash of its content, and an unchanged
		// file is answered with 304.
		tag, err := embeddedETag(&etags, fsys, name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "no-cache")

		// ServeContent answers If-None-Match against the ETag set above,
		// sets Content-Length, and detects Content-Type from the extension or
		// the content when forceContentType did not set it. The zero modtime
		// keeps it from sending Last-Modified.
		http.ServeContent(w, r, upath, time.Time{}, f)
	}

	// For the chi.Mux, make sure a path that ends in "/" and append a "*".
	muxRoot := pathPrefix
	if pathPrefix != "/" && pathPrefix[len(pathPrefix)-1] != '/' {
		r.Get(pathPrefix, http.RedirectHandler(pathPrefix+"/", http.StatusMovedPermanently).ServeHTTP)
		muxRoot += "/"
	}
	muxRoot += "*"

	// Mount the http.HandlerFunc on the pathPrefix.
	r.Get(muxRoot, hf)
}

// writeJSON marshals the provided interface and writes the bytes to the
// ResponseWriter. The response code is assumed to be StatusOK.
func writeJSON(w http.ResponseWriter, thing any) {
	writeJSONWithStatus(w, thing, http.StatusOK)
}

// writeJSONWithStatus writes marshals the provided interface and writes the bytes to the
// ResponseWriter with the specified response code.
func writeJSONWithStatus(w http.ResponseWriter, thing any, code int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	b, err := json.Marshal(thing)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		log.Errorf("JSON encode error: %v", err)
		return
	}
	w.WriteHeader(code)
	_, err = w.Write(append(b, byte('\n')))
	if err != nil {
		log.Errorf("Write error: %v", err)
	}
}

func folderExists(fp string) bool {
	stat, err := os.Stat(fp)
	return err == nil && stat.IsDir()
}

// userAppVersion is a template function that returns the user-facing
// application version, which is the full version without the build metadata. If
// semVerOnly is true, it returns the version without the pre-release tag. The
// full version is expected to be in the format
// "MAJOR.MINOR.PATCH[-PRE-RELEASE][+BUILD-METADATA]". For example,
// "1.0.4-pre+4ba3fd93b" would return "1.0.4-pre" if semVerOnly is false, and
// "1.0.4" if semVerOnly is true.
func userAppVersion(fullVersion string, semVerOnly bool) string {
	major, minor, patch, pre, _, err := version.ParseSemVer(fullVersion) // validate the version format
	if err != nil {
		log.Errorf("Invalid version %q: %v", fullVersion, err)
		return fullVersion // return the full version as is
	}

	if semVerOnly {
		return fmt.Sprintf("%d.%d.%d", major, minor, patch)
	}

	return fmt.Sprintf("%d.%d.%d-%s", major, minor, patch, pre)
}

// chiLogger is an adaptor around util.Logger that satisfies
// chi/middleware.LoggerInterface for chi's DefaultLogFormatter.
type chiLogger struct {
	util.Logger
}

func (l *chiLogger) Print(v ...any) {
	l.Trace(v...)
}
