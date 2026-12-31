// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA (Burrow) lending through RHEA's cross-chain multichain accounts
// (MCAs). The protocol layer is wallet/rhea; this file holds the lending
// engine's read path: identity derivation at login, account discovery,
// market and account views, and the admission gate that decides whether a
// relayer business may be signed.
//
// Conclusions that something did not happen are drawn only from finalized
// chain evidence read at a named final block: an RPC failure is never
// absence, and the admission gate stays closed whenever its evidence is
// missing or incomplete. NEAR RPC responses are unauthenticated, so this
// evidence trusts the answering endpoint.

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

const (
	// rheaRefreshInterval is the cadence of background discovery and nonce
	// verification while logged in.
	rheaRefreshInterval = 5 * time.Minute
	// rheaPokeInterval throttles refreshes requested by views.
	rheaPokeInterval = 30 * time.Second
	// rheaHistoryPageSize is the relayer history page size.
	rheaHistoryPageSize = 50
	// rheaMaxWalkExecs bounds the relayer-submitted records one nonce walk
	// reads from the chain, one transaction status each. Supply records
	// cost no chain read and count only toward rheaMaxHistoryRecords, which
	// bounds the records of every type a walk receives, and
	// rheaMaxHistoryPages the pages it requests. A history longer than these
	// leaves recovery admission unresolved rather than walking without
	// limit.
	rheaMaxWalkExecs      = 2000
	rheaMaxHistoryRecords = 10000
	rheaMaxHistoryPages   = rheaMaxHistoryRecords / rheaHistoryPageSize
	// rheaWindowMargin pads the signature window. Earlier signatures are
	// considered admissible until a final block is this much past the
	// first-seen time plus rhea.MaxDeadlineWindow.
	rheaWindowMargin = 2 * time.Minute
	// rheaEVMSeedAssetID selects the EVM asset seed, the seed behind every
	// EVM wallet and the lending identity.
	rheaEVMSeedAssetID = 60
	// rheaLookupWriteInterval limits how often an account record's
	// LastLookup is re-written.
	rheaLookupWriteInterval = 10 * time.Minute
)

// Discovery statuses.
const (
	// RheaFound: exactly one MCA is bound to the identities.
	RheaFound = "found"
	// RheaNone: every account manager returned null for every identity.
	RheaNone = "none"
	// RheaUnavailable: at least one lookup failed, so absence (or a second
	// account) cannot be ruled out.
	RheaUnavailable = "unavailable"
	// RheaMultiple: more than one MCA is bound to the identities. Signing
	// is blocked.
	RheaMultiple = "multiple"
)

// RheaTestConfig points the lending engine at a non-mainnet deployment,
// such as a simnet mock. It is ignored on mainnet, where the pinned
// deployment and default endpoints are always used. Without it the engine
// is disabled on every other network.
type RheaTestConfig struct {
	Deployment        *rhea.Deployment
	RPCEndpoints      []string
	ArchivalEndpoints []string
	// RelayerURL overrides Deployment.RelayerAPI.
	RelayerURL string
}

// rheaChain is the NEAR access the engine needs.
type rheaChain interface {
	rhea.Viewer
	// CallFunctionQuorum runs a view at a named block on every configured
	// endpoint and returns the answering endpoints' results; fewer than two
	// answering endpoints fail the call (see nearrpc.Client.CallQuorum).
	// The caller requires every result to agree.
	CallFunctionQuorum(ctx context.Context, contractID, method string, args []byte, blockHash string) ([]*rhea.ViewResult, error)
	FinalBlock(ctx context.Context) (*nearrpc.BlockHeader, error)
	BlockByHash(ctx context.Context, blockHash string) (*nearrpc.BlockHeader, error)
	// BlockByHashQuorum reads a block header from every configured
	// endpoint and returns the answering endpoints' headers, under the same
	// quorum as CallFunctionQuorum.
	BlockByHashQuorum(ctx context.Context, blockHash string) ([]*nearrpc.BlockHeader, error)
	ViewAccount(ctx context.Context, accountID, blockHash string) (*nearrpc.AccountView, error)
	TxStatus(ctx context.Context, txHash, senderID, waitUntil string) (json.RawMessage, error)
	// TxUnknownEverywhere reports whether every regular and archival
	// endpoint answers UNKNOWN_TRANSACTION for txHash; any other answer or
	// failure reports false (see nearrpc.ViewClient.TxUnknownEverywhere).
	TxUnknownEverywhere(ctx context.Context, txHash, senderID string) bool
}

// nearRheaChain adapts a nearrpc.ViewClient to rheaChain.
type nearRheaChain struct {
	*nearrpc.ViewClient
}

// CallFunction satisfies rhea.Viewer.
func (c nearRheaChain) CallFunction(ctx context.Context, contractID, method string, args []byte, blockHash string) (*rhea.ViewResult, error) {
	res, err := c.ViewClient.CallFunction(ctx, contractID, method, args, blockHash)
	if err != nil {
		return nil, err
	}
	return &rhea.ViewResult{Result: res.Result, BlockHeight: res.BlockHeight, BlockHash: res.BlockHash}, nil
}

// CallFunctionQuorum satisfies rheaChain.
func (c nearRheaChain) CallFunctionQuorum(ctx context.Context, contractID, method string, args []byte, blockHash string) ([]*rhea.ViewResult, error) {
	res, err := c.ViewClient.CallFunctionQuorum(ctx, contractID, method, args, blockHash)
	if err != nil {
		return nil, err
	}
	out := make([]*rhea.ViewResult, len(res))
	for i, r := range res {
		out[i] = &rhea.ViewResult{Result: r.Result, BlockHeight: r.BlockHeight, BlockHash: r.BlockHash, Endpoint: r.Endpoint}
	}
	return out, nil
}

// rheaHistory is the relayer history source.
type rheaHistory interface {
	History(ctx context.Context, mcaID string, page, size int) (*rhea.HistoryPage, error)
}

// rheaIdentity is a public lending identity of one derivation version.
type rheaIdentity struct {
	Version  rhea.DerivationVersion
	Identity rhea.Identity
}

// setRheaIdentities derives the public lending identities of every
// supported derivation version from the decrypted app seed. Called at
// login; a seed restore reaches it through the first login.
func (c *Core) setRheaIdentities(appSeed []byte) {
	evmSeed, evmPass := AssetSeedAndPass(rheaEVMSeedAssetID, appSeed)
	encode.ClearBytes(evmPass)
	defer encode.ClearBytes(evmSeed)
	ids := make([]rheaIdentity, 0, len(rhea.DerivationVersions))
	for _, v := range rhea.DerivationVersions {
		id, err := rhea.DeriveIdentity(v, evmSeed)
		if err != nil {
			c.log.Errorf("Error deriving lending identity version %d: %v", v, err)
			continue
		}
		ids = append(ids, rheaIdentity{Version: v, Identity: id})
	}
	c.rheaIDs.Store(&ids)
}

// clearRheaIdentities forgets the lending identities at logout.
func (c *Core) clearRheaIdentities() {
	c.rheaIDs.Store(nil)
}

// rheaIdentities returns the lending identities, or nil when logged out.
func (c *Core) rheaIdentities() []rheaIdentity {
	if ids := c.rheaIDs.Load(); ids != nil {
		return *ids
	}
	return nil
}

// rheaEngine runs RHEA lending.
type rheaEngine struct {
	// halt stops the background loop startRheaEngine began and waits for
	// it (see stop).
	halt    func()
	log     util.Logger
	dep     *rhea.Deployment
	chain   rheaChain
	reader  *rhea.Reader
	history rheaHistory
	// rates serves the display rates (RheaRates); nil leaves them
	// unavailable.
	rates      *rheaRates
	db         db.DB
	identities func() []rheaIdentity
	now        func() time.Time

	// acctMtx serializes read-modify-write of account records.
	acctMtx sync.Mutex

	// gate holds the execute approvals and answers (rhea-approval.go).
	gate rheaGate
	// opSeq counts the operations execute calls stored in this process.
	// It is guarded by opMtx.
	opSeq uint64

	walkMtx   sync.Mutex
	lastWalks map[string]*RheaWalk // by MCA
	// walkDelays are the walks' back-offs, by MCA, under walkMtx.
	walkDelays map[string]*rheaWalkDelay

	trigger   chan struct{}
	pokeMtx   sync.Mutex
	lastPoked time.Time
	// pokeTrailing is set while a trailing refresh is scheduled.
	pokeTrailing bool

	// viewed is set once the account view is requested this session. See
	// engaged.
	viewed atomic.Bool

	// Supply and operation polling (rhea-supply.go). c is nil in engines
	// built for read-path tests.
	c         *Core
	submitter rheaSubmitter // nil when the relayer is unavailable
	oneClick  func() (*intentsEngine, error)
	// tickerRates returns Caribou's fresh USD rates by normalized ticker,
	// the wallet's ticker rates; nil when no rates are available.
	tickerRates func() map[string]float64
	notify      func(Notification)
	opMtx       sync.Mutex // serializes read-modify-write of operation records
	opTrigger   chan struct{}

	attrMtx   sync.Mutex
	attrNext  map[string]time.Time     // by operation ID: next attribution attempt
	attrDelay map[string]time.Duration // by operation ID: current backoff
	// submitting holds the operations with a relayer submission in flight
	// (claimSubmit).
	submitting map[string]bool

	heightMtx sync.Mutex
	heights   map[string]uint64 // block hash -> height (blockHeight)

	// readingMtx serializes the read-modify-write of reading records and
	// counting periods (rhea-reading.go).
	readingMtx sync.Mutex
	// marketOpen is each market's deposit flag at the last reading, to
	// notice a paused market reopening.
	marketMtx  sync.Mutex
	marketOpen map[string]bool
	// marketHeight is the block of each market's last noted flag.
	marketHeight map[string]uint64
	// summaryRev is the lending revision of the last summary note sent.
	summaryRev atomic.Uint64
	// afterSnapshot, set only by tests, runs in RheaPortfolio between the
	// lending snapshot and the balance copy.
	afterSnapshot func()
	// beforeSplit, set only by tests, runs at the start of splitAtSigning.
	beforeSplit func()
	// beforeApprove, set only by tests, runs as a preview starts to
	// register its approval, before it lists the operations.
	beforeApprove func()
}

func newRheaEngine(log util.Logger, dep *rhea.Deployment, chain rheaChain, history rheaHistory, store db.DB, identities func() []rheaIdentity) *rheaEngine {
	return &rheaEngine{
		log:        log,
		dep:        dep,
		chain:      chain,
		reader:     rhea.NewReader(chain, dep),
		history:    history,
		db:         store,
		identities: identities,
		now:        time.Now,
		lastWalks:  make(map[string]*RheaWalk),
		walkDelays: make(map[string]*rheaWalkDelay),
		trigger:    make(chan struct{}, 1),
		opTrigger:  make(chan struct{}, 1),
		attrNext:   make(map[string]time.Time),
		attrDelay:  make(map[string]time.Duration),
		submitting: make(map[string]bool),
		oneClick:   func() (*intentsEngine, error) { return nil, errors.New("cross-chain swap engine not available") },
		notify:     func(Notification) {},
	}
}

// startRheaEngine launches the lending engine. On mainnet it uses the
// pinned deployment; elsewhere only a test configuration enables it.
// Failure disables lending for the session but is not fatal to Core.
func (c *Core) startRheaEngine(ctx context.Context) {
	logger := c.log.SubLogger("RHEA")
	dep, rpcEps, archEps, relayerURL := rhea.Mainnet, []string(nil), []string(nil), rhea.Mainnet.RelayerAPI
	tc := c.cfg.RheaTest
	switch {
	case c.net == util.Mainnet:
		if tc != nil {
			// An injected deployment or endpoint on mainnet would let a
			// configuration file redirect what the engine treats as
			// finalized evidence.
			logger.Warnf("Ignoring RHEA test configuration on mainnet")
		}
	case tc == nil || tc.Deployment == nil || len(tc.RPCEndpoints) == 0:
		logger.Infof("RHEA lending disabled: no deployment on %s", c.net)
		return
	default:
		dep, rpcEps, archEps = tc.Deployment, tc.RPCEndpoints, tc.ArchivalEndpoints
		relayerURL = dep.RelayerAPI
		if tc.RelayerURL != "" {
			relayerURL = tc.RelayerURL
		}
	}
	view, err := nearrpc.NewViewClient(&nearrpc.ViewClientConfig{
		Net:               c.net,
		Endpoints:         rpcEps,
		ArchivalEndpoints: archEps,
		TorProxy:          c.cfg.TorProxy,
	}, logger.SubLogger("NEAR"))
	if err != nil {
		logger.Errorf("Error creating NEAR view client: %v", err)
		return
	}
	relayer := rhea.NewRelayerClient(relayerURL, c.cfg.TorProxy, logger.SubLogger("RELAYER"))
	eng := newRheaEngine(logger, dep, nearRheaChain{view}, relayer, c.db, c.rheaIdentities)
	eng.rates = newRheaRates(rhea.NewPoolHistoryClient(dep.HistoryAPI, c.cfg.TorProxy), nearArchive{view})
	eng.c, eng.oneClick, eng.notify, eng.submitter = c, c.intentsEngine, c.notify, relayer
	eng.tickerRates = func() map[string]float64 { return c.tickerConversions(c.fiatConversions()) }
	c.rheaEng.Store(eng)
	logger.Infof("RHEA lending engine started: account manager %s, Burrow %s", dep.AccountManager, dep.Burrow)

	engCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	eng.halt = func() {
		cancel()
		<-done
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer close(done)
		eng.run(engCtx)
	}()
}

// stop ends a started engine's background loop and waits for it to exit.
// An engine that was never started has nothing to stop.
func (e *rheaEngine) stop() {
	if e.halt != nil {
		e.halt()
	}
}

// rheaEngine returns the running engine, or an error if lending is
// unavailable this session.
func (c *Core) rheaEngine() (*rheaEngine, error) {
	if eng, ok := c.rheaEng.Load().(*rheaEngine); ok {
		return eng, nil
	}
	return nil, errors.New("RHEA lending is not available")
}

// run refreshes discovery and nonce verification on a timer and when
// poked, and polls active operations. The operation ticker is parked while
// no operation is active; pokeOps resumes it.
func (e *rheaEngine) run(ctx context.Context) {
	ticker := time.NewTicker(rheaRefreshInterval)
	defer ticker.Stop()
	opTicker := time.NewTicker(rheaOpPollInterval)
	defer opTicker.Stop()
	if active, loaded := e.pollOps(ctx); loaded && active == 0 {
		opTicker.Stop()
	}
	for {
		select {
		case <-ticker.C:
			e.refresh(ctx)
		case <-e.trigger:
			e.refresh(ctx)
		case <-opTicker.C:
			if active, loaded := e.pollOps(ctx); loaded && active == 0 {
				opTicker.Stop()
			}
		case <-e.opTrigger:
			opTicker.Reset(rheaOpPollInterval)
			e.pollOps(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// pokeOps nudges the operation poller without waiting for the next tick.
func (e *rheaEngine) pokeOps() {
	select {
	case e.opTrigger <- struct{}{}:
	default:
	}
}

// poke requests a refresh, at most once per rheaPokeInterval. A poke inside
// the interval schedules one trailing refresh at its end, so the last
// change is never dropped.
func (e *rheaEngine) poke() {
	e.pokeMtx.Lock()
	if wait := rheaPokeInterval - e.now().Sub(e.lastPoked); wait > 0 {
		if !e.pokeTrailing {
			e.pokeTrailing = true
			time.AfterFunc(wait, func() {
				e.pokeMtx.Lock()
				e.pokeTrailing = false
				e.pokeMtx.Unlock()
				e.poke()
			})
		}
		e.pokeMtx.Unlock()
		return
	}
	e.lastPoked = e.now()
	e.pokeMtx.Unlock()
	select {
	case e.trigger <- struct{}{}:
	default:
	}
}

// storeOp stores an operation. Every store goes through it: one that is no
// longer open is stamped with the time it was first recorded as ended, and
// each store queues a refresh and a summary note.
func (e *rheaEngine) storeOp(op *RheaOp) error {
	// EndedAt is compared with wallet balance stamps, which are local
	// wall-clock times.
	stamped := op.EndedAt == nil && !opOpen(op)
	if stamped {
		now := time.Now()
		op.EndedAt = &now
	}
	if err := e.db.StoreRheaOp(op); err != nil {
		if stamped {
			op.EndedAt = nil
		}
		return err
	}
	e.poke()
	e.notifySummary()
	return nil
}

// RheaAppFee is Caribou's application fee within a swap, from the quote's
// entry for Caribou's fee recipient alone: its rate, and its part of the
// swap's input in the input's units and in the quote's dollars. It is
// included in the swap's cost, not added to it.
type RheaAppFee struct {
	Bps    int    `json:"bps"`
	Amount string `json:"amount"`
	USD    string `json:"usd,omitempty"`
}

// caribouAppFee returns Caribou's entry among a quote's application fees,
// sized on the swap's input amount and its dollar value, or nil when the
// quote has no entry for Caribou's recipient. Other entries are never
// counted.
func caribouAppFee(fees []intents.AppFee, amountIn *big.Int, amountInUSD string) *RheaAppFee {
	if intentsFeeRecipient == "" || amountIn == nil {
		return nil
	}
	for _, f := range fees {
		if !strings.EqualFold(f.Recipient, intentsFeeRecipient) || f.Fee <= 0 {
			continue
		}
		bps := big.NewInt(int64(f.Fee))
		fee := &RheaAppFee{
			Bps:    f.Fee,
			Amount: new(big.Int).Quo(new(big.Int).Mul(amountIn, bps), big.NewInt(10_000)).String(),
		}
		if usd, ok := new(big.Rat).SetString(amountInUSD); ok && usd.Sign() > 0 {
			fee.USD = usd.Mul(usd, big.NewRat(int64(f.Fee), 10_000)).FloatString(4)
		}
		return fee
	}
	return nil
}

// RheaNetworkFee is the wallet's own estimate of the network fee for a
// deposit, in the atoms of the asset that pays it (the parent chain's for
// a token), with its dollar value at the fiat rate. It includes opening a
// token account where the network may need one (Solana).
type RheaNetworkFee struct {
	AssetID uint32 `json:"assetID"`
	Amount  uint64 `json:"amount"`
	USD     string `json:"usd,omitempty"`
}

// engaged reports whether background lending work is warranted: the
// account view was opened this session, this installation has recorded an
// account for one of the identities, or it has stored a lending operation
// for one of them, in any state. A first supply that finishes before
// discovery records the account leaves only its operation behind, and its
// money must still be read after a restart. Discovery sends the identity
// (the EVM address) to NEAR RPC providers, so a wallet that never uses
// lending makes no lending requests.
func (e *rheaEngine) engaged(ids []rheaIdentity) (bool, error) {
	if e.viewed.Load() {
		return true, nil
	}
	// A restore looks for a lending account until the lookup settles.
	if l, err := e.db.RheaLookup(); err != nil {
		e.log.Errorf("Error loading the lending lookup flag: %v", err)
		return false, err
	} else if l != nil && l.Pending {
		return true, nil
	}
	for _, id := range ids {
		_, err := e.db.RheaAccount(e.dep.AccountManager, uint32(id.Version), string(id.Identity))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, db.ErrRheaAccountNotFound) {
			e.log.Errorf("Error loading the lending account record: %v", err)
			return false, err
		}
	}
	ops, err := e.db.RheaOps()
	if err != nil {
		e.log.Errorf("Error loading lending operations: %v", err)
		return false, err
	}
	for _, op := range ops {
		for _, id := range ids {
			if op.Identity == string(id.Identity) {
				return true, nil
			}
		}
	}
	return false, nil
}

// refresh discovers the account, settles a pending restore lookup,
// advances the nonce checkpoint, and reads the account's positions.
func (e *rheaEngine) refresh(ctx context.Context) {
	ids := e.identities()
	if len(ids) == 0 {
		return
	}
	if engaged, err := e.engaged(ids); err != nil || !engaged {
		return
	}
	e.markSourceBalances()
	e.recordPendingSplits()
	fetchStart := time.Now()
	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		e.log.Meter("final-block", 10*time.Minute).Warnf("Error reading the final block: %v", err)
		return
	}
	disc := e.discover(ctx, ids, block.Hash)
	if disc.Status != RheaFound {
		e.settleLookup(ctx, ids, disc, block, nil)
		return
	}
	acct, err := e.recordAccount(disc.found, block)
	if err != nil {
		e.log.Errorf("Error recording the lending account: %v", err)
		e.settleLookup(ctx, ids, &rheaDiscovery{Status: RheaUnavailable}, block, err)
		return
	}
	e.settleLookup(ctx, ids, disc, block, nil)
	nonce, _, err := e.reader.Nonce(ctx, acct.MCA, block.Hash)
	if err != nil {
		e.log.Meter("nonce", 10*time.Minute).Warnf("Error reading the MCA nonce: %v", err)
		return
	}
	if acct, err = e.assumeGap(acct, nonce, block); err != nil {
		e.log.Errorf("Error taking the gap assumption for %s: %v", acct.MCA, err)
		return
	}
	if acct.VerifiedBelow < nonce && e.walkDue(acct.MCA, nonce, acct.VerifiedBelow) {
		err = e.walkNonces(ctx, acct, nonce)
		// The walk advances the stored checkpoint.
		if fresh, err := e.db.RheaAccount(acct.AccountManager, acct.DerivationVersion, acct.Identity); err == nil {
			acct = fresh
		}
		walk := &RheaWalk{At: e.now()}
		retry := e.walkDone(acct.MCA, nonce, acct.VerifiedBelow, err)
		if err != nil {
			walk.Error = err.Error()
			walk.RetryAt = &retry
			e.log.Infof("Recovery admission for %s unresolved: %v (next try at %s)", acct.MCA, err, retry.Format(time.RFC3339))
		}
		e.walkMtx.Lock()
		e.lastWalks[acct.MCA] = walk
		e.walkMtx.Unlock()
	}
	if acct, err = e.noteGap(acct, nonce, block); err != nil {
		e.log.Errorf("Error recording the nonce gap for %s: %v", acct.MCA, err)
	}
	rb := rheaBlock(block)
	rb.FetchStart = fetchStart
	e.takeReadings(ctx, acct, rb, nonce, "")
}

// settleLookup carries a pending restore lookup forward from a discovery:
// found clears the flag once the account is recorded (the caller records it
// first); none clears it only at a recent final block, when a quorum of
// endpoints corroborates the absence for every identity at it; more than one account
// is stored as its own state; anything else leaves the flag set. recErr is
// the error recording a found account, if any.
func (e *rheaEngine) settleLookup(ctx context.Context, ids []rheaIdentity, disc *rheaDiscovery, block *nearrpc.BlockHeader, recErr error) {
	l, err := e.db.RheaLookup()
	if err != nil {
		e.log.Errorf("Error loading the lending lookup flag: %v", err)
		return
	}
	if l == nil || !l.Pending {
		return
	}
	keep := func(status, why string) {
		if l.Status == status && l.Error == why {
			return
		}
		l.Status, l.Error = status, why
		if err := e.db.SetRheaLookup(l); err != nil {
			e.log.Errorf("Error storing the lending lookup flag: %v", err)
		}
		e.notifySummary()
	}
	clear := func(what string) {
		if err := e.db.SetRheaLookup(nil); err != nil {
			e.log.Errorf("Error clearing the lending lookup flag: %v", err)
			return
		}
		e.log.Infof("Restore lookup finished: %s", what)
		e.notifySummary()
	}
	switch disc.Status {
	case RheaFound:
		if recErr != nil {
			keep(db.RheaLookupUnavailable, recErr.Error())
			return
		}
		clear("lending account " + disc.found.MCA + " found")
	case RheaNone:
		// An old block can't show that no account exists now: the absence
		// counts only at a final block whose time is recent, by the check
		// admission uses.
		skew := e.now().Sub(block.Timestamp)
		if skew < 0 {
			skew = -skew
		}
		if skew > rhea.MaxClockSkew {
			keep(db.RheaLookupUnavailable, fmt.Sprintf("the final block is %s from local time", skew.Round(time.Second)))
			return
		}
		for _, id := range ids {
			if err := e.corroborateNoMCA(ctx, id.Identity, block.Hash); err != nil {
				keep(db.RheaLookupUnavailable, err.Error())
				return
			}
		}
		clear("no lending account")
	case RheaMultiple:
		keep(db.RheaLookupMultiple, "more than one lending account is bound to this wallet")
	default:
		var why string
		for _, b := range disc.Bindings {
			if b.Error != "" {
				why = b.Error
				break
			}
		}
		keep(db.RheaLookupUnavailable, why)
	}
}

// RheaBinding is the result of looking up one identity on one account
// manager.
type RheaBinding struct {
	Version        uint32 `json:"version"`
	Identity       string `json:"identity"`
	AccountManager string `json:"accountManager"`
	// Status is RheaFound, RheaNone, or RheaUnavailable.
	Status string `json:"status"`
	MCA    string `json:"mca,omitempty"`
	Error  string `json:"error,omitempty"`
}

type rheaDiscovery struct {
	Status   string
	Bindings []*RheaBinding
	found    *RheaBinding // set when Status is RheaFound
}

// discover looks every identity up on every known account manager at a
// final block.
func (e *rheaEngine) discover(ctx context.Context, ids []rheaIdentity, blockHash string) *rheaDiscovery {
	d := &rheaDiscovery{}
	var found []*RheaBinding
	unavailable := false
	for _, am := range []string{e.dep.AccountManager} {
		for _, id := range ids {
			b := &RheaBinding{Version: uint32(id.Version), Identity: string(id.Identity), AccountManager: am}
			mca, _, err := e.reader.MCAByWallet(ctx, id.Identity, blockHash)
			switch {
			case err != nil:
				b.Status, b.Error = RheaUnavailable, err.Error()
				unavailable = true
			case mca == "":
				b.Status = RheaNone
			default:
				b.Status, b.MCA = RheaFound, mca
				found = append(found, b)
			}
			d.Bindings = append(d.Bindings, b)
		}
	}
	switch {
	case len(found) > 1:
		d.Status = RheaMultiple
	case unavailable:
		d.Status = RheaUnavailable
	case len(found) == 1:
		d.Status, d.found = RheaFound, found[0]
	default:
		d.Status = RheaNone
	}
	return d
}

// recordAccount returns the account record for a found binding, creating
// it with the given block as first-seen when this installation has not seen
// the binding before. A stored record for a different MCA is replaced: its
// first-seen time and checkpoint belong to the other account.
func (e *rheaEngine) recordAccount(b *RheaBinding, block *nearrpc.BlockHeader) (*db.RheaAccount, error) {
	e.acctMtx.Lock()
	defer e.acctMtx.Unlock()
	a, err := e.db.RheaAccount(b.AccountManager, b.Version, b.Identity)
	switch {
	case errors.Is(err, db.ErrRheaAccountNotFound):
		a = nil
	case err != nil:
		return nil, err
	}
	if a != nil && a.MCA != b.MCA {
		e.log.Warnf("Identity %s is now bound to %s, not %s; starting a new account record", b.Identity, b.MCA, a.MCA)
		a = nil
	}
	now := e.now()
	if a != nil && now.Sub(a.LastLookup) < rheaLookupWriteInterval {
		return a, nil
	}
	if a == nil {
		a = &db.RheaAccount{
			AccountManager:    b.AccountManager,
			Identity:          b.Identity,
			DerivationVersion: b.Version,
			MCA:               b.MCA,
			FirstSeenHeight:   block.Height,
			FirstSeenHash:     block.Hash,
			FirstSeenTime:     block.Timestamp,
		}
		e.log.Infof("Lending account %s first seen at block %d", b.MCA, block.Height)
	}
	a.LastLookup = now
	if err := e.db.StoreRheaAccount(a); err != nil {
		return nil, err
	}
	return a, nil
}

// rheaWindowOpens is the chain time after which no business signed before
// the account's first sight can be admitted (rhea.MaxDeadlineWindow), with
// a margin: the admission gate's signature window.
func rheaWindowOpens(acct *db.RheaAccount) time.Time {
	return acct.FirstSeenTime.Add(rhea.MaxDeadlineWindow + rheaWindowMargin)
}

// rheaGapWait is how long a gap's nonce must hold still before the gap is
// assumed: the signature window with its margin, as after a first sight.
const rheaGapWait = rhea.MaxDeadlineWindow + rheaWindowMargin

// pendingOn reports whether a business of this installation on the MCA
// may still be admitted (gate step 1).
func (e *rheaEngine) pendingOn(mca string) (bool, error) {
	ops, err := e.db.RheaOps()
	if err != nil {
		return false, fmt.Errorf("error loading lending operations: %w", err)
	}
	for _, op := range ops {
		if op.MCA == mca && db.RheaPendingBusinessStates[op.State] {
			return true, nil
		}
	}
	return false, nil
}

// assumeGap takes the gap assumption at the final block where the MCA's
// nonce was read: when the gap the account waits on (GapSince) has the same
// nonce, the nonce has held still for the signature window with its margin
// since then, and no business of this installation on the MCA may still be
// admitted, every business admitted below the nonce is taken as complete
// without finding its exec, and the checkpoint moves to the nonce.
//
// Every assumed nonce was then consumed at least the window before this
// block, so the receipts of its business have run, and no signature this
// installation didn't make, signed before the nonce last moved, can still
// be admitted. A restore waits from its first sight, and a gap another
// installation makes waits from when it was seen. Only this block is read:
// a wallet that comes back long after the gap assumes it at its next
// refresh. It returns the account record as it then stands.
func (e *rheaEngine) assumeGap(acct *db.RheaAccount, nonce uint64, block *nearrpc.BlockHeader) (*db.RheaAccount, error) {
	gap := acct.GapSince
	if gap == nil || gap.Nonce != nonce || acct.VerifiedBelow >= nonce || block.Timestamp.Before(gap.Time.Add(rheaGapWait)) {
		return acct, nil
	}
	pending, err := e.pendingOn(acct.MCA)
	if err != nil || pending {
		return acct, err
	}
	e.acctMtx.Lock()
	defer e.acctMtx.Unlock()
	a, err := e.db.RheaAccount(acct.AccountManager, acct.DerivationVersion, acct.Identity)
	if err != nil {
		return acct, err
	}
	if a.MCA != acct.MCA {
		return acct, fmt.Errorf("account record now names %s", a.MCA)
	}
	if a.GapSince == nil || !sameGap(a.GapSince, gap) || a.VerifiedBelow >= nonce {
		return a, nil
	}
	a.AssumedBelow, a.AssumedHeight = nonce, block.Height
	a.VerifiedBelow = nonce
	a.GapSince = nil
	if err := e.db.StoreRheaAccount(a); err != nil {
		return acct, err
	}
	e.log.Infof("Nonce gap: nonces below %d on %s taken as complete without their execs (block %d, unchanged since block %d)",
		nonce, a.MCA, block.Height, gap.Height)
	// A walk that failed before the assumption no longer describes the
	// account.
	e.walkMtx.Lock()
	delete(e.lastWalks, a.MCA)
	delete(e.walkDelays, a.MCA)
	e.walkMtx.Unlock()
	return a, nil
}

// sameGap reports whether two records name one gap. Its time is compared as
// an instant: two decodes of a time stored with an offset other than the
// local one each make a zone of their own.
func sameGap(a, b *db.RheaGap) bool {
	return a.Nonce == b.Nonce && a.Height == b.Height && a.Time.Equal(b.Time)
}

// noteGap records, after the walk, the gap the account then waits on: the
// nonces below the one read that the walk has not verified, with no
// business of this installation on the MCA that may still be admitted. A
// gap is recorded at the final block where it is first seen, and again
// whenever a later refresh reads a different nonce, which restarts the
// wait. A gap the walk closed is cleared. While a business of this
// installation may still be admitted, a recorded gap is kept as it is and
// none is recorded. It returns the account record as it then stands.
func (e *rheaEngine) noteGap(acct *db.RheaAccount, nonce uint64, block *nearrpc.BlockHeader) (*db.RheaAccount, error) {
	open := acct.VerifiedBelow < nonce
	if open && acct.GapSince != nil && acct.GapSince.Nonce == nonce || !open && acct.GapSince == nil {
		return acct, nil
	}
	if open {
		pending, err := e.pendingOn(acct.MCA)
		if err != nil || pending {
			return acct, err
		}
	}
	e.acctMtx.Lock()
	defer e.acctMtx.Unlock()
	a, err := e.db.RheaAccount(acct.AccountManager, acct.DerivationVersion, acct.Identity)
	if err != nil {
		return acct, err
	}
	if a.MCA != acct.MCA {
		return acct, fmt.Errorf("account record now names %s", a.MCA)
	}
	if a.VerifiedBelow >= nonce {
		if a.GapSince == nil {
			return a, nil
		}
		a.GapSince = nil
	} else {
		if a.GapSince != nil && a.GapSince.Nonce == nonce {
			return a, nil
		}
		// In UTC, so that every decode of the record names one zone.
		a.GapSince = &db.RheaGap{Nonce: nonce, Height: block.Height, Time: block.Timestamp.UTC()}
		e.log.Infof("Nonce gap on %s: nonces %d to %d not verified at block %d; assumed if the nonce holds still until %s (chain time)",
			a.MCA, a.VerifiedBelow, nonce-1, block.Height, block.Timestamp.Add(rheaGapWait).UTC().Format(time.RFC3339))
	}
	if err := e.db.StoreRheaAccount(a); err != nil {
		return acct, err
	}
	return a, nil
}

// rheaExec is an executed business found for a nonce.
type rheaExec struct {
	txHash   string
	complete error // nil when the receipt tree is final and fully reported
}

// walkNonces verifies, from the relayer history, that every business the
// MCA admitted with a nonce in [acct.VerifiedBelow, nonce) is complete: an
// exec on the MCA carrying that nonce, whose transaction is final with
// every receipt reported and known. The checkpoint advances over the
// contiguous verified prefix and is persisted. It returns an error naming
// the first nonce it could not verify; recovery admission then stays
// unresolved. A nonce consumed outside the relayer leaves a gap and is
// reported the same way, and two executed businesses claiming one nonce
// (which the one-nonce-per-exec assumption rules out) stop the walk. An
// exec of a business signed by one of this wallet's identities that matches
// no local operation is recorded on the account (RheaAccount.ForeignExecs)
// without closing the gate.
func (e *rheaEngine) walkNonces(ctx context.Context, acct *db.RheaAccount, nonce uint64) error {
	from := acct.VerifiedBelow
	if from >= nonce {
		return nil
	}
	found := make(map[uint64]*rheaExec)
	var execs []*rheaAdmitted // admitted businesses with needed nonces
	var fetchErrs []string
	allComplete := func() bool {
		for n := from; n < nonce; n++ {
			if found[n] == nil || found[n].complete != nil {
				return false
			}
		}
		return true
	}
	// The walk stops early only once every needed nonce has final, complete
	// evidence and an exec below the checkpoint has been seen: history is
	// newest first, and a second exec claiming a needed nonce would appear
	// before older ones. A walk from zero has nothing below and reads the
	// whole history. The relayer's pagination is
	// untrusted: relayer-submitted records are bounded by rheaMaxWalkExecs,
	// records of every type and pages by their own bounds, regardless of the
	// reported page count, and a page with no new records ends the reading.
	seenBelow := false
	done := func() bool { return seenBelow && allComplete() }
	var stopped error // why reading ended before the history did
	received, relayed := 0, 0
	seen := make(map[string]bool)
read:
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if page > rheaMaxHistoryPages {
			stopped = fmt.Errorf("history exceeds %d pages", rheaMaxHistoryPages)
			break
		}
		hp, err := e.history.History(ctx, acct.MCA, page, rheaHistoryPageSize)
		if err != nil {
			return fmt.Errorf("relayer history unavailable: %w", err)
		}
		if len(hp.Records) > rheaHistoryPageSize {
			stopped = fmt.Errorf("history page %d has %d records, more than the %d requested", page, len(hp.Records), rheaHistoryPageSize)
			break
		}
		fresh := 0
		for _, rec := range hp.Records {
			if err := ctx.Err(); err != nil {
				return err
			}
			if received++; received > rheaMaxHistoryRecords {
				stopped = fmt.Errorf("history exceeds %d records", rheaMaxHistoryRecords)
				break read
			}
			key := rheaHistoryKey(rec)
			if seen[key] {
				continue
			}
			seen[key] = true
			fresh++
			if rec.Type != rhea.HistoryTypeRelayer {
				continue
			}
			if relayed++; relayed > rheaMaxWalkExecs {
				stopped = fmt.Errorf("history exceeds %d relayer-submitted records", rheaMaxWalkExecs)
				break read
			}
			x, err := e.execsInTx(ctx, rec.RequestHash, acct.MCA)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				fetchErrs = append(fetchErrs, fmt.Sprintf("%s: %v", rec.RequestHash, err))
				continue
			}
			for _, a := range x.admitted {
				n := a.nonce
				if n < from {
					seenBelow = true
					continue
				}
				if n >= nonce {
					continue
				}
				if prev := found[n]; prev != nil && prev.txHash != rec.RequestHash {
					return fmt.Errorf("two executed businesses carry nonce %d (%s, %s)", n, prev.txHash, rec.RequestHash)
				}
				if found[n] == nil {
					execs = append(execs, a)
				}
				found[n] = &rheaExec{txHash: rec.RequestHash, complete: x.incomplete}
			}
			if done() {
				break read
			}
		}
		if len(hp.Records) > 0 && fresh == 0 {
			stopped = fmt.Errorf("history page %d repeats earlier records", page)
			break
		}
		if len(hp.Records) == 0 || page >= hp.TotalPage {
			break
		}
	}
	// A foreign exec that can't be saved leaves the checkpoint where it is,
	// so the next walk finds it again.
	if err := e.recordForeignExecs(acct, execs); err != nil {
		return fmt.Errorf("error recording foreign execs: %w", err)
	}
	verified := from
	for verified < nonce && found[verified] != nil && found[verified].complete == nil {
		verified++
	}
	if verified > from {
		if err := e.advanceCheckpoint(acct, verified); err != nil {
			return fmt.Errorf("error storing the nonce checkpoint: %w", err)
		}
	}
	if verified == nonce {
		return nil
	}
	var err error
	if x := found[verified]; x != nil {
		err = fmt.Errorf("the exec for nonce %d (%s) is not complete: %v", verified, x.txHash, x.complete)
	} else {
		err = fmt.Errorf("no exec found for nonce %d", verified)
		if len(fetchErrs) > 0 {
			err = fmt.Errorf("%w; %d history transactions could not be checked (first: %s)", err, len(fetchErrs), fetchErrs[0])
		}
	}
	if stopped != nil {
		err = fmt.Errorf("%w; relayer history reading stopped: %v", err, stopped)
	}
	return err
}

// recordForeignExecs stores, on the account record, the execs among execs
// whose business one of this wallet's identities signed but that match no
// local operation on the MCA (same nonce, canonically identical business).
// They indicate another installation using the same seed, or a restored
// database, and are surfaced on the account view; the gate stays as the
// nonce chain leaves it. It returns an error only for what a later try can
// fix: loading the operations or the account record, or storing it.
func (e *rheaEngine) recordForeignExecs(acct *db.RheaAccount, execs []*rheaAdmitted) error {
	if len(execs) == 0 {
		return nil
	}
	ours := make(map[rhea.Identity]bool)
	for _, id := range e.identities() {
		ours[id.Identity] = true
	}
	ops, err := e.db.RheaOps()
	if err != nil {
		return fmt.Errorf("error loading lending operations: %w", err)
	}
	local := make(map[uint64][][]byte)
	for _, op := range ops {
		if op.MCA != acct.MCA || op.Relayer == nil {
			continue
		}
		// A stored request that can't be parsed never becomes readable: it
		// is skipped, and its exec counts as foreign, which at worst
		// restarts an interest period.
		sr, err := rhea.ParseSignedRequest(op.Relayer.SignedRequest)
		if err != nil {
			continue
		}
		if b, err := sr.Business.Canonical(); err == nil {
			local[op.Relayer.Nonce] = append(local[op.Relayer.Nonce], b)
		}
	}
	var foreign []db.RheaForeignExec
	for _, a := range execs {
		if !ours[a.signer] {
			continue
		}
		matched := false
		for _, b := range local[a.nonce] {
			if a.business != nil && bytes.Equal(a.business, b) {
				matched = true
				break
			}
		}
		if !matched {
			foreign = append(foreign, db.RheaForeignExec{Nonce: a.nonce, TxHash: a.txHash})
		}
	}
	if len(foreign) == 0 {
		return nil
	}
	e.acctMtx.Lock()
	defer e.acctMtx.Unlock()
	rec, err := e.db.RheaAccount(acct.AccountManager, acct.DerivationVersion, acct.Identity)
	if err != nil {
		return fmt.Errorf("error loading the lending account record: %w", err)
	}
	if rec.MCA != acct.MCA {
		return nil
	}
	known := make(map[db.RheaForeignExec]bool, len(rec.ForeignExecs))
	for _, f := range rec.ForeignExecs {
		known[f] = true
	}
	added := 0
	for _, f := range foreign {
		if !known[f] {
			rec.ForeignExecs = append(rec.ForeignExecs, f)
			known[f] = true
			added++
		}
	}
	if added == 0 {
		return nil
	}
	sort.Slice(rec.ForeignExecs, func(i, j int) bool { return rec.ForeignExecs[i].Nonce < rec.ForeignExecs[j].Nonce })
	if n := len(rec.ForeignExecs); n > db.RheaMaxForeignExecs {
		rec.ForeignExecs = rec.ForeignExecs[n-db.RheaMaxForeignExecs:]
	}
	if err := e.db.StoreRheaAccount(rec); err != nil {
		return fmt.Errorf("error storing the lending account record: %w", err)
	}
	acct.ForeignExecs = rec.ForeignExecs
	e.log.Warnf("%d executed businesses on %s were signed by this wallet's lending key but match no local operation (first: nonce %d, %s)",
		added, acct.MCA, foreign[0].Nonce, foreign[0].TxHash)
	return nil
}

// rheaHistoryKey identifies a history record for duplicate detection.
func rheaHistoryKey(rec *rhea.HistoryRecord) string {
	if rec.ID != 0 {
		return "id:" + strconv.FormatInt(rec.ID, 10)
	}
	return strconv.Itoa(rec.Type) + "/" + rec.RequestHash + "/" + rec.CreatedAt
}

// rheaTxExecs is what an exec transaction shows about an MCA's nonces.
type rheaTxExecs struct {
	// admitted are the businesses executed on the MCA. An exec whose own
	// receipt failed was not admitted and consumed no nonce.
	admitted []*rheaAdmitted
	// incomplete is nil when the receipt tree is final and fully reported.
	incomplete error
}

// execsInTx reads an exec transaction from the chain.
func (e *rheaEngine) execsInTx(ctx context.Context, txHash, mca string) (*rheaTxExecs, error) {
	raw, err := e.chain.TxStatus(ctx, txHash, e.dep.Relayer, nearrpc.TxWaitNone)
	if err != nil {
		return nil, err
	}
	tree, err := rhea.DecodeTxTree(raw)
	if err != nil {
		return nil, err
	}
	if tree.Hash != txHash {
		return nil, fmt.Errorf("status for %s describes %s", txHash, tree.Hash)
	}
	calls, err := tree.ExecCalls(e.dep)
	if err != nil {
		return nil, err
	}
	x := &rheaTxExecs{}
	for _, c := range calls {
		if c.MCA != mca || c.Outcome == nil || !c.Outcome.Status.OK() {
			continue
		}
		n, err := c.Args.Business.NonceValue()
		if err != nil {
			return nil, err
		}
		a := &rheaAdmitted{txHash: txHash, nonce: n}
		if b, err := c.Args.Business.Canonical(); err == nil {
			a.business = b
		}
		if signer, err := c.Args.Business.EncodedSigner(c.Args.Signature); err == nil {
			a.signer = signer
		}
		x.admitted = append(x.admitted, a)
	}
	if x.incomplete = tree.Complete(); x.incomplete == nil {
		x.incomplete = tree.EvidenceAvailable()
	}
	return x, nil
}

const (
	// rheaWalkBackoffMin and rheaWalkBackoffMax bound the delay between
	// walks that leave admission unresolved.
	rheaWalkBackoffMin = 30 * time.Second
	rheaWalkBackoffMax = 2 * time.Hour
)

// rheaWalkDelay is the back-off of an account's nonce walk: the walk is
// not run again before next while the nonce and the checkpoint stay as
// they were.
type rheaWalkDelay struct {
	next            time.Time
	delay           time.Duration
	nonce, verified uint64
}

// walkDue reports whether the account's walk may run now: no back-off
// stands, or the nonce or the checkpoint has moved since it was set.
func (e *rheaEngine) walkDue(mca string, nonce, verified uint64) bool {
	e.walkMtx.Lock()
	defer e.walkMtx.Unlock()
	d := e.walkDelays[mca]
	if d == nil || d.nonce != nonce || d.verified != verified {
		delete(e.walkDelays, mca)
		return true
	}
	return !e.now().Before(d.next)
}

// walkDone sets or clears the walk's back-off after a walk, and returns the
// time of the next attempt, or zero when none is set. The delay doubles
// from rheaWalkBackoffMin to rheaWalkBackoffMax while the nonce and the
// checkpoint stay as they were.
func (e *rheaEngine) walkDone(mca string, nonce, verified uint64, err error) time.Time {
	e.walkMtx.Lock()
	defer e.walkMtx.Unlock()
	if err == nil {
		delete(e.walkDelays, mca)
		return time.Time{}
	}
	d := e.walkDelays[mca]
	if d == nil || d.nonce != nonce || d.verified != verified {
		d = &rheaWalkDelay{nonce: nonce, verified: verified}
		e.walkDelays[mca] = d
	}
	switch {
	case d.delay == 0:
		d.delay = rheaWalkBackoffMin
	case d.delay < rheaWalkBackoffMax:
		d.delay = min(2*d.delay, rheaWalkBackoffMax)
	}
	d.next = e.now().Add(d.delay)
	return d.next
}

// clearWalkBackoff drops every walk back-off, so that the next refresh
// walks. Tests use it in place of waiting.
func (e *rheaEngine) clearWalkBackoff() {
	e.walkMtx.Lock()
	defer e.walkMtx.Unlock()
	clear(e.walkDelays)
}

// advanceCheckpoint raises the stored nonce checkpoint. It never lowers it
// and never applies to a record that now names another MCA.
func (e *rheaEngine) advanceCheckpoint(acct *db.RheaAccount, verified uint64) error {
	e.acctMtx.Lock()
	defer e.acctMtx.Unlock()
	a, err := e.db.RheaAccount(acct.AccountManager, acct.DerivationVersion, acct.Identity)
	if err != nil {
		return err
	}
	if a.MCA != acct.MCA {
		return fmt.Errorf("account record now names %s", a.MCA)
	}
	if verified <= a.VerifiedBelow {
		return nil
	}
	a.VerifiedBelow = verified
	if err := e.db.StoreRheaAccount(a); err != nil {
		return err
	}
	acct.VerifiedBelow = verified
	e.log.Infof("Verified %s businesses below nonce %d", a.MCA, verified)
	return nil
}

// advanceCheckpointPast raises the nonce checkpoint by one when it stands
// at nonce: a local operation's exec at the checkpoint nonce was read
// admitted, final, and fully reported. It never moves the checkpoint across
// a gap; nonces above the checkpoint are left to the walk.
func (e *rheaEngine) advanceCheckpointPast(op *RheaOp, nonce uint64) {
	e.acctMtx.Lock()
	defer e.acctMtx.Unlock()
	a, err := e.db.RheaAccount(op.AccountManager, op.DerivationVersion, op.Identity)
	if err != nil {
		if !errors.Is(err, db.ErrRheaAccountNotFound) {
			e.log.Errorf("Error loading the lending account record: %v", err)
		}
		return
	}
	if a.MCA != op.MCA || a.VerifiedBelow != nonce {
		return
	}
	a.VerifiedBelow = nonce + 1
	if err := e.db.StoreRheaAccount(a); err != nil {
		e.log.Errorf("Error storing the nonce checkpoint: %v", err)
		return
	}
	e.log.Infof("Verified %s businesses below nonce %d (operation %s)", a.MCA, a.VerifiedBelow, op.ID)
}

// RheaWalk is the outcome of the last nonce verification.
type RheaWalk struct {
	At    time.Time `json:"at"`
	Error string    `json:"error,omitempty"`
	// RetryAt is when an unresolved walk is tried again, unless the
	// account's nonce or checkpoint moves first.
	RetryAt *time.Time `json:"retryAt,omitempty"`
}

// RheaAssumed is a restore assumption (see RheaAccountView.Assumed).
type RheaAssumed struct {
	Below  uint64 `json:"below"`
	Height uint64 `json:"height"`
}

// RheaAdmission is the admission gate for relayer businesses (withdraw and
// sweep). It is open only when no earlier signature can still be newly
// admitted and no admitted business can still move funds: no local
// business is pending, the final chain time is past the signature window
// measured from first discovery, the local clock agrees with chain time,
// and every nonce the MCA has consumed is verified complete. The window
// covers only businesses signed under Caribou's validator; a signature made
// with the same key elsewhere may carry a longer deadline and is visible
// only after it executes, through the nonce chain.
type RheaAdmission struct {
	Open bool `json:"open"`
	// RecoveryUnresolved is set when the MCA's consumed nonces are not all
	// verified complete.
	RecoveryUnresolved bool `json:"recoveryUnresolved"`
	// Reasons say in technical text why the gate is closed. Codes holds a
	// RheaAdmit* code for each, in the same order, for the UI to word.
	Reasons       []string `json:"reasons"`
	Codes         []string `json:"codes"`
	Nonce         uint64   `json:"nonce"`
	VerifiedBelow uint64   `json:"verifiedBelow"`
	// WindowOpensAt is the chain time after which no earlier Caribou
	// signature can be newly admitted.
	WindowOpensAt *time.Time `json:"windowOpensAt,omitempty"`
	LastWalk      *RheaWalk  `json:"lastWalk,omitempty"`
}

// Admission reason codes. RheaAdmitWindow and RheaAdmitGap are the checks
// a found account goes through before money can be taken out, after a
// restore and after a request of another installation;
// RheaAdmitVerifying follows this installation's own operations.
const (
	// RheaAdmitDiscovery: no single lending account was found.
	RheaAdmitDiscovery = "discovery"
	// RheaAdmitPending: an operation of this installation may still be
	// admitted.
	RheaAdmitPending = "pending"
	// RheaAdmitNoRecord: the account has no first-seen record.
	RheaAdmitNoRecord = "no_record"
	// RheaAdmitWindow: an earlier signature may still be admitted.
	RheaAdmitWindow = "window"
	// RheaAdmitVerifying: this installation's last operations are not yet
	// verified complete.
	RheaAdmitVerifying = "verifying"
	// RheaAdmitGap: a request not made by this installation consumed a
	// nonce after the first sight, and the gap waits for the nonce to hold
	// still through the signature window.
	RheaAdmitGap = "gap"
	// RheaAdmitCheckpoint: the verified checkpoint is above the account's
	// nonce.
	RheaAdmitCheckpoint = "checkpoint"
	// RheaAdmitClock: the local clock differs from chain time.
	RheaAdmitClock = "clock"
)

type rheaAdmissionInput struct {
	discovery string
	mca       string
	account   *db.RheaAccount // nil when no record could be made
	nonce     uint64
	blockTime time.Time
	now       time.Time
	activeOps []*db.RheaOp
	// localNonces maps the nonces of this installation's businesses on the
	// MCA, other than NOT_EXECUTED ones, to their operation IDs.
	localNonces map[uint64]string
}

// admissionInput builds the admission gate's input, the same for the
// account view, withdrawals and sweeps. For a found account (mca set) it
// reads this installation's own businesses on mca (localNonces), so that
// its last operation reads as being verified and not as unverified.
// acct is nil when no first-seen record could be made.
func (e *rheaEngine) admissionInput(discovery, mca string, acct *db.RheaAccount, nonce uint64, blockTime time.Time,
	active []*db.RheaOp) (*rheaAdmissionInput, error) {
	in := &rheaAdmissionInput{discovery: discovery, mca: mca, account: acct, nonce: nonce,
		blockTime: blockTime, now: e.now(), activeOps: active}
	if mca == "" {
		return in, nil
	}
	all, err := e.db.RheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	in.localNonces = make(map[uint64]string)
	for _, op := range all {
		if op.MCA == mca && op.Relayer != nil && op.State != db.RheaStateNotExecuted {
			in.localNonces[op.Relayer.Nonce] = op.ID
		}
	}
	return in, nil
}

// rheaAdmission evaluates the admission gate. Every condition it cannot
// establish keeps the gate closed.
func rheaAdmission(in *rheaAdmissionInput) *RheaAdmission {
	adm := &RheaAdmission{Nonce: in.nonce, Reasons: []string{}, Codes: []string{}}
	closeFor := func(code, format string, args ...any) {
		adm.Reasons = append(adm.Reasons, fmt.Sprintf(format, args...))
		adm.Codes = append(adm.Codes, code)
	}
	if in.discovery != RheaFound {
		closeFor(RheaAdmitDiscovery, "account discovery is %s", in.discovery)
		return adm
	}
	for _, op := range in.activeOps {
		if op.MCA == in.mca && db.RheaPendingBusinessStates[op.State] {
			closeFor(RheaAdmitPending, "operation %s may still be admitted (%s)", op.ID, op.State)
		}
	}
	if in.account == nil {
		closeFor(RheaAdmitNoRecord, "no first-seen record for %s", in.mca)
	} else {
		adm.VerifiedBelow = in.account.VerifiedBelow
		opens := rheaWindowOpens(in.account)
		adm.WindowOpensAt = &opens
		if !in.blockTime.After(opens) {
			closeFor(RheaAdmitWindow, "earlier signatures may still be admitted until %s (chain time)", opens.UTC().Format(time.RFC3339))
		}
		switch {
		case in.account.VerifiedBelow < in.nonce:
			// Unverified nonces that all belong to this installation's own
			// operations are its last operations awaiting verification, not
			// a recovery.
			var ownIDs []string
			for n := in.account.VerifiedBelow; n < in.nonce; n++ {
				id, ok := in.localNonces[n]
				if !ok {
					ownIDs = nil
					break
				}
				ownIDs = append(ownIDs, id)
			}
			if len(ownIDs) > 0 {
				closeFor(RheaAdmitVerifying, "verifying the last operation (%s): nonces %d to %d are not yet verified complete",
					strings.Join(ownIDs, ", "), in.account.VerifiedBelow, in.nonce-1)
				break
			}
			adm.RecoveryUnresolved = true
			// Within the first-sight window, the window says why.
			if !in.blockTime.After(opens) {
				break
			}
			wait := "waiting for the nonce to hold still"
			if g := in.account.GapSince; g != nil && g.Nonce == in.nonce {
				wait += " until " + g.Time.Add(rheaGapWait).UTC().Format(time.RFC3339) + " (chain time)"
			}
			closeFor(RheaAdmitGap, "nonces %d to %d are not all this installation's, and are not verified complete; %s",
				in.account.VerifiedBelow, in.nonce-1, wait)
		case in.account.VerifiedBelow > in.nonce:
			adm.RecoveryUnresolved = true
			closeFor(RheaAdmitCheckpoint, "nonce checkpoint %d is above the account's nonce %d", in.account.VerifiedBelow, in.nonce)
		}
	}
	skew := in.now.Sub(in.blockTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > rhea.MaxClockSkew {
		closeFor(RheaAdmitClock, "local clock differs from chain time by %s", skew.Round(time.Second))
	}
	adm.Open = len(adm.Reasons) == 0
	return adm
}

// RheaBlock names a final block.
type RheaBlock struct {
	Height uint64    `json:"height"`
	Hash   string    `json:"hash"`
	Time   time.Time `json:"time"`
	// FetchStart is the local wall-clock time the request that returned the
	// block started, when known.
	FetchStart time.Time `json:"-"`
}

func rheaBlock(h *nearrpc.BlockHeader) RheaBlock {
	return RheaBlock{Height: h.Height, Hash: h.Hash, Time: h.Timestamp}
}

// RheaMarket is an allowlisted lending market. Amounts are token base
// units (internal amounts rounded down).
type RheaMarket struct {
	Symbol          string `json:"symbol"`
	TokenID         string `json:"tokenID"`
	OneClickAssetID string `json:"oneClickAssetID"`
	Decimals        uint8  `json:"decimals"`
	ExtraDecimals   uint8  `json:"extraDecimals"`
	// SupplyAPR is the base supply APR as a decimal fraction, excluding
	// farm rewards.
	SupplyAPR string `json:"supplyAPR"`
	Supplied  string `json:"supplied"`
	Borrowed  string `json:"borrowed"`
	// AvailableLiquidity is an estimate of what Burrow can pay out now.
	AvailableLiquidity string `json:"availableLiquidity"`
	// Utilization is borrowed / supplied, for display.
	Utilization float64 `json:"utilization"`
	// CanDeposit is set only when the market's deposit flag is on and the
	// lending contract is Running (RheaMarketsView.ContractMode): the flag
	// alone does not show that lending is open. CanWithdraw is the market's
	// withdraw flag.
	CanDeposit  bool `json:"canDeposit"`
	CanWithdraw bool `json:"canWithdraw"`
	// SupplyHeadroom is how much more can be supplied, or empty when the
	// market has no supply limit.
	SupplyHeadroom string `json:"supplyHeadroom,omitempty"`
	// SupplyUnavailable is set, with the reason, while no current USD rate
	// is known for the market token. No supply to the market is planned
	// until one is; withdrawals and sweeps are unaffected.
	SupplyUnavailable string `json:"supplyUnavailable,omitempty"`
	// Unavailable is set, with the reason, when the market's state could
	// not be read at the block. Only the symbol and token IDs are then
	// filled, and Unavailable overrides every zero or false field, the
	// deposit and withdraw flags included, which are not readings. The
	// other markets are unaffected. SupplyUnavailable, by contrast, marks
	// only a missing USD rate on a market that was read.
	Unavailable string `json:"unavailable,omitempty"`
}

// RheaMarketsView is the market list read at one final block.
type RheaMarketsView struct {
	Block RheaBlock `json:"block"`
	// ContractMode is the lending contract's mode at the block, such as
	// rhea.ContractRunning or rhea.ContractMaintenance, or empty when it
	// could not be read, with the reason in ContractModeUnavailable. In any
	// mode but Running, and while the mode is unknown, no market accepts new
	// deposits. Withdrawals follow each market's own flag.
	ContractMode            string        `json:"contractMode,omitempty"`
	ContractModeUnavailable string        `json:"contractModeUnavailable,omitempty"`
	Markets                 []*RheaMarket `json:"markets"`
}

// depositsOpen reports whether the lending contract accepts new deposits at
// blockHash: its mode must be read and be rhea.ContractRunning.
func (e *rheaEngine) depositsOpen(ctx context.Context, blockHash string) error {
	mode, _, err := e.reader.ContractMode(ctx, blockHash)
	if err != nil {
		return fmt.Errorf("error reading the lending contract's mode: %w", err)
	}
	if mode != rhea.ContractRunning {
		return fmt.Errorf("%w: the lending contract is in %s mode", errRheaDepositsClosed, mode)
	}
	return nil
}

// errRheaDepositsClosed marks the lending contract's mode refusing
// deposits, as distinct from a failure to read the mode.
var errRheaDepositsClosed = errors.New("the lending contract is not accepting deposits")

func internalToToken(v *big.Int, extra uint8) string {
	return rhea.FromInternal(v, extra).String()
}

// RheaMarkets reads the allowlisted markets at the latest final block.
func (c *Core) RheaMarkets(ctx context.Context) (*RheaMarketsView, error) {
	e, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	return e.markets(ctx)
}

func (e *rheaEngine) markets(ctx context.Context) (*RheaMarketsView, error) {
	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		return nil, fmt.Errorf("error reading the final block: %w", err)
	}
	view := &RheaMarketsView{Block: rheaBlock(block)}
	mode, _, err := e.reader.ContractMode(ctx, block.Hash)
	if err != nil {
		e.log.Meter("contract-mode", 10*time.Minute).Warnf("Lending contract mode unavailable: %v", err)
		view.ContractModeUnavailable = err.Error()
	} else {
		view.ContractMode = mode
	}
	running := view.ContractMode == rhea.ContractRunning
	for _, m := range e.dep.Markets {
		unavailable := func(err error) {
			e.log.Meter("market-view:"+m.TokenID, 10*time.Minute).Warnf("Lending market %s unavailable: %v", m.Symbol, err)
			view.Markets = append(view.Markets, &RheaMarket{
				Symbol: m.Symbol, TokenID: m.TokenID, OneClickAssetID: m.OneClickAssetID, Unavailable: err.Error(),
			})
		}
		a, _, err := e.reader.Asset(ctx, m.TokenID, block.Hash)
		if err != nil {
			unavailable(err)
			continue
		}
		md, _, err := e.reader.FTMetadata(ctx, m.TokenID, block.Hash)
		if err != nil {
			unavailable(err)
			continue
		}
		x := a.Config.ExtraDecimals
		mk := &RheaMarket{
			Symbol:             m.Symbol,
			TokenID:            m.TokenID,
			OneClickAssetID:    m.OneClickAssetID,
			Decimals:           md.Decimals,
			ExtraDecimals:      x,
			SupplyAPR:          a.SupplyAPR,
			Supplied:           internalToToken(a.Supplied.Balance, x),
			Borrowed:           internalToToken(a.Borrowed.Balance, x),
			AvailableLiquidity: internalToToken(a.AvailableLiquidity(), x),
			CanDeposit:         a.Config.CanDeposit && running,
			CanWithdraw:        a.Config.CanWithdraw,
		}
		if a.Supplied.Balance.Sign() > 0 {
			u, _ := new(big.Rat).SetFrac(a.Borrowed.Balance, a.Supplied.Balance).Float64()
			mk.Utilization = u
		}
		if h := a.SupplyHeadroom(); h != nil {
			mk.SupplyHeadroom = internalToToken(h, x)
		}
		if _, err := e.marketUSDRate(m); err != nil {
			mk.SupplyUnavailable = err.Error()
		}
		view.Markets = append(view.Markets, mk)
	}
	return view, nil
}

// RheaWallet is a wallet bound to the MCA. Ours marks this installation's
// identities; any other wallet can also sign businesses for the MCA.
type RheaWallet struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Ours bool   `json:"ours"`
}

// RheaPosition is the account's standing in one allowlisted market, in
// token base units. Supplied is the plain supplied balance, the only part
// Caribou withdraws; collateral and debt are reported separately.
type RheaPosition struct {
	Symbol     string `json:"symbol"`
	TokenID    string `json:"tokenID"`
	Decimals   uint8  `json:"decimals"`
	Supplied   string `json:"supplied"`
	Collateral string `json:"collateral"`
	Borrowed   string `json:"borrowed"`
	// SuppliedInternal is the exact plain supplied balance in Burrow
	// internal units.
	SuppliedInternal string `json:"suppliedInternal"`
	// PlainBalance is the MCA's own token balance outside Burrow.
	PlainBalance string `json:"plainBalance"`
	CanWithdraw  bool   `json:"canWithdraw"`
	// SupplyUnavailable is set, with the reason, while no current USD rate
	// is known for the market token (see RheaMarket.SupplyUnavailable).
	SupplyUnavailable string `json:"supplyUnavailable,omitempty"`
	// Unavailable is set, with the reason, when the market's state or the
	// MCA's token balance could not be read at the block. The token-unit
	// amounts are then empty and CanWithdraw is not a reading;
	// SuppliedInternal, read with the account's positions, is still exact.
	// SupplyUnavailable, by contrast, marks only a missing USD rate on a
	// position that was read.
	Unavailable string `json:"unavailable,omitempty"`
}

// RheaHolding is a Burrow balance in a token outside the allowlist, in
// internal units. Such holdings come from activity outside Caribou.
type RheaHolding struct {
	TokenID  string `json:"tokenID"`
	Kind     string `json:"kind"` // supplied, collateral, borrowed
	Internal string `json:"internal"`
}

// RheaAccountView is the lending account read at one final block.
type RheaAccountView struct {
	Block      RheaBlock      `json:"block"`
	Identities []*RheaBinding `json:"identities"`
	// Discovery is RheaFound, RheaNone, RheaUnavailable, or RheaMultiple.
	Discovery string     `json:"discovery"`
	MCA       string     `json:"mca,omitempty"`
	FirstSeen *RheaBlock `json:"firstSeen,omitempty"`
	// Assumed is the restore assumption, when one was taken: the nonces
	// below Below were taken as complete without their execs at the final
	// block at Height (db.RheaAccount.AssumedBelow).
	Assumed *RheaAssumed `json:"assumed,omitempty"`
	Nonce   *uint64      `json:"nonce,omitempty"`
	// CodeHash is the MCA's global contract code hash; LatestCodeHash is
	// the account manager's latest. They differ for an MCA running older
	// code.
	// UnlockedNEAR is the MCA's NEAR balance less its storage lock, in
	// yoctoNEAR. Withdrawals and sweeps pay their deposits and the sweep
	// fee from it; when it runs short, NEAR sent to the MCA tops it up.
	UnlockedNEAR   string          `json:"unlockedNEAR,omitempty"`
	CodeHash       string          `json:"codeHash,omitempty"`
	LatestCodeHash string          `json:"latestCodeHash,omitempty"`
	CodeIsLatest   bool            `json:"codeIsLatest"`
	Wallets        []*RheaWallet   `json:"wallets,omitempty"`
	ForeignWallets bool            `json:"foreignWallets"`
	Positions      []*RheaPosition `json:"positions,omitempty"`
	Unlisted       []*RheaHolding  `json:"unlisted,omitempty"`
	HasDebt        bool            `json:"hasDebt"`
	BurrowAccount  bool            `json:"burrowAccount"`
	Ops            []*db.RheaOp    `json:"ops"`
	Admission      *RheaAdmission  `json:"admission"`
	// ForeignExecs warns of executed businesses this wallet's lending key
	// signed that no local operation recorded: another installation on the
	// same seed, or a restored database. They do not close the admission
	// gate.
	ForeignExecs []db.RheaForeignExec `json:"foreignExecs,omitempty"`
	// CreationFees is set when discovery finds no account: per
	// allowlisted market, the one-time fee a first supply there pays to
	// create the account and the creation minimum that supply must
	// guarantee, shown before an amount is chosen. A market whose fee could
	// not be read, or that has no current USD rate, carries Unavailable and
	// no minimum. When discovery is
	// unavailable, CreationFeesUnavailable is set instead; with an account
	// found, neither is set.
	CreationFees            []*RheaFeeLine `json:"creationFees,omitempty"`
	CreationFeesUnavailable bool           `json:"creationFeesUnavailable,omitempty"`
}

// RheaAccount reads the lending account of the logged-in identities at the
// latest final block, with the admission gate evaluated at that block.
func (c *Core) RheaAccount(ctx context.Context) (*RheaAccountView, error) {
	e, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	return e.account(ctx)
}

func (e *rheaEngine) account(ctx context.Context) (*RheaAccountView, error) {
	ids := e.identities()
	if len(ids) == 0 {
		return nil, errors.New("log in to view the lending account")
	}
	e.viewed.Store(true)
	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		return nil, fmt.Errorf("error reading the final block: %w", err)
	}
	active, err := e.db.ActiveRheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	e.stampRetryAt(active)
	stampAttention(active)
	disc := e.discover(ctx, ids, block.Hash)
	view := &RheaAccountView{
		Block:      rheaBlock(block),
		Identities: disc.Bindings,
		Discovery:  disc.Status,
		Ops:        active,
	}
	if disc.Status != RheaFound {
		in, err := e.admissionInput(disc.Status, "", nil, 0, block.Timestamp, active)
		if err != nil {
			return nil, err
		}
		view.Admission = rheaAdmission(in)
		switch disc.Status {
		case RheaNone:
			view.CreationFees = e.creationFeeLines(ctx, block.Hash)
		case RheaUnavailable:
			view.CreationFeesUnavailable = true
		}
		return view, nil
	}
	mca := disc.found.MCA
	view.MCA = mca
	if err := e.readAccount(ctx, view, ids, block.Hash); err != nil {
		return nil, err
	}
	ops := make([]*db.RheaOp, 0, len(active))
	for _, op := range active {
		if op.MCA == mca {
			ops = append(ops, op)
		}
	}
	view.Ops = ops
	acct, err := e.recordAccount(disc.found, block)
	if err != nil {
		e.log.Errorf("Error recording the lending account: %v", err)
		acct = nil
	} else {
		view.FirstSeen = &RheaBlock{Height: acct.FirstSeenHeight, Hash: acct.FirstSeenHash, Time: acct.FirstSeenTime}
		view.ForeignExecs = acct.ForeignExecs
		if acct.AssumedHeight != 0 {
			view.Assumed = &RheaAssumed{Below: acct.AssumedBelow, Height: acct.AssumedHeight}
		}
	}
	in, err := e.admissionInput(disc.Status, mca, acct, *view.Nonce, block.Timestamp, active)
	if err != nil {
		return nil, err
	}
	view.Admission = rheaAdmission(in)
	e.walkMtx.Lock()
	view.Admission.LastWalk = e.lastWalks[mca]
	e.walkMtx.Unlock()
	if view.Admission.VerifiedBelow < view.Admission.Nonce {
		e.poke()
	}
	return view, nil
}

// creationFeeLines reads, at blockHash, the creation fee line of every
// allowlisted market, each with the market's creation minimum. USD values
// and the minimum come from Caribou's fiat rates; a market without a
// current rate is unavailable, as is one whose fee cannot be read. The
// minimum is computed from the fee and rate in hand, with no further
// reads.
func (e *rheaEngine) creationFeeLines(ctx context.Context, blockHash string) []*RheaFeeLine {
	lines := make([]*RheaFeeLine, 0, len(e.dep.Markets))
	for _, m := range e.dep.Markets {
		unavailable := func(err error) {
			lines = append(lines, &RheaFeeLine{TokenID: m.TokenID, Symbol: m.Symbol, OneTime: true, Unavailable: err.Error()})
		}
		rate, err := e.marketUSDRate(m)
		if err != nil {
			unavailable(err)
			continue
		}
		cost, err := e.creationCost(ctx, m.TokenID, blockHash)
		if err != nil {
			unavailable(err)
			continue
		}
		md, _, err := e.reader.FTMetadata(ctx, m.TokenID, blockHash)
		if err != nil {
			unavailable(err)
			continue
		}
		d := int(md.Decimals)
		least, err := creationMinimum(cost.total(), d, rate)
		if err != nil {
			unavailable(err)
			continue
		}
		fl := creationFeeLine(m, d, cost, rate)
		fl.CreationMinimum = &RheaCreationMinimum{Amount: least.String(), USD: rheaUSD(least, d, rate)}
		lines = append(lines, fl)
	}
	return lines
}

// readAccount fills the MCA's chain state into view, all read at blockHash.
func (e *rheaEngine) readAccount(ctx context.Context, view *RheaAccountView, ids []rheaIdentity, blockHash string) error {
	mca := view.MCA
	nonce, _, err := e.reader.Nonce(ctx, mca, blockHash)
	if err != nil {
		return err
	}
	view.Nonce = &nonce
	acctView, err := e.chain.ViewAccount(ctx, mca, blockHash)
	if err != nil {
		return err
	}
	if acctView.BlockHash != blockHash {
		return fmt.Errorf("account %s read at block %s, requested %s", mca, acctView.BlockHash, blockHash)
	}
	latest, _, err := e.reader.LatestMCACodeHash(ctx, blockHash)
	if err != nil {
		return err
	}
	if near, err := unlockedNEAR(acctView); err == nil {
		view.UnlockedNEAR = near.String()
	}
	view.CodeHash, view.LatestCodeHash = acctView.GlobalContractHash, latest
	view.CodeIsLatest = acctView.GlobalContractHash != "" && acctView.GlobalContractHash == latest

	wallets, _, err := e.reader.WalletsByMCA(ctx, mca, blockHash)
	if err != nil {
		return err
	}
	ours := make(map[string]bool, len(ids))
	for _, id := range ids {
		ours[string(id.Identity)] = true
	}
	for _, w := range wallets {
		rw := &RheaWallet{Kind: w.Kind, ID: w.ID, Ours: w.Kind == rhea.WalletKindEVM && ours[w.ID]}
		view.Wallets = append(view.Wallets, rw)
		if !rw.Ours {
			view.ForeignWallets = true
		}
	}

	pos, _, err := e.reader.AccountPositions(ctx, mca, blockHash)
	if err != nil {
		return err
	}
	view.BurrowAccount = pos != nil
	if pos == nil {
		pos = &rhea.Positions{AccountID: mca, Positions: map[string]*rhea.Position{}}
	}
	view.HasDebt = pos.HasDebt()
	listed := make(map[string]bool, len(e.dep.Markets))
	for _, m := range e.dep.Markets {
		listed[m.TokenID] = true
		supplied := pos.SuppliedBalance(m.TokenID)
		unavailable := func(err error) {
			e.log.Meter("position-view:"+m.TokenID, 10*time.Minute).Warnf("Lending position in %s unavailable: %v", m.Symbol, err)
			view.Positions = append(view.Positions, &RheaPosition{
				Symbol: m.Symbol, TokenID: m.TokenID, SuppliedInternal: supplied.String(), Unavailable: err.Error(),
			})
		}
		a, _, err := e.reader.Asset(ctx, m.TokenID, blockHash)
		if err != nil {
			unavailable(err)
			continue
		}
		md, _, err := e.reader.FTMetadata(ctx, m.TokenID, blockHash)
		if err != nil {
			unavailable(err)
			continue
		}
		bal, _, err := e.reader.FTBalance(ctx, m.TokenID, mca, blockHash)
		if err != nil {
			unavailable(err)
			continue
		}
		x := a.Config.ExtraDecimals
		var supplyUnavailable string
		if _, err := e.marketUSDRate(m); err != nil {
			supplyUnavailable = err.Error()
		}
		view.Positions = append(view.Positions, &RheaPosition{
			Symbol:            m.Symbol,
			TokenID:           m.TokenID,
			Decimals:          md.Decimals,
			Supplied:          internalToToken(supplied, x),
			Collateral:        internalToToken(pos.CollateralBalance(m.TokenID), x),
			Borrowed:          internalToToken(pos.BorrowedBalance(m.TokenID), x),
			SuppliedInternal:  supplied.String(),
			PlainBalance:      bal.String(),
			CanWithdraw:       a.Config.CanWithdraw,
			SupplyUnavailable: supplyUnavailable,
		})
	}
	addUnlisted := func(kind string, bals []*rhea.AssetBalance) {
		for _, b := range bals {
			if !listed[b.TokenID] && b.Balance.Sign() > 0 {
				view.Unlisted = append(view.Unlisted, &RheaHolding{TokenID: b.TokenID, Kind: kind, Internal: b.Balance.String()})
			}
		}
	}
	addUnlisted("supplied", pos.Supplied)
	for _, p := range pos.Positions {
		addUnlisted("collateral", p.Collateral)
		addUnlisted("borrowed", p.Borrowed)
	}
	return nil
}

// RheaOp is a persisted lending operation. The type and its storage live
// in wallet/db.
type RheaOp = db.RheaOp

// RheaOps returns every lending operation, newest first. An operation that
// is backing off carries the time of its next attempt (RetryAt), one
// whose state needs the user is marked (NeedsAttention, see
// needsAttention), and one that dismissible has no objection to is marked
// CanDismiss. A supply with final evidence recorded as returned to the
// account manager or the verifier carries ReturnedTo. None of the marks
// needs a network read.
func (c *Core) RheaOps() ([]*RheaOp, error) {
	ops, err := c.db.RheaOps()
	if err != nil {
		return nil, err
	}
	if eng, err := c.rheaEngine(); err == nil {
		eng.stampRetryAt(ops)
	}
	stampAttention(ops)
	stampDisplay(ops)
	return ops, nil
}

// needsAttention reports whether an operation's state needs the user: an
// active operation whose outcome is unresolved (DELIVERY_UNRESOLVED or
// EXECUTED), one left NONCE_CONSUMED_UNATTRIBUTED, and any active operation
// whose evidence is final and so awaits dismissal. An override clears it
// only for the reason it acknowledged: the unattributed-nonce override for
// NONCE_CONSUMED_UNATTRIBUTED, while the operation is still in that state.
// The creation-guard override acknowledges the guard, not the unresolved
// delivery, and clears nothing.
func needsAttention(op *RheaOp) bool {
	if !op.Active() {
		return false
	}
	switch op.State {
	case db.RheaStateNonceConsumedUnattributed:
		return op.Override == nil || op.Override.Kind != db.RheaOverrideUnattributedNonce
	case db.RheaStateDeliveryUnresolved, db.RheaStateExecuted:
		return true
	}
	return op.EvidenceFinal
}

func stampAttention(ops []*RheaOp) {
	for _, op := range ops {
		op.NeedsAttention = needsAttention(op)
		_, err := dismissible(op)
		op.CanDismiss = err == nil
		op.ReturnedTo = returnedTo(op)
	}
}

// returnedTo is a supply's recorded return to the account manager or the
// intents verifier, for display. Only a supply that is still unresolved or
// was dismissed, with final evidence, has one: a change to 1Click's lists
// clears EvidenceFinal but can leave Refunds from the old lists, and a
// verifier return can still be followed by a 1Click refund, which ends the
// supply. A dismissed supply's record no longer changes. The parties are
// matched by name against the operation's account manager and the
// verifier, and nothing else.
func returnedTo(op *RheaOp) *db.RheaReturnedTo {
	if op.Kind != db.RheaOpSupply || !op.EvidenceFinal {
		return nil
	}
	if op.Dismissal == nil && (!db.RheaUnresolvedStates[op.State] || op.Terminal()) {
		return nil
	}
	for _, r := range op.Refunds {
		switch {
		case op.AccountManager != "" && r.Account == op.AccountManager:
			return &db.RheaReturnedTo{Party: db.RheaPartyAccountManager, Account: r.Account, Amount: r.Amount}
		case r.Account == rheaVerifier:
			return &db.RheaReturnedTo{Party: db.RheaPartyVerifier, Account: r.Account, Amount: r.Amount}
		}
	}
	return nil
}

// RheaDismissOp dismisses an unresolved lending operation whose evidence is
// final (RheaOp.EvidenceFinal): a supply whose delivery is unresolved, a
// sweep whose exec evidence is contradictory, or a withdrawal or sweep leg
// refund that could not be attributed. A creation supply can be dismissed
// only once it can no longer create the account: with a no-account proof,
// or once a quorum of endpoints reports the account manager binding the
// identity to the MCA its delivery named (read at a final block, outside
// the operation lock). Dismissing moves no funds and changes no amounts or
// accounting: the operation's ledger events stay as attributed (see
// strandedLedger).
// The operation stops polling, leaves the active set, releases any guard
// it held, and keeps its history; the dismissal note repeats its last
// notes. Dismissing a dismissed operation returns it unchanged.
func (c *Core) RheaDismissOp(ctx context.Context, id string) (*RheaOp, error) {
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	return eng.dismissOp(ctx, id)
}

// dismissible checks that an operation can be dismissed. It reports whether
// the operation is a creation supply that needs a corroborated binding of
// its MCA first. The caller holds opMtx.
func dismissible(op *RheaOp) (needBinding bool, err error) {
	if !db.RheaUnresolvedStates[op.State] || op.Terminal() {
		return false, fmt.Errorf("operation %s is %s, which cannot be dismissed", op.ID, op.State)
	}
	if !op.EvidenceFinal {
		return false, fmt.Errorf("operation %s cannot be dismissed until its evidence is final", op.ID)
	}
	if op.Kind == db.RheaOpSupply && op.Creation && op.NoAccountProof == nil {
		if op.MCA == "" {
			return false, fmt.Errorf("operation %s may still create the lending account and cannot be dismissed", op.ID)
		}
		return true, nil
	}
	return false, nil
}

func (e *rheaEngine) dismissOp(ctx context.Context, id string) (*RheaOp, error) {
	e.opMtx.Lock()
	op, err := e.db.RheaOp(id)
	if err != nil {
		e.opMtx.Unlock()
		return nil, err
	}
	if op.Dismissal != nil {
		e.opMtx.Unlock()
		return op, nil
	}
	needBinding, err := dismissible(op)
	e.opMtx.Unlock()
	if err != nil {
		return nil, err
	}
	var binding *db.RheaBindingProof
	if needBinding {
		// Network reads never run under opMtx. The operation is reloaded
		// and rechecked below.
		if binding, err = e.corroborateBinding(ctx, op.Identity, op.MCA); err != nil {
			return nil, fmt.Errorf("operation %s may still create the lending account and cannot be dismissed: %w", id, err)
		}
	}

	e.opMtx.Lock()
	defer e.opMtx.Unlock()
	if op, err = e.db.RheaOp(id); err != nil {
		return nil, err
	}
	if op.Dismissal != nil {
		return op, nil
	}
	recheck, err := dismissible(op)
	if err != nil {
		return nil, err
	}
	if recheck != needBinding || (binding != nil && op.MCA != binding.MCA) {
		return nil, fmt.Errorf("operation %s changed while its dismissal was checked; try again", id)
	}
	d := &db.RheaDismissal{At: e.now(), Binding: binding}
	var effect string
	if op.State == intents.StatusRefunded {
		effect = "1Click reported a refund that could not be attributed to the account, so no STRANDED funds are recorded for it; " +
			"any of it in the account's plain balance is recovered by sweeping the whole balance."
	}
	if binding != nil {
		effect = strings.TrimSpace(fmt.Sprintf("%s The account manager binds the identity to %s at final block %d, so this supply can no longer create an account.",
			effect, binding.MCA, binding.BlockHeight))
	}
	d.Note = dismissalNote(op, effect)
	op.Dismissal = d
	if err := e.storeOp(op); err != nil {
		op.Dismissal = nil
		return nil, fmt.Errorf("error storing the dismissal: %w", err)
	}
	// Under opMtx, then attrMtx (the engine's lock order): a pass that
	// finishes later reloads the operation and schedules nothing for it.
	e.clearAttributionBackoff(id)
	e.clearResubmitInterval(id)
	e.log.Infof("Operation %s dismissed in %s: %s", id, op.State, d.Note)
	e.notify(newRheaOpNote(op, "Operation dismissed", fmt.Sprintf("Lending operation %s was dismissed. %s", id, d.Note), db.Data))
	return op, nil
}

// dismissalNote is the note of a dismissal: what was dismissed, that
// dismissing moved no funds, the operation's last notes (where its tokens
// went, or that they came back), and what the dismissal changed (effect).
func dismissalNote(op *RheaOp, effect string) string {
	parts := []string{fmt.Sprintf("Dismissed in %s on final evidence. Dismissing moved no funds.", op.State)}
	if n := strings.TrimSpace(op.Notes); n != "" {
		parts = append(parts, fmt.Sprintf("Last evidence: %s.", strings.TrimSuffix(n, ".")))
	}
	if effect != "" {
		parts = append(parts, effect)
	}
	return strings.Join(parts, " ")
}
