// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// Cross-chain swaps through the NEAR Intents 1Click service. All
// Intents-specific Core functionality lives in this file; the API client
// is wallet/intents. Design and trust model: docs/near-intents-plan.md.
//
// A swap is identified by its single-use deposit address. Records persist
// in a table of the core database, indexed by creation time (for
// newest-first listing) and by activity (so the poller reads only swaps
// that still need polling), through the state machine QUOTED →
// DEPOSIT_SENT → (service statuses) → SUCCESS | REFUNDED | FAILED, with
// EXPIRED for quotes that were never funded. Quote signatures are verified
// once, at quote time, and the signed envelope is persisted; the service's
// status endpoint re-serializes quotes in a form that cannot be
// re-verified.

package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encrypt"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/txdb"
)

const (
	// NoteTypeIntentsSwap identifies cross-chain swap notifications.
	NoteTypeIntentsSwap = "intentsswap"

	// TopicIntentsSwapUpdate is emitted whenever a swap record changes.
	TopicIntentsSwapUpdate Topic = "intentsswapupdate"

	// intentsFeeRecipient is the identity of Bisoncraft's fee-collection
	// account inside the intents.near verifier, credited by the service's
	// appFees mechanism. The identity is an Ethereum-style address derived
	// from the offline fee-account key, whose ERC-191 signatures authorize
	// withdrawals; the key itself lives entirely outside the repo. Empty
	// disables the application fee.
	intentsFeeRecipient = "0x4bda081527f14e5ecb9a2fd7703759897c2860a6"

	// intentsDefaultSlippageBps is the default quote slippage tolerance.
	intentsDefaultSlippageBps = 100

	// intentsPollInterval is the cadence of the swap status poller while
	// any swap is active.
	intentsPollInterval = 15 * time.Second

	// intentsCatalogTTL is how long a fetched asset catalog stays fresh.
	intentsCatalogTTL = 15 * time.Minute

	// intentsExpiryGrace pads the quote deadline before an unfunded quote
	// is locally marked EXPIRED.
	intentsExpiryGrace = 10 * time.Minute

	// intentsInferredHorizon is how long past its deadline a locally
	// inferred terminal record (db.IntentsSwap.Inferred) keeps polling
	// before it is permanently retired. The service can accept and settle
	// or refund a deposit well past the local grace — the simnet mock
	// models a 30-minute late-deposit window, and the production window is
	// not documented — so an inferred FAILED must stay open to correction
	// long enough to cover it.
	intentsInferredHorizon = time.Hour
)

// IntentsSwap is the persisted cross-chain swap record. The type and its
// storage (including the engine-local states below) live in wallet/db; the
// state machine that drives it lives here.
type IntentsSwap = db.IntentsSwap

// Engine-local swap states. All other states mirror the service statuses
// in the intents package (StatusProcessing, StatusSuccess, ...).
const (
	IntentsStateQuoted        = db.IntentsStateQuoted
	IntentsStateDepositSent   = db.IntentsStateDepositSent
	IntentsStateExpired       = db.IntentsStateExpired
	IntentsStateDepositFailed = db.IntentsStateDepositFailed
)

// intentsDeadlines is the quote deadline (refund-activation time)
// requested per origin chain. The window must cover deposit confirmation
// on the origin chain; the service may extend it further.
var intentsDeadlines = map[uint32]time.Duration{
	0:   2 * time.Hour, // btc
	2:   time.Hour,     // ltc
	3:   time.Hour,     // doge
	5:   time.Hour,     // dash
	133: time.Hour,     // zec
	145: time.Hour,     // bch
}

func intentsDeadline(originAssetID uint32) time.Duration {
	if d, ok := intentsDeadlines[intentsChainID(originAssetID)]; ok {
		return d
	}
	return 45 * time.Minute // account-based chains confirm in seconds
}

// intentsChainID returns the chain a wallet asset settles on: the parent
// chain for tokens, the asset itself otherwise.
func intentsChainID(assetID uint32) uint32 {
	if tok := asset.TokenInfo(assetID); tok != nil {
		return tok.NetworkID
	}
	return assetID
}

// resolveIntentsAsset maps a wallet asset to its catalog entry: the chain
// native for chain assets, the contract-matched entry for tokens (matched
// on the token's contract address for the current network). nil means the
// asset is not tradable through the service.
func resolveIntentsAsset(cat *intents.Catalog, assetID uint32) *intents.Token {
	if tok := asset.TokenInfo(assetID); tok != nil {
		if tok.ContractAddress == "" {
			return nil
		}
		return cat.FindContract(tok.NetworkID, tok.ContractAddress)
	}
	return cat.Native(assetID)
}

// IntentsSwapNote reports a new or updated swap record.
type IntentsSwapNote struct {
	db.Notification
	Swap *IntentsSwap `json:"swap"`
}

func newIntentsSwapNote(swap *IntentsSwap, subject, details string, severity db.Severity) *IntentsSwapNote {
	return &IntentsSwapNote{
		Notification: db.NewNotification(NoteTypeIntentsSwap, TopicIntentsSwapUpdate, subject, details, severity),
		Swap:         swap,
	}
}

// intentsEngine owns the swap records (a table of the core database), the
// 1Click client, the cached asset catalog, and the status poller.
type intentsEngine struct {
	c      *Core
	log    util.Logger
	client *intents.Client
	db     db.DB
	ctx    context.Context // the engine's run context, for background refreshes

	catMtx       sync.Mutex
	catalog      *intents.Catalog
	catalogFetch bool // a background catalog refresh is in flight

	// swapMtx serializes the read-modify-write of a swap record so a stale
	// in-flight copy (a poll started before another writer) cannot clobber
	// a newer state. Network calls are made outside it.
	swapMtx sync.Mutex

	// reconstructing single-flights IntentsReconstruct: its probe loop
	// fires a request per recent recipient at the open status endpoint,
	// and concurrent runs would multiply the burst.
	reconstructing atomic.Bool

	trigger chan struct{}
}

// intentsAppFees returns the configured application fee entries.
func intentsAppFees() []intents.AppFee {
	if intentsFeeRecipient == "" {
		return nil
	}
	return []intents.AppFee{{Recipient: intentsFeeRecipient, Fee: intents.DefaultAppFeeBps}}
}

// startIntentsEngine launches the swap engine. Failure to initialize
// disables cross-chain swaps for the session but is not fatal to Core.
func (c *Core) startIntentsEngine(ctx context.Context) {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()

		logger := c.log.SubLogger("INTENTS")
		baseURL, signingKey := c.cfg.IntentsBaseURL, c.cfg.IntentsSigningKey
		if (baseURL != "" || signingKey != "") && c.net == util.Mainnet {
			// A config-injected endpoint or key on mainnet would bypass
			// the pinned quote-signing key and let the endpoint's quotes
			// redirect real deposits.
			logger.Warnf("Ignoring 1Click API overrides on mainnet")
			baseURL, signingKey = "", ""
		}
		client, err := intents.NewClient(&intents.Config{
			BaseURL:    baseURL,
			SigningKey: signingKey,
			AppFees:    intentsAppFees(),
			Proxy:      c.cfg.TorProxy,
		}, logger)
		if err != nil {
			logger.Errorf("Error creating 1Click client: %v", err)
			return
		}
		// Swap records live in the core database (c.db), whose close
		// Core.Run sequences after the poller (which runs under c.wg). The
		// API methods (Execute/Refresh/Reconstruct) run on HTTP-handler
		// goroutines that Core.Run does not wait on, so a shutdown racing a
		// store from one of them can drop that write — most consequentially
		// the DEPOSIT_SENT/txid update right after a deposit send. Such a
		// dropped record is recovered on the next launch by the resume poll
		// and, failing that, by reconstruction, so the loss is bounded to a
		// stale local state, never funds.
		eng := &intentsEngine{
			c:       c,
			log:     logger,
			client:  client,
			db:      c.db,
			ctx:     ctx,
			trigger: make(chan struct{}, 1),
		}
		c.intentsEng.Store(eng)
		proxied := ""
		if c.cfg.TorProxy != "" {
			proxied = " (proxied)"
		}
		logger.Infof("Cross-chain swap engine started: 1Click service at %s%s", client.BaseURL(), proxied)
		if fees := intentsAppFees(); len(fees) > 0 {
			logger.Debugf("Quotes carry a %d bps application fee to %s", fees[0].Fee, fees[0].Recipient)
		}
		eng.run(ctx)
	}()
}

// intentsEngine returns the running engine, or an error if cross-chain
// swaps are unavailable this session.
func (c *Core) intentsEngine() (*intentsEngine, error) {
	if eng, ok := c.intentsEng.Load().(*intentsEngine); ok {
		return eng, nil
	}
	return nil, errors.New("cross-chain swap engine not available")
}

// run resumes any active swaps and polls until the context dies. The
// ticker is parked while no swap is active so an idle wallet does not
// re-scan the record table forever; poke() (on a new swap) resumes it.
func (e *intentsEngine) run(ctx context.Context) {
	ticker := time.NewTicker(intentsPollInterval)
	defer ticker.Stop()
	// Park only on a successful load that found nothing active. A load
	// error leaves the ticker running so the next tick retries — parking on
	// a transient failure would strand genuinely active swaps.
	if active, loaded := e.pollActive(ctx); loaded {
		if active == 0 {
			ticker.Stop()
			e.log.Debugf("No active swaps; poller parked")
		} else {
			e.log.Infof("Resumed polling for %d active swap(s)", active)
		}
	}
	for {
		select {
		case <-ticker.C:
			if active, loaded := e.pollActive(ctx); loaded && active == 0 {
				ticker.Stop()
				e.log.Debugf("No active swaps remain; poller parked")
			}
		case <-e.trigger:
			ticker.Reset(intentsPollInterval)
			e.pollActive(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// poke nudges the poller without waiting for the next tick.
func (e *intentsEngine) poke() {
	select {
	case e.trigger <- struct{}{}:
	default:
	}
}

// pollActive refreshes all non-terminal swaps from the service and returns
// the number of active swaps found, so the caller can park the poller when
// none remain. loaded is false when the active set could not be read, so
// the caller can keep polling rather than mistake the failure for an empty
// set and park.
func (e *intentsEngine) pollActive(ctx context.Context) (active int, loaded bool) {
	swaps, err := e.db.ActiveIntentsSwaps()
	if err != nil {
		e.log.Errorf("Error loading active swap records: %v", err)
		return 0, false
	}
	for _, swap := range swaps {
		if ctx.Err() != nil {
			return active, true
		}
		active++
		if err := e.refreshSwap(ctx, swap); err != nil {
			e.log.Meter("refresh-err:"+swap.DepositAddress, 2*time.Minute).
				Errorf("Error refreshing swap %s: %v", swap.DepositAddress, err)
		}
	}
	return active, true
}

// captureDepositFee copies the origin wallet's recorded network fee for
// the deposit transaction onto the swap record. Wallets that estimate fees
// at send time (EVM) refine the recorded fee with the receipt, so the fee
// is re-read on every poll while the swap is active; the record is written
// (and a note emitted, so a live UI refreshes) only when the value
// changes. See db.IntentsSwap.DepositTxFee for the denomination.
func (e *intentsEngine) captureDepositFee(ctx context.Context, swap *IntentsSwap) {
	if swap.DepositTxID == "" || swap.OriginAssetID == intentsAssetUnknown {
		return
	}
	w, found := e.c.wallet(swap.OriginAssetID)
	if !found {
		return
	}
	tx, err := w.WalletTransaction(ctx, swap.DepositTxID)
	if err != nil {
		e.log.Meter("fee-lookup:"+swap.DepositAddress, 2*time.Minute).
			Debugf("Fee lookup for deposit tx %s of swap %s failed: %v",
				swap.DepositTxID, swap.DepositAddress, err)
		return
	}
	if tx == nil || tx.Fees == 0 {
		return
	}
	// Fees are paid in the origin chain's native asset, so the USD value
	// prices the parent chain. A fee change reprices; an unchanged fee only
	// backfills a USD value that a price outage left uncaptured — it is
	// never repriced, so the record keeps the rate near the fee event.
	feeUSD := e.usdValue(ctx, intentsChainID(swap.OriginAssetID), tx.Fees)
	if tx.Fees == swap.DepositTxFee && (swap.USDDepositFee != 0 || feeUSD == 0) {
		return
	}

	e.swapMtx.Lock()
	fresh, err := e.db.IntentsSwap(swap.DepositAddress)
	if err != nil {
		e.swapMtx.Unlock()
		return
	}
	switch {
	case fresh.DepositTxFee != tx.Fees:
		fresh.DepositTxFee = tx.Fees
		fresh.USDDepositFee = feeUSD
	case fresh.USDDepositFee == 0 && feeUSD != 0:
		fresh.USDDepositFee = feeUSD
	default:
		e.swapMtx.Unlock()
		return
	}
	err = e.db.StoreIntentsSwap(fresh)
	e.swapMtx.Unlock()
	if err != nil {
		e.log.Errorf("Error storing deposit fee for swap %s: %v", swap.DepositAddress, err)
		return
	}
	e.log.Debugf("Deposit tx fee for swap %s: %d atoms ($%.2f)", swap.DepositAddress, tx.Fees, feeUSD)
	e.c.notify(newIntentsSwapNote(fresh, "Swap update", "Deposit fee recorded.", db.Data))
}

// refreshSwap polls the service for one swap (the network call is made
// without holding swapMtx) and applies the result under the lock.
func (e *intentsEngine) refreshSwap(ctx context.Context, swap *IntentsSwap) error {
	// A locally inferred terminal record polls only until its horizon;
	// past it, the inference is accepted as final and the record retires
	// from the active set.
	if swap.Inferred && time.Now().After(swap.Deadline.Add(intentsInferredHorizon)) {
		e.retireInferred(swap.DepositAddress)
		return nil
	}
	e.captureDepositFee(ctx, swap)
	status, err := e.client.Status(ctx, swap.DepositAddress)
	if err != nil {
		if errors.Is(err, intents.ErrSwapNotFound) {
			// Not necessarily fatal: the service can lag a fresh quote. Only
			// a swap past its deadline is timed out.
			e.log.Meter("swap-unknown:"+swap.DepositAddress, 2*time.Minute).
				Debugf("Service does not recognize swap %s yet", swap.DepositAddress)
			if !e.applyDepositRejection(ctx, swap) {
				e.applyTimeout(swap.DepositAddress)
			}
			return nil
		}
		return err
	}

	if status.Status == intents.StatusPendingDeposit {
		// The service is still waiting; keep the local view (QUOTED or
		// DEPOSIT_SENT) unless the deadline has passed. A deposit the origin
		// chain rejected will never be observed — fail fast instead.
		if !e.applyDepositRejection(ctx, swap) {
			e.applyTimeout(swap.DepositAddress)
		}
		return nil
	}

	realizedAtoms, haveRealized := e.realizedAtomsOut(ctx, swap, status)
	// Convert and price a refund at capture time (the catalog can hit the
	// network, so this happens outside swapMtx, like the realized-fill
	// conversion).
	var refundedAtoms uint64
	var refundedUSD float64
	if status.Status == intents.StatusRefunded {
		refundedAtoms = e.intentsAtoms(ctx, swap.OriginAssetID, swap.OriginAsset, status.SwapDetails.RefundedAmount)
		refundedUSD = e.usdValue(ctx, swap.OriginAssetID, refundedAtoms)
	}
	updated, note := e.mergeStatus(swap.DepositAddress, status, realizedAtoms, haveRealized, refundedAtoms, refundedUSD)
	if note != nil {
		e.c.notify(note)
	}
	if updated != nil && updated.Terminal() {
		if updated.DestAssetID != intentsAssetUnknown {
			e.c.updateAssetBalance(updated.DestAssetID)
		}
		if updated.State == intents.StatusRefunded {
			e.c.updateAssetBalance(updated.OriginAssetID)
		}
		e.recordIncomingTxs(updated)
	} else {
		// Still non-terminal: run the deadline check every cycle, not only
		// on the PENDING_DEPOSIT branch above. The service can park a swap
		// in INCOMPLETE_DEPOSIT (underfunded deposit) with no service-side
		// timeout commitment, and without this the record would be polled
		// forever. States the service is actively driving (KNOWN_DEPOSIT_TX,
		// PROCESSING) are deliberately not in applyTimeout's switch, so the
		// call is a no-op for them.
		e.applyTimeout(swap.DepositAddress)
	}
	return nil
}

// recordIncomingTxs hands the service-reported payout (or refund) txids to
// the receiving wallet's transaction history when that wallet cannot
// observe incoming transfers on its own (asset.IncomingTxRecorder — the
// EVM wallets). Without this the credit updates the balance but never
// appears in the wallet's history. The service-reported amount rides
// along as the wallet's attribution fallback for payouts it cannot read
// from the chain (a contract-internal native transfer from an
// unrecognized bridge). Recording is idempotent wallet-side, so a
// repeated terminal update (e.g. a realized-fill refinement) is harmless.
func (e *intentsEngine) recordIncomingTxs(swap *IntentsSwap) {
	assetID, txids, amtHint := swap.DestAssetID, swap.DestinationTxs, swap.AtomsOut
	if swap.State == intents.StatusRefunded {
		assetID, txids, amtHint = swap.OriginAssetID, swap.RefundTxs, swap.RefundedAtoms
	} else if swap.State != intents.StatusSuccess {
		return
	}
	if len(txids) == 0 || assetID == intentsAssetUnknown {
		return
	}
	// A single reported txid carries the full amount; across several the
	// split is unknowable, so chain-side attribution alone decides.
	if len(txids) != 1 {
		amtHint = 0
	}
	wallet, found := e.c.wallet(assetID)
	if !found {
		return
	}
	rec, ok := wallet.Wallet.(asset.IncomingTxRecorder)
	if !ok {
		return // the wallet observes incoming transfers on its own
	}
	e.log.Debugf("Recording %d incoming %s tx(s) from swap %s (amount hint %d atoms)",
		len(txids), unbip(assetID), swap.DepositAddress, amtHint)
	// The payout is not always queryable the instant the service reports
	// it: the mock reports success as it hands the send to the node, and
	// a mainnet RPC provider can lag the service's view. Since a terminal
	// swap is never polled again, a one-shot attempt would drop the
	// record on any transient miss — so recording retries briefly in the
	// background, on the engine's context (the caller's may be an HTTP
	// request's).
	// beginTask, not a bare wg.Add: this is reachable from an HTTP-handler
	// goroutine (IntentsRefresh) that Run does not wait on, so an unguarded
	// Add can race the shutdown Wait.
	if !e.c.beginTask() {
		return
	}
	go func() {
		defer e.c.endTask()
		for _, txid := range txids {
			e.recordIncomingTxWithRetry(rec, assetID, txid, amtHint, swap.DepositAddress)
		}
	}()
}

// Retry schedule for recording an incoming tx the wallet's node cannot
// find yet.
const (
	incomingTxRetryDelay = 3 * time.Second
	incomingTxRetries    = 10
)

// recordIncomingTxWithRetry records one incoming tx, retrying not-found
// responses on the assumption that the just-reported payout has not yet
// propagated to the wallet's node. Any other error, or exhaustion, logs a
// warning and gives up.
func (e *intentsEngine) recordIncomingTxWithRetry(rec asset.IncomingTxRecorder, assetID uint32, txid string, amtHint uint64, depositAddr string) {
	for i := 0; ; i++ {
		err := rec.RecordIncomingTx(e.ctx, txid, amtHint)
		if err == nil {
			e.log.Debugf("Recorded incoming %s tx %s from swap %s (attempt %d)",
				unbip(assetID), txid, depositAddr, i+1)
			return
		}
		if !errors.Is(err, asset.CoinNotFoundError) || i >= incomingTxRetries {
			e.log.Warnf("Error recording incoming %s tx %s from swap %s: %v",
				unbip(assetID), txid, depositAddr, err)
			return
		}
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(incomingTxRetryDelay):
		}
	}
}

// parseUSD parses a service-reported USD amount string, returning 0 for
// absent, malformed, or non-finite values.
func parseUSD(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0
	}
	return v
}

// intentsAtoms converts a base-unit amount of an Intents asset to wallet
// atoms of the given wallet asset, or 0 if it cannot be resolved. Called
// outside swapMtx: the catalog fetch can hit the network.
func (e *intentsEngine) intentsAtoms(ctx context.Context, walletAssetID uint32, intentsAssetID, amount string) uint64 {
	if amount == "" || walletAssetID == intentsAssetUnknown {
		return 0
	}
	unitInfo, err := asset.UnitInfo(walletAssetID)
	if err != nil {
		return 0
	}
	cat, err := e.freshCatalog(ctx)
	if err != nil {
		return 0
	}
	tok := cat.ByAssetID(intentsAssetID)
	if tok == nil {
		return 0
	}
	atoms, err := fromIntentsAmount(amount, &unitInfo, tok.Decimals)
	if err != nil {
		return 0
	}
	return atoms
}

// usdValue prices wallet atoms of an asset in USD from the catalog's spot
// price, returning 0 when the asset, its unit info, or a price cannot be
// resolved. Called outside swapMtx: the catalog fetch can hit the network.
func (e *intentsEngine) usdValue(ctx context.Context, assetID uint32, atoms uint64) float64 {
	if atoms == 0 || assetID == intentsAssetUnknown {
		return 0
	}
	unitInfo, err := asset.UnitInfo(assetID)
	if err != nil {
		return 0
	}
	cat, err := e.freshCatalog(ctx)
	if err != nil {
		return 0
	}
	tok := resolveIntentsAsset(cat, assetID)
	if tok == nil || tok.Price <= 0 {
		return 0
	}
	return float64(atoms) / float64(unitInfo.Conventional.ConversionFactor) * tok.Price
}

// realizedAtomsOut converts the realized fill reported in a status
// response's swap details to destination-wallet atoms. ok is false when
// the details carry no fill, the fill matches the recorded amount, or the
// destination chain or its decimals cannot be resolved — in which case
// the recorded amounts are left in place. Called outside swapMtx: the
// catalog fetch can hit the network.
func (e *intentsEngine) realizedAtomsOut(ctx context.Context, swap *IntentsSwap, status *intents.StatusResponse) (atoms uint64, ok bool) {
	out := status.SwapDetails.AmountOut
	if out == "" || out == swap.AmountOut || swap.DestAssetID == intentsAssetUnknown {
		return 0, false
	}
	unitInfo, err := asset.UnitInfo(swap.DestAssetID)
	if err != nil {
		return 0, false
	}
	cat, err := e.freshCatalog(ctx)
	if err != nil {
		return 0, false
	}
	tok := cat.ByAssetID(swap.DestAsset)
	if tok == nil {
		return 0, false
	}
	atoms, err = fromIntentsAmount(out, &unitInfo, tok.Decimals)
	if err != nil {
		e.log.Warnf("Unconvertible realized amountOut %q for swap %s: %v", out, swap.DepositAddress, err)
		return 0, false
	}
	return atoms, true
}

// mergeStatus reloads the record under swapMtx, applies the service status
// when it is a genuine change and the record is not already terminal,
// persists it, and returns the updated record and a notification (both nil
// when nothing changed). Reloading under the lock prevents a stale caller
// copy from regressing a newer state. realizedAtoms (with haveRealized)
// is the swap details' realized fill in destination atoms, replacing the
// quote-time output so history shows what was actually delivered.
// refundedAtoms and refundedUSD are the refunded amount converted to origin
// wallet atoms and priced at capture time, applied on a transition to
// REFUNDED (all computed by the caller, outside the lock).
func (e *intentsEngine) mergeStatus(depositAddress string, status *intents.StatusResponse, realizedAtoms uint64, haveRealized bool, refundedAtoms uint64, refundedUSD float64) (*IntentsSwap, Notification) {
	e.swapMtx.Lock()
	defer e.swapMtx.Unlock()

	swap, err := e.db.IntentsSwap(depositAddress)
	if err != nil {
		e.log.Errorf("Error reloading swap %s: %v", depositAddress, err)
		return nil, nil
	}
	if swap.Terminal() {
		// A service-confirmed terminal state is never regressed. A locally
		// inferred one (a deadline timeout) yields to the service's view —
		// the service can accept and settle or refund a deposit past the
		// local grace — except a restatement of the status the inference
		// was made against (PENDING_DEPOSIT, or the INCOMPLETE_DEPOSIT the
		// timeout stopped waiting on), which reports nothing the inference
		// did not already account for. Adopting it would hand the record
		// back to applyTimeout, which would infer FAILED again next cycle,
		// and the two would alternate every poll until the horizon.
		if !swap.Inferred || status.Status == intents.StatusPendingDeposit || status.Status == swap.InferredFrom {
			return nil, nil
		}
	}

	newState := status.Status
	details := &status.SwapDetails
	// Recheck the realized fill against the reloaded record, not the
	// caller's copy.
	realized := haveRealized && details.AmountOut != swap.AmountOut
	changed := newState != swap.State || realized ||
		len(details.NearTxHashes) != len(swap.NearTxHashes) ||
		len(details.DestinationChainTxs) != len(swap.DestinationTxs) ||
		details.RefundedAmount != swap.RefundedAmount ||
		(details.RefundReason != "" && details.RefundReason != swap.RefundReason)
	if !changed && !swap.Inferred {
		return nil, nil
	}
	// !changed here means the service confirmed the inferred state with
	// nothing new to report: the flag clear below retires the record from
	// the active set, silently.
	confirming := !changed

	prevState := swap.State
	swap.State = newState
	// Any other service-reported status supersedes the local inference.
	swap.Inferred = false
	swap.InferredFrom = ""
	if realized {
		swap.AmountOut = details.AmountOut
		swap.AtomsOut = realizedAtoms
	}
	swap.NearTxHashes = details.NearTxHashes
	swap.DestinationTxs = txHashes(details.DestinationChainTxs)
	swap.RefundedAmount = details.RefundedAmount
	// An empty service reason must not blank a locally recorded one (the
	// timeout explanation on an inferred FAILED the service confirms).
	if details.RefundReason != "" {
		swap.RefundReason = details.RefundReason
	}
	// The service's own execution-time pricing supersedes the quote-time
	// values captured at execute.
	if usd := parseUSD(details.AmountInUsd); usd != 0 {
		swap.USDIn = usd
	}
	if usd := parseUSD(details.AmountOutUsd); usd != 0 {
		swap.USDOut = usd
	}
	// The service's own refund pricing is preferred; the catalog-derived
	// value computed by the caller covers its absence.
	if newState == intents.StatusRefunded {
		swap.RefundTxs = refundTxHashes(details.OriginChainTxs, swap.DepositTxID)
		swap.RefundedAtoms = refundedAtoms
		if usd := parseUSD(details.RefundedAmountUsd); usd != 0 {
			swap.USDRefunded = usd
		} else if refundedUSD != 0 {
			swap.USDRefunded = refundedUSD
		}
	}
	if err := e.db.StoreIntentsSwap(swap); err != nil {
		e.log.Errorf("Error storing swap %s: %v", depositAddress, err)
		return nil, nil
	}
	if confirming {
		e.log.Infof("Swap %s: the service confirmed the locally inferred %s", depositAddress, newState)
		return swap, nil
	}
	if newState != prevState {
		e.log.Infof("Swap %s (%s → %s): %s → %s", depositAddress,
			intentsAssetLabel(swap.OriginAssetID, swap.OriginAsset),
			intentsAssetLabel(swap.DestAssetID, swap.DestAsset),
			prevState, newState)
	} else {
		e.log.Debugf("Swap %s details updated in state %s (%d NEAR txs, %d destination txs)",
			depositAddress, newState, len(swap.NearTxHashes), len(swap.DestinationTxs))
	}
	if realized {
		e.log.Infof("Swap %s realized output: %d atoms (service-reported %s)",
			depositAddress, realizedAtoms, details.AmountOut)
	}
	if newState == intents.StatusRefunded && swap.RefundReason != "" {
		e.log.Infof("Swap %s refund reason: %s", depositAddress, swap.RefundReason)
	}

	subject, severity := intentsNoteContent(newState)
	note := newIntentsSwapNote(swap, subject,
		fmt.Sprintf("%s → %s swap %s",
			intentsAssetLabel(swap.OriginAssetID, swap.OriginAsset),
			intentsAssetLabel(swap.DestAssetID, swap.DestAsset),
			strings.ToLower(strings.ReplaceAll(newState, "_", " "))),
		severity)
	return swap, note
}

// retireInferred makes a locally inferred terminal state final once the
// service-correction window (intentsInferredHorizon past the deadline)
// has closed with no superseding status: the Inferred flag is cleared,
// dropping the record from the active set. The record is reloaded under
// swapMtx so a concurrent status adoption is not clobbered.
func (e *intentsEngine) retireInferred(depositAddress string) {
	e.swapMtx.Lock()
	defer e.swapMtx.Unlock()
	swap, err := e.db.IntentsSwap(depositAddress)
	if err != nil || !swap.Inferred || !swap.Terminal() {
		return
	}
	swap.Inferred = false
	swap.InferredFrom = ""
	if err := e.db.StoreIntentsSwap(swap); err != nil {
		e.log.Errorf("Error retiring inferred swap %s: %v", depositAddress, err)
		return
	}
	e.log.Infof("Swap %s retired as %s: no service status superseded the locally inferred state within %v of the deadline",
		depositAddress, swap.State, intentsInferredHorizon)
}

// applyDepositRejection fails a DEPOSIT_SENT swap whose deposit transaction
// was mined but rejected by the origin chain. The service will never observe
// a deposit, so waiting out the quote deadline only hides the failure; the
// deposited funds never left the wallet, though the network fee was spent.
// The on-chain check is made without holding swapMtx; the record is reloaded
// under the lock before the transition. Returns true when the swap was
// transitioned, making the deadline timeout check moot.
func (e *intentsEngine) applyDepositRejection(ctx context.Context, swap *IntentsSwap) bool {
	if swap.State != IntentsStateDepositSent || swap.DepositTxID == "" {
		return false
	}
	w, found := e.c.wallet(swap.OriginAssetID)
	if !found {
		return false
	}
	wt, err := w.WalletTransaction(ctx, swap.DepositTxID)
	if err != nil || wt == nil || !wt.Rejected {
		return false
	}

	e.swapMtx.Lock()
	fresh, err := e.db.IntentsSwap(swap.DepositAddress)
	if err != nil || fresh.State != IntentsStateDepositSent {
		e.swapMtx.Unlock()
		return false
	}
	fresh.State = IntentsStateDepositFailed
	fresh.RefundReason = "the deposit transaction was rejected by the origin chain; the deposited funds never left the wallet"
	var note Notification
	if err := e.db.StoreIntentsSwap(fresh); err == nil {
		e.log.Warnf("Swap %s marked DEPOSIT_FAILED: deposit tx %s was rejected on-chain",
			fresh.DepositAddress, fresh.DepositTxID)
		note = newIntentsSwapNote(fresh, "Swap deposit failed",
			"The deposit transaction was rejected on-chain. The deposited funds never left the wallet, though the network fee was spent.", db.ErrorLevel)
	} else {
		e.log.Errorf("Error storing deposit-failed swap %s: %v", fresh.DepositAddress, err)
	}
	e.swapMtx.Unlock()

	if note != nil {
		e.c.notify(note)
	}
	// The wallet showed the deposit as a pending deduction; refresh so the
	// balance reflects that the funds never left.
	e.c.updateAssetBalance(swap.OriginAssetID)
	return true
}

// applyTimeout moves a swap that never progressed to a terminal state once
// its deadline (plus grace) has passed, so a swap the service never
// advances is not polled forever. A quote that was never funded becomes
// EXPIRED (no funds moved). A deposit the service never observed by the
// deadline becomes FAILED — the deadline is also the deposit window, so a
// late deposit will not be accepted for this quote; because a deposit
// transaction may have left the wallet, the message points to escalation
// rather than claiming no funds moved. An INCOMPLETE_DEPOSIT the service
// has not refunded by the deadline (its documented behavior for
// underfunded deposits) also becomes FAILED with an escalation message.
// KNOWN_DEPOSIT_TX and PROCESSING are deliberately absent from the
// switch: the service holds the deposit and is actively driving those to
// SUCCESS or REFUNDED, and a local FAILED would misreport funds in
// flight. Both FAILED transitions are marked Inferred, with InferredFrom
// recording the service status they gave up on: the service can still
// accept and settle or refund the deposit past the local grace, so the
// record keeps polling until intentsInferredHorizon and yields to any
// later service-reported status other than a restatement of that one
// (mergeStatus). EXPIRED is not
// marked — with no deposit sent there is nothing the service could ever
// report. The record is reloaded under swapMtx so a concurrent writer's
// newer state is not overwritten.
func (e *intentsEngine) applyTimeout(depositAddress string) {
	e.swapMtx.Lock()
	swap, err := e.db.IntentsSwap(depositAddress)
	if err != nil {
		e.swapMtx.Unlock()
		return
	}
	// A zero deadline (a record that predates deadline persistence, or a
	// reconstruction fallback that failed) can never prove a timeout.
	if swap.Deadline.IsZero() || time.Now().Before(swap.Deadline.Add(intentsExpiryGrace)) {
		e.swapMtx.Unlock()
		return
	}
	var note Notification
	switch swap.State {
	case IntentsStateQuoted:
		swap.State = IntentsStateExpired
		if err := e.db.StoreIntentsSwap(swap); err == nil {
			e.log.Infof("Swap %s expired: quote deadline %s passed with no deposit sent",
				depositAddress, swap.Deadline.Format(time.RFC3339))
			note = newIntentsSwapNote(swap, "Swap expired",
				"The quote expired with no deposit recorded.", db.WarningLevel)
		} else {
			e.log.Errorf("Error storing expired swap %s: %v", depositAddress, err)
		}
	case IntentsStateDepositSent:
		swap.State = intents.StatusFailed
		swap.Inferred = true
		swap.InferredFrom = intents.StatusPendingDeposit
		swap.RefundReason = "the service did not observe a deposit before the quote deadline"
		if err := e.db.StoreIntentsSwap(swap); err == nil {
			e.log.Warnf("Swap %s marked FAILED: deposit %s not observed by the service before deadline %s",
				depositAddress, swap.DepositTxID, swap.Deadline.Format(time.RFC3339))
			note = newIntentsSwapNote(swap, "Swap needs attention",
				"The service did not observe the deposit before the deadline. If a deposit left your wallet, check its transaction and the service status page.", db.ErrorLevel)
		} else {
			e.log.Errorf("Error storing timed-out swap %s: %v", depositAddress, err)
		}
	case intents.StatusIncompleteDeposit:
		swap.State = intents.StatusFailed
		swap.Inferred = true
		swap.InferredFrom = intents.StatusIncompleteDeposit
		swap.RefundReason = "the service reported the deposit incomplete and did not refund it before the quote deadline"
		if err := e.db.StoreIntentsSwap(swap); err == nil {
			e.log.Warnf("Swap %s marked FAILED: incomplete deposit not refunded by the service before deadline %s",
				depositAddress, swap.Deadline.Format(time.RFC3339))
			note = newIntentsSwapNote(swap, "Swap needs attention",
				"The service reported the deposit as incomplete and did not refund it before the deadline. Check the swap on the service status page.", db.ErrorLevel)
		} else {
			e.log.Errorf("Error storing timed-out swap %s: %v", depositAddress, err)
		}
	}
	e.swapMtx.Unlock()

	if note != nil {
		e.c.notify(note)
	}
}

func txHashes(refs []intents.TxHashRef) []string {
	if len(refs) == 0 {
		return nil
	}
	hashes := make([]string, 0, len(refs))
	for _, r := range refs {
		hashes = append(hashes, r.Hash)
	}
	return hashes
}

// refundTxHashes extracts the refund transactions from a refunded swap's
// origin-chain hashes, which include the user's own deposit transaction
// alongside the refund. The deposit does not belong on the refund list: it
// is already tracked on the record, it would zero the single-txid amount
// hint for incoming-tx recording, and it would render a second time in the
// UI labeled as a refund.
func refundTxHashes(refs []intents.TxHashRef, depositTxID string) []string {
	hashes := make([]string, 0, len(refs))
	for _, r := range refs {
		if depositTxID != "" && strings.EqualFold(r.Hash, depositTxID) {
			continue
		}
		hashes = append(hashes, r.Hash)
	}
	if len(hashes) == 0 {
		return nil
	}
	return hashes
}

func intentsNoteContent(state string) (subject string, severity db.Severity) {
	switch state {
	case intents.StatusSuccess:
		return "Swap complete", db.Success
	case intents.StatusRefunded:
		return "Swap refunded", db.WarningLevel
	case intents.StatusFailed:
		return "Swap failed", db.ErrorLevel
	case intents.StatusIncompleteDeposit:
		return "Swap deposit incomplete", db.WarningLevel
	default:
		return "Swap update", db.Data
	}
}

// freshCatalog returns the asset catalog. A fresh cache is returned
// directly. A stale-but-present cache is returned immediately while a
// single background refresh runs, so callers on the swap UI path never
// block on the network. Only a cold cache blocks on the fetch.
func (e *intentsEngine) freshCatalog(ctx context.Context) (*intents.Catalog, error) {
	e.catMtx.Lock()
	cached := e.catalog
	if cached != nil && time.Since(cached.FetchedAt) < intentsCatalogTTL {
		e.catMtx.Unlock()
		return cached, nil
	}
	if cached != nil {
		// Serve stale, refresh in the background (at most one in flight).
		// beginTask, like recordIncomingTxs: shutdown must be able to wait
		// on the fetch, and during shutdown no refresh starts — the stale
		// copy serves.
		if !e.catalogFetch && e.c.beginTask() {
			e.catalogFetch = true
			e.log.Debugf("Asset catalog stale; serving cached copy and refreshing in the background")
			go func() {
				defer e.c.endTask()
				e.refreshCatalog()
			}()
		}
		e.catMtx.Unlock()
		return cached, nil
	}
	e.catMtx.Unlock()

	// Cold cache: block on the first fetch.
	e.log.Debugf("Fetching asset catalog (no cached copy)")
	cat, err := e.client.Catalog(ctx)
	if err != nil {
		return nil, fmt.Errorf("error fetching asset catalog: %w", err)
	}
	e.catMtx.Lock()
	e.catalog = cat
	e.catMtx.Unlock()
	return cat, nil
}

// refreshCatalog fetches the catalog on the engine's context and updates
// the cache. It runs in the background from freshCatalog; catalogFetch
// guards against concurrent refreshes.
func (e *intentsEngine) refreshCatalog() {
	defer func() {
		e.catMtx.Lock()
		e.catalogFetch = false
		e.catMtx.Unlock()
	}()
	cat, err := e.client.Catalog(e.ctx)
	if err != nil {
		e.log.Warnf("Error refreshing asset catalog, keeping stale: %v", err)
		return
	}
	e.catMtx.Lock()
	e.catalog = cat
	e.catMtx.Unlock()
}

// pow10Exp returns n as an exponent of 10, or ok=false if n is not a
// power of ten.
func pow10Exp(n uint64) (exp int, ok bool) {
	if n == 0 {
		return 0, false
	}
	for n > 1 {
		if n%10 != 0 {
			return 0, false
		}
		n /= 10
		exp++
	}
	return exp, true
}

// walletDecimalExp returns the wallet's atomic-unit decimal exponent.
// Wallet atomic units and Intents-side base units may use different
// scales for the same asset (e.g. NEAR: 1e8 drops vs 24 decimals);
// toIntentsAmount scales wallet atoms to the token's decimals and
// fromIntentsAmount is the inverse, truncating.
func walletDecimalExp(unitInfo *util.UnitInfo) (int, error) {
	walletExp, ok := pow10Exp(unitInfo.Conventional.ConversionFactor)
	if !ok {
		return 0, fmt.Errorf("conversion factor %d is not a power of ten",
			unitInfo.Conventional.ConversionFactor)
	}
	return walletExp, nil
}

func toIntentsAmount(atoms uint64, unitInfo *util.UnitInfo, decimals int) (string, error) {
	walletExp, err := walletDecimalExp(unitInfo)
	if err != nil {
		return "", err
	}
	v := new(big.Int).SetUint64(atoms)
	diff := decimals - walletExp
	switch {
	case diff > 0:
		v.Mul(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(diff)), nil))
	case diff < 0:
		v.Quo(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-diff)), nil))
	}
	return v.String(), nil
}

func fromIntentsAmount(amount string, unitInfo *util.UnitInfo, decimals int) (uint64, error) {
	return fromIntentsAmountRound(amount, unitInfo, decimals, false)
}

// fromIntentsAmountCeil converts like fromIntentsAmount but rounds up when
// the Intents scale is finer than the wallet's atomic unit. Deposit sizing
// uses it: the service's amountIn is not quantized to wallet atoms, so a
// truncated conversion can come up a wallet atom short of the quote and the
// deposit is never recognized as complete.
func fromIntentsAmountCeil(amount string, unitInfo *util.UnitInfo, decimals int) (uint64, error) {
	return fromIntentsAmountRound(amount, unitInfo, decimals, true)
}

func fromIntentsAmountRound(amount string, unitInfo *util.UnitInfo, decimals int, roundUp bool) (uint64, error) {
	walletExp, err := walletDecimalExp(unitInfo)
	if err != nil {
		return 0, err
	}
	v, ok := new(big.Int).SetString(amount, 10)
	if !ok {
		return 0, fmt.Errorf("bad amount %q", amount)
	}
	diff := decimals - walletExp
	switch {
	case diff > 0:
		den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(diff)), nil)
		if roundUp {
			v.Add(v, new(big.Int).Sub(den, big.NewInt(1)))
		}
		v.Quo(v, den)
	case diff < 0:
		v.Mul(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-diff)), nil))
	}
	if !v.IsUint64() {
		return 0, fmt.Errorf("amount %s overflows atomic units", amount)
	}
	return v.Uint64(), nil
}

// intentsWalletAddress returns the address of the wallet that a swap names:
// the refund address of the origin wallet, the recipient of the destination
// wallet. It is the wallet's own deposit address, reduced to its transparent
// receiver when the wallet's addresses hold several receivers
// (asset.ReceiverLister).
//
// The service is handed one address string and decides how to pay it. For
// Zcash it documents transparent addresses as the only supported kind, so a
// unified address would leave the choice of receiver, and whether the payment
// can be made at all, to behavior the service does not specify. The
// transparent receiver is an address the service is documented to pay and
// the wallet watches. An address with no transparent receiver is an error
// rather than a fallback to the full address.
//
// Both addresses are disclosed to the service, and one that is paid is public
// on its chain. For a wallet whose addresses hold several receivers, a swap
// (rotate set) asks the wallet for a new deposit address, so that
// consecutive swaps are not linked by one transparent address. A preview
// (rotate clear) names the held address instead, requesting one only when
// none is held: previews are requested every few seconds while a swap form is
// open, the request can read the wallet's whole history, and a new address
// stored for a quote that is never taken would only move the rotation on. The
// rotation is best effort: the
// Zcash wallet gives the held address again until it has seen it used, so
// asking costs no addresses, and its view of use is the history it has
// scanned. A payment that is not yet mined, or that a restore has not yet
// reached, is not seen, and at the transparent gap limit the wallet gives
// the used address again. Swaps whose addresses are not paid in between (an
// unused refund address, a swap started before an earlier payout arrives)
// name the same one as well. When the wallet cannot give an address (it is
// not connected, or the request fails), the swap names the address core
// holds, and only with no address held does it fail. Other wallets name the
// held address, requesting one only when none is held, for a swap and a
// preview alike.
func intentsWalletAddress(w *xcWallet, rotate bool) (string, error) {
	lister, is := w.Wallet.(asset.ReceiverLister)
	addr := w.currentDepositAddress()
	if (is && rotate) || addr == "" {
		fresh, err := w.refreshDepositAddress()
		switch {
		case err == nil:
			addr = fresh
		case addr == "":
			return "", err
		default:
			w.log.Warnf("A swap names the held %s deposit address, since a new one could not be had: %v",
				unbip(w.AssetID), err)
		}
	}
	if !is {
		return addr, nil
	}
	receivers, err := lister.AddressReceivers(addr)
	if err != nil {
		return "", fmt.Errorf("error listing the receivers of the %s address: %w", unbip(w.AssetID), err)
	}
	for _, r := range receivers.Receivers {
		if r.Kind == asset.ReceiverTransparent {
			return r.Address, nil
		}
	}
	return "", fmt.Errorf("the %s address has no transparent receiver for a swap to pay", unbip(w.AssetID))
}

// intentsSwapAddress is intentsWalletAddress for a wallet of core. A deposit
// address that the call changed is stored and announced in a wallet state
// note, as NewDepositAddress does. Without that the database and the
// receive views keep the address the wallet has moved on from, and after a
// restart core returns to it, possibly to an address a swap has already
// been paid at. The address is stored whether or not the call then fails,
// since the wallet holds the new one either way. A failure to store it is
// logged and does not fail the quote: the address the swap names is the
// wallet's own in any case.
func (c *Core) intentsSwapAddress(w *xcWallet, rotate bool) (string, error) {
	held := w.currentDepositAddress()
	addr, err := intentsWalletAddress(w, rotate)
	if current := w.currentDepositAddress(); current != held {
		if dbErr := c.storeDepositAddress(w.AssetID, current); dbErr != nil {
			c.log.Errorf("Error storing the new %s deposit address: %v", unbip(w.AssetID), dbErr)
		}
		c.notify(newWalletStateNote(w.state()))
	}
	return addr, err
}

// intentsPair resolves both legs of a swap pair against the catalog and
// the wallet set. Chain natives resolve via the catalog's native entry;
// tokens resolve by contract address.
func (c *Core) intentsPair(ctx context.Context, eng *intentsEngine, originAssetID, destAssetID uint32) (origin, dest *intents.Token, originWallet, destWallet *xcWallet, err error) {
	cat, err := eng.freshCatalog(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	origin, dest = resolveIntentsAsset(cat, originAssetID), resolveIntentsAsset(cat, destAssetID)
	if origin == nil {
		return nil, nil, nil, nil, fmt.Errorf("%s is not supported for cross-chain swaps", unbip(originAssetID))
	}
	if dest == nil {
		return nil, nil, nil, nil, fmt.Errorf("%s is not supported for cross-chain swaps", unbip(destAssetID))
	}
	originWallet, found := c.wallet(originAssetID)
	if !found {
		return nil, nil, nil, nil, newError(missingWalletErr, "no wallet found for %s", unbip(originAssetID))
	}
	destWallet, found = c.wallet(destAssetID)
	if !found {
		return nil, nil, nil, nil, newError(missingWalletErr, "no wallet found for %s", unbip(destAssetID))
	}
	return origin, dest, originWallet, destWallet, nil
}

// intentsQuoteRequest assembles a quote request for a pair. The refund and
// recipient addresses are always the wallets' own (seed-derived), so every
// value path terminates at recoverable addresses. For a wallet that already
// holds an address, only a quote for a swap (dry clear) asks for a new one; a
// preview asks only when none is held (see intentsWalletAddress). An address
// that changes is stored and announced (see intentsSwapAddress). atoms is
// denominated in the origin wallet's atomic unit for an EXACT_INPUT quote and
// the destination wallet's for EXACT_OUTPUT, matching the service's amount
// semantics for each swap type.
func (c *Core) intentsQuoteRequest(dry, exactOutput bool, origin, dest *intents.Token, originWallet, destWallet *xcWallet, atoms uint64, slippageBps int) (*intents.QuoteRequest, error) {
	swapType := intents.SwapTypeExactInput
	amountWallet, amountToken := originWallet, origin
	if exactOutput {
		swapType = intents.SwapTypeExactOutput
		amountWallet, amountToken = destWallet, dest
	}
	amount, err := toIntentsAmount(atoms, &amountWallet.Info().UnitInfo, amountToken.Decimals)
	if err != nil {
		return nil, err
	}
	refundTo, err := c.intentsSwapAddress(originWallet, !dry)
	if err != nil {
		return nil, fmt.Errorf("error getting refund address: %w", err)
	}
	recipient, err := c.intentsSwapAddress(destWallet, !dry)
	if err != nil {
		return nil, fmt.Errorf("error getting recipient address: %w", err)
	}
	if slippageBps <= 0 {
		slippageBps = intentsDefaultSlippageBps
	}
	return &intents.QuoteRequest{
		Dry:               dry,
		SwapType:          swapType,
		SlippageTolerance: slippageBps,
		OriginAsset:       origin.AssetID,
		DepositType:       intents.LocationOriginChain,
		DestinationAsset:  dest.AssetID,
		Amount:            amount,
		RefundTo:          refundTo,
		RefundType:        intents.LocationOriginChain,
		Recipient:         recipient,
		RecipientType:     intents.LocationDestinationChain,
		Deadline:          time.Now().Add(intentsDeadline(originWallet.AssetID)).UTC().Format("2006-01-02T15:04:05.000Z"),
	}, nil
}

// IntentsAsset describes one asset available for cross-chain swaps.
// AtomDecimals is the decimal exponent of the wallet's atomic unit, which
// is what the atoms fields of IntentsPreview and IntentsSwap are expressed
// in. It can differ from Decimals (the Intents-side scale, e.g. NEAR: 8
// wallet drops vs 24 Intents decimals); consumers must use AtomDecimals to
// convert those atoms to display units, not Decimals.
type IntentsAsset struct {
	AssetID      uint32  `json:"assetID"`
	Symbol       string  `json:"symbol"`
	IntentsID    string  `json:"intentsID"`
	Decimals     int     `json:"decimals"`
	AtomDecimals int     `json:"atomDecimals"`
	PriceUSD     float64 `json:"priceUSD"`
	WalletReady  bool    `json:"walletReady"`
}

// IntentsAssets returns the swappable assets: the intersection of the
// service catalog with this build's chain mapping and registered tokens,
// flagged by wallet availability. A token is included when its contract
// address on the current network appears in the service catalog.
func (c *Core) IntentsAssets(ctx context.Context) ([]*IntentsAsset, error) {
	eng, err := c.intentsEngine()
	if err != nil {
		return nil, err
	}
	cat, err := eng.freshCatalog(ctx)
	if err != nil {
		return nil, err
	}
	entry := func(assetID uint32, tok *intents.Token) *IntentsAsset {
		wallet, found := c.wallet(assetID)
		atomDecimals := tok.Decimals
		if unitInfo, err := asset.UnitInfo(assetID); err == nil {
			if exp, ok := pow10Exp(unitInfo.Conventional.ConversionFactor); ok {
				atomDecimals = exp
			}
		}
		return &IntentsAsset{
			AssetID:      assetID,
			Symbol:       unbip(assetID),
			IntentsID:    tok.AssetID,
			Decimals:     tok.Decimals,
			AtomDecimals: atomDecimals,
			PriceUSD:     tok.Price,
			WalletReady:  found && wallet.connected(),
		}
	}
	var assets []*IntentsAsset
	for _, chainID := range cat.Chains() {
		assets = append(assets, entry(chainID, cat.Native(chainID)))
		ra := asset.Asset(chainID)
		if ra == nil {
			continue
		}
		for tokenID, rtok := range ra.Tokens {
			if catTok := cat.FindContract(chainID, rtok.ContractAddress); catTok != nil {
				assets = append(assets, entry(tokenID, catTok))
			}
		}
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].AssetID < assets[j].AssetID })
	return assets, nil
}

// verifyQuoteAssets checks that the assets echoed in a quote response
// resolve, through the catalog, to the origin and destination chains that
// were requested. The quote signature proves the service signed what it
// received, not that it received what was sent; a request tamperer could
// otherwise redirect the swap to a different (worthless) token on the same
// chain, leaving the recipient address valid and every signed field intact.
// Resolution goes through the catalog, so the service's normalization
// between ID schemes (nep141 ↔ 1cs_v1) does not cause false rejections.
func (e *intentsEngine) verifyQuoteAssets(ctx context.Context, resp *intents.QuoteResponse, originAssetID, destAssetID uint32) error {
	cat, err := e.freshCatalog(ctx)
	if err != nil {
		return err
	}
	if err := verifyQuoteAsset(cat, resp.Request.OriginAsset, originAssetID); err != nil {
		return fmt.Errorf("quote origin asset: %w", err)
	}
	if err := verifyQuoteAsset(cat, resp.Request.DestinationAsset, destAssetID); err != nil {
		return fmt.Errorf("quote destination asset: %w", err)
	}
	return nil
}

// verifyQuoteAsset checks that one echoed Intents asset ID resolves,
// through the catalog, to the wallet asset that was requested: the chain's
// native entry for chain assets, or a token entry with the requested
// token's contract address (matched case-insensitively) for tokens.
func verifyQuoteAsset(cat *intents.Catalog, echoedID string, walletAssetID uint32) error {
	chainID, native, ok := cat.AssetChain(echoedID)
	if !ok || chainID != intentsChainID(walletAssetID) {
		return fmt.Errorf("%q does not match requested %s", echoedID, unbip(walletAssetID))
	}
	tok := asset.TokenInfo(walletAssetID)
	if tok == nil {
		if !native {
			return fmt.Errorf("%q is not %s's native asset", echoedID, unbip(walletAssetID))
		}
		return nil
	}
	echoed := cat.ByAssetID(echoedID)
	if native || echoed == nil || !strings.EqualFold(echoed.ContractAddress, tok.ContractAddress) {
		return fmt.Errorf("%q is not the %s token contract %s", echoedID, unbip(walletAssetID), tok.ContractAddress)
	}
	return nil
}

// IntentsPreview is a dry-quote price preview. No deposit address is
// created and no compliance screening runs.
type IntentsPreview struct {
	AtomsIn      uint64           `json:"atomsIn"`
	AtomsOut     uint64           `json:"atomsOut"`
	MinAtomsOut  uint64           `json:"minAtomsOut"`
	AmountInUSD  string           `json:"amountInUSD"`
	AmountOutUSD string           `json:"amountOutUSD"`
	MinAtomsIn   uint64           `json:"minAtomsIn"`
	TimeEstimate int64            `json:"timeEstimate"`
	AppFees      []intents.AppFee `json:"appFees"`
	RefundFee    string           `json:"refundFee"`
	WithdrawFee  string           `json:"withdrawFee"`
	// Sized marks a preview from IntentsPreviewSized: core chose the
	// payment, SizedAtomsIn, for a target minimum output. SizedAtomsIn is
	// the exact-input amount, in origin wallet atoms, to execute with.
	// SizingFailed reports that no quote within the sizing limit reached
	// the target; the quote fields then describe the closest quote, whose
	// MinAtomsOut is below the target.
	Sized        bool   `json:"sized,omitempty"`
	SizedAtomsIn uint64 `json:"sizedAtomsIn,omitempty"`
	SizingFailed bool   `json:"sizingFailed,omitempty"`
}

// intentsLegs is a swap pair resolved against the catalog and the wallets.
type intentsLegs struct {
	originAssetID, destAssetID uint32
	origin, dest               *intents.Token
	originWallet, destWallet   *xcWallet
}

func (c *Core) intentsLegs(ctx context.Context, eng *intentsEngine, originAssetID, destAssetID uint32) (*intentsLegs, error) {
	origin, dest, originWallet, destWallet, err := c.intentsPair(ctx, eng, originAssetID, destAssetID)
	if err != nil {
		return nil, err
	}
	return &intentsLegs{
		originAssetID: originAssetID,
		destAssetID:   destAssetID,
		origin:        origin,
		dest:          dest,
		originWallet:  originWallet,
		destWallet:    destWallet,
	}, nil
}

// IntentsPreview obtains a dry quote for a prospective swap. atoms is the
// origin amount for an exact-input preview, the desired destination amount
// for exact-output.
func (c *Core) IntentsPreview(ctx context.Context, originAssetID, destAssetID uint32, atoms uint64, slippageBps int, exactOutput bool) (*IntentsPreview, error) {
	eng, err := c.intentsEngine()
	if err != nil {
		return nil, err
	}
	legs, err := c.intentsLegs(ctx, eng, originAssetID, destAssetID)
	if err != nil {
		return nil, err
	}
	return c.intentsDryQuote(ctx, eng, legs, atoms, slippageBps, exactOutput)
}

// intentsDryQuote requests and converts one dry quote for a resolved pair.
func (c *Core) intentsDryQuote(ctx context.Context, eng *intentsEngine, legs *intentsLegs, atoms uint64, slippageBps int, exactOutput bool) (*IntentsPreview, error) {
	originAssetID, destAssetID := legs.originAssetID, legs.destAssetID
	origin, dest, originWallet, destWallet := legs.origin, legs.dest, legs.originWallet, legs.destWallet
	req, err := c.intentsQuoteRequest(true, exactOutput, origin, dest, originWallet, destWallet, atoms, slippageBps)
	if err != nil {
		return nil, err
	}
	resp, err := eng.client.Quote(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := eng.verifyQuoteAssets(ctx, resp, originAssetID, destAssetID); err != nil {
		return nil, err
	}

	destUnits := &destWallet.Info().UnitInfo
	atomsOut, err := fromIntentsAmount(resp.Quote.AmountOut, destUnits, dest.Decimals)
	if err != nil {
		return nil, err
	}
	minAtomsOut, err := fromIntentsAmount(resp.Quote.MinAmountOut, destUnits, dest.Decimals)
	if err != nil {
		return nil, err
	}
	minAtomsIn, err := fromIntentsAmount(resp.Quote.MinAmountIn, &originWallet.Info().UnitInfo, origin.Decimals)
	if err != nil {
		return nil, err
	}
	// The quoted input, not the request echo: for an exact-output quote the
	// service computes it, and for exact-input it echoes the request. The
	// exact-output conversion rounds up to match the execute-time deposit
	// sizing — this value is the ceiling the user accepts, and a truncated
	// ceiling would reject a committed quote at an unmoved rate.
	convertIn := fromIntentsAmount
	if exactOutput {
		convertIn = fromIntentsAmountCeil
	}
	atomsIn, err := convertIn(resp.Quote.AmountIn, &originWallet.Info().UnitInfo, origin.Decimals)
	if err != nil {
		return nil, err
	}

	eng.log.Debugf("Preview %s → %s: in %d atoms, out %d atoms (min %d), %s USD → %s USD",
		unbip(originAssetID), unbip(destAssetID), atomsIn, atomsOut, minAtomsOut,
		resp.Quote.AmountInUsd, resp.Quote.AmountOutUsd)

	return &IntentsPreview{
		AtomsIn:      atomsIn,
		AtomsOut:     atomsOut,
		MinAtomsOut:  minAtomsOut,
		AmountInUSD:  resp.Quote.AmountInUsd,
		AmountOutUSD: resp.Quote.AmountOutUsd,
		MinAtomsIn:   minAtomsIn,
		TimeEstimate: resp.Quote.TimeEstimate,
		AppFees:      resp.Request.AppFees,
		RefundFee:    resp.Quote.RefundFee,
		WithdrawFee:  resp.Quote.WithdrawFee,
	}, nil
}

const (
	// intentsSizingMaxQuotes caps the dry quotes one sized preview
	// requests.
	intentsSizingMaxQuotes = 3
	// intentsSizingHeadroomBps is added over the target at each rescale. It
	// aims at the middle of the overshoot band, so a quote whose minimum
	// output scales in proportion to the payment still lands at or above the
	// target after the few basis points dry quotes drift between requests,
	// and atom rounding.
	intentsSizingHeadroomBps = 5
	// intentsSizingOvershootBps is how far above the target a quote's
	// minimum output may sit before sizing rescales the payment down,
	// quotes permitting. A first estimate from stale fiat rates can
	// overshoot, and the overshoot is paid for.
	intentsSizingOvershootBps = 10
)

// ceilQuo returns ⌈num ÷ den⌉ for positive num and den.
func ceilQuo(num, den *big.Int) *big.Int {
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

// scaleIntentsPayment rescales a payment x whose quote guarantees minOut
// so the next quote guarantees target, with intentsSizingHeadroomBps of
// headroom: ⌈x × target × (10⁴ + headroom) ÷ (minOut × 10⁴)⌉, computed
// exactly. ok is false for a zero minOut, a zero result, or a result that
// overflows uint64.
func scaleIntentsPayment(x, target, minOut uint64) (uint64, bool) {
	if minOut == 0 || x == 0 || target == 0 {
		return 0, false
	}
	num := new(big.Int).SetUint64(x)
	num.Mul(num, new(big.Int).SetUint64(target))
	num.Mul(num, big.NewInt(10_000+intentsSizingHeadroomBps))
	den := new(big.Int).SetUint64(minOut)
	den.Mul(den, big.NewInt(10_000))
	v := ceilQuo(num, den)
	if !v.IsUint64() || v.Sign() == 0 {
		return 0, false
	}
	return v.Uint64(), true
}

// estimateIntentsPayment estimates the origin atoms that buy target
// destination atoms at the given USD rates: ⌈target × destRate × 10^originExp
// ÷ (originRate × 10^destExp)⌉, in exact rational arithmetic (a float64
// rate converts to big.Rat without loss). ok is false for a missing or
// non-finite rate or a result outside uint64.
func estimateIntentsPayment(target uint64, destRate, originRate float64, destExp, originExp int) (uint64, bool) {
	finite := func(r float64) bool { return r > 0 && !math.IsInf(r, 0) && !math.IsNaN(r) }
	if target == 0 || !finite(destRate) || !finite(originRate) {
		return 0, false
	}
	pow10 := func(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }
	num := new(big.Rat).SetInt(new(big.Int).SetUint64(target))
	num.Mul(num, new(big.Rat).SetFloat64(destRate))
	num.Mul(num, new(big.Rat).SetInt(pow10(originExp)))
	den := new(big.Rat).SetFloat64(originRate)
	den.Mul(den, new(big.Rat).SetInt(pow10(destExp)))
	r := num.Quo(num, den)
	v := ceilQuo(r.Num(), r.Denom())
	if !v.IsUint64() {
		return 0, false
	}
	if v.Sign() == 0 {
		return 1, true
	}
	return v.Uint64(), true
}

// secantIntentsPayment returns the payment where the line through two
// quoted points (x1, m1) and (x2, m2) reaches the target with
// intentsSizingHeadroomBps of headroom: ⌈x2 + (target × (10⁴ + headroom) ÷
// 10⁴ − m2) × (x2 − x1) ÷ (m2 − m1)⌉, in exact rational arithmetic. For a
// quote affine in the payment (proportional pricing less a fixed cost per
// swap) it lands exactly on the aim, where a proportional rescale down
// from an overshoot always lands short by the fixed cost's share. ok is
// false for equal minimums, a slope that does not rise with the payment,
// and a result that is not positive or overflows uint64.
func secantIntentsPayment(x1, m1, x2, m2, target uint64) (uint64, bool) {
	if m1 == m2 || x1 == x2 || (x2 > x1) != (m2 > m1) {
		return 0, false
	}
	bi := func(v uint64) *big.Int { return new(big.Int).SetUint64(v) }
	aim := new(big.Rat).SetFrac(new(big.Int).Mul(bi(target), big.NewInt(10_000+intentsSizingHeadroomBps)), big.NewInt(10_000))
	step := new(big.Rat).Sub(aim, new(big.Rat).SetInt(bi(m2)))
	step.Mul(step, new(big.Rat).SetFrac(new(big.Int).Sub(bi(x2), bi(x1)), new(big.Int).Sub(bi(m2), bi(m1))))
	r := step.Add(step, new(big.Rat).SetInt(bi(x2)))
	if r.Sign() <= 0 {
		return 0, false
	}
	v := ceilQuo(r.Num(), r.Denom())
	if !v.IsUint64() {
		return 0, false
	}
	return v.Uint64(), true
}

// nextIntentsPayment chooses the payment to quote after a quote at x
// guaranteed minOut. Without an earlier quote, or when the earlier quote's
// payment x1 differs from x by less than 1%, it is the proportional rescale
// p (scaleIntentsPayment): between two close points, a few basis points of
// quote drift distort the slope too much to follow. Otherwise it is the
// secant payment (secantIntentsPayment), clamped to step no further than
// 2p − x, twice the proportional step. Under a fixed cost per swap the
// exact secant step is shorter than the proportional step, so the clamp
// never cuts the correct answer. A degenerate secant, or one stepping the
// other way from p, falls back to p. ok is false when the proportional
// rescale is unavailable.
func nextIntentsPayment(havePrev bool, x1, m1, x, minOut, target uint64) (uint64, bool) {
	p, ok := scaleIntentsPayment(x, target, minOut)
	if !ok || !havePrev {
		return p, ok
	}
	dx := max(x, x1) - min(x, x1)
	if new(big.Int).Mul(new(big.Int).SetUint64(dx), big.NewInt(100)).Cmp(new(big.Int).SetUint64(x1)) < 0 {
		return p, true
	}
	xs, ok := secantIntentsPayment(x1, m1, x, minOut, target)
	if !ok || p == x || (xs > x) != (p > x) {
		return p, true
	}
	// The far end of the clamp, 2p − x, at least 1.
	far := new(big.Int).Mul(new(big.Int).SetUint64(p), big.NewInt(2))
	far.Sub(far, new(big.Int).SetUint64(x))
	if far.Sign() <= 0 {
		far.SetInt64(1)
	}
	if !far.IsUint64() {
		return p, true
	}
	if lim := far.Uint64(); (p > x && xs > lim) || (p < x && xs < lim) {
		return lim, true
	}
	return xs, true
}

// withinIntentsOvershoot reports whether minOut, at or above target, sits
// no more than intentsSizingOvershootBps above it.
func withinIntentsOvershoot(minOut, target uint64) bool {
	excess := new(big.Int).SetUint64(minOut - target)
	excess.Mul(excess, big.NewInt(10_000))
	limit := new(big.Int).SetUint64(target)
	limit.Mul(limit, big.NewInt(intentsSizingOvershootBps))
	return excess.Cmp(limit) <= 0
}

// sizeIntentsPayment searches for the cheapest exact-input payment whose
// quote guarantees at least target, starting from the first payment start
// (a hint or an estimate) and requesting at most maxQuotes quotes. Each
// quote that falls short, or overshoots by more than
// intentsSizingOvershootBps, is followed by the payment nextIntentsPayment
// chooses: the first rescale is proportional, later ones follow the line
// through the last two quotes. The search stops early on a quote within the
// overshoot band, on a rescale that repeats a quoted payment, on a rescale
// that could not undercut the cheapest sufficient payment found, and on a
// quote error (an error on the first quote is returned).
//
// The result is the cheapest sufficient payment, with sized true, when its
// guaranteed minimum is within the overshoot band, or when it came from a
// rescale and no quote errored. For quotes affine in the payment
// (proportional pricing less a fixed cost per swap) a rescaled payment's
// overshoot is bounded by quote drift and the headroom: the third quote
// solves the affine case exactly. Pricing far from affine, such as output
// rising faster than the payment, is not bounded this way, and the check
// screen shows the payment either way. A sufficient payment outside the
// band is never returned as sized when a quote errored, or when it is the
// first payment, whose overshoot is bounded by nothing (a hint from an
// older price, a stale estimate). Those cases return the error if a quote
// errored, else sized false with the quote of the highest guaranteed
// minimum below the target (the first payment's own quote when none fell
// short). With no sufficient payment, a quote error after the first quote
// also returns sized false with that closest quote. A quote that does not
// grow with the payment cannot loop past maxQuotes or displace a cheaper
// sufficient round.
func sizeIntentsPayment(start, target uint64, maxQuotes int, quote func(atomsIn uint64) (*IntentsPreview, error)) (preview *IntentsPreview, atomsIn uint64, sized bool, err error) {
	if target == 0 || start == 0 || maxQuotes < 1 {
		return nil, 0, false, errors.New("nothing to size")
	}
	type round struct {
		atomsIn  uint64
		preview  *IntentsPreview
		rescaled bool
	}
	var best, closest *round
	var quoteErr error
	quoted := make(map[uint64]bool, maxQuotes)
	var prevX, prevMin uint64
	havePrev := false
	x := start
	for i := 0; i < maxQuotes; i++ {
		p, err := quote(x)
		if err != nil {
			if best == nil && closest == nil {
				return nil, 0, false, err
			}
			quoteErr = err
			break
		}
		quoted[x] = true
		if p.MinAtomsOut >= target {
			if best == nil || x < best.atomsIn {
				best = &round{x, p, i > 0}
			}
			if withinIntentsOvershoot(p.MinAtomsOut, target) {
				break
			}
		} else if closest == nil || p.MinAtomsOut > closest.preview.MinAtomsOut {
			closest = &round{x, p, i > 0}
		}
		next, ok := nextIntentsPayment(havePrev, prevX, prevMin, x, p.MinAtomsOut, target)
		if !ok || quoted[next] || (best != nil && next >= best.atomsIn) {
			break
		}
		prevX, prevMin, havePrev = x, p.MinAtomsOut, true
		x = next
	}
	if best != nil {
		switch {
		case withinIntentsOvershoot(best.preview.MinAtomsOut, target):
			return best.preview, best.atomsIn, true, nil
		case quoteErr != nil:
			return nil, 0, false, quoteErr
		case best.rescaled:
			return best.preview, best.atomsIn, true, nil
		}
		// An unbounded overshoot from the first payment.
		if closest == nil {
			closest = best
		}
	}
	return closest.preview, closest.atomsIn, false, nil
}

// maxIntentsSizingHint bounds a payment hint. The hint arrives from the
// client as a JSON number, exact only below 2⁵³; a larger one is no
// payment the client sized, and sizing falls back to the estimate.
const maxIntentsSizingHint = 1<<53 - 1

// intentsSizingRate is the USD rate sizing estimates with: the wallet's
// fiat rate, else the catalog's price for the token.
func intentsSizingRate(fiatRates map[uint32]float64, assetID uint32, tok *intents.Token) float64 {
	if r := fiatRates[assetID]; r > 0 {
		return r
	}
	return tok.Price
}

// IntentsPreviewSized previews an exact-input purchase sized so its
// guaranteed minimum output reaches targetMinAtomsOut destination atoms.
// The first payment is hintAtomsIn when nonzero (a refresh passes the
// payment it sized last for the same target and pair), else an estimate
// at the wallet's fiat rates (the catalog's price for an asset without
// one). It is then quoted and rescaled by sizeIntentsPayment, at most
// intentsSizingMaxQuotes dry quotes, all at the same slippage tolerance.
// The hint only chooses where the search starts: a hint sized for an older
// price lands outside the overshoot band and is rescaled like an estimate,
// so a bad hint can cost quotes but never lowers the target the result is
// held to. A hint above maxIntentsSizingHint is ignored. The result is a
// regular exact-input preview with Sized set and SizedAtomsIn the payment
// to execute with; when no quote reaches the target, SizingFailed is set
// instead of an error. Sizing overpays by design: the expected output sits
// about a slippage tolerance above the target.
func (c *Core) IntentsPreviewSized(ctx context.Context, originAssetID, destAssetID uint32, targetMinAtomsOut, hintAtomsIn uint64, slippageBps int) (*IntentsPreview, error) {
	if targetMinAtomsOut == 0 {
		return nil, errors.New("no target minimum output")
	}
	eng, err := c.intentsEngine()
	if err != nil {
		return nil, err
	}
	legs, err := c.intentsLegs(ctx, eng, originAssetID, destAssetID)
	if err != nil {
		return nil, err
	}
	start := hintAtomsIn
	if start > maxIntentsSizingHint {
		start = 0
	}
	if start == 0 {
		originExp, err := walletDecimalExp(&legs.originWallet.Info().UnitInfo)
		if err != nil {
			return nil, err
		}
		destExp, err := walletDecimalExp(&legs.destWallet.Info().UnitInfo)
		if err != nil {
			return nil, err
		}
		fiatRates := c.fiatConversions()
		var ok bool
		start, ok = estimateIntentsPayment(targetMinAtomsOut,
			intentsSizingRate(fiatRates, destAssetID, legs.dest),
			intentsSizingRate(fiatRates, originAssetID, legs.origin),
			destExp, originExp)
		if !ok {
			return nil, fmt.Errorf("no price for %s and %s to size the purchase", unbip(originAssetID), unbip(destAssetID))
		}
	}
	quote := func(atomsIn uint64) (*IntentsPreview, error) {
		return c.intentsDryQuote(ctx, eng, legs, atomsIn, slippageBps, false)
	}
	p, atomsIn, sized, err := sizeIntentsPayment(start, targetMinAtomsOut, intentsSizingMaxQuotes, quote)
	if err != nil {
		return nil, err
	}
	eng.log.Debugf("Sized %s → %s for a minimum of %d atoms: pay %d atoms (start %d, hinted = %t), guaranteed %d, sized = %t",
		unbip(originAssetID), unbip(destAssetID), targetMinAtomsOut, atomsIn, start, start == hintAtomsIn, p.MinAtomsOut, sized)
	out := *p
	out.Sized = true
	out.SizedAtomsIn = atomsIn
	out.SizingFailed = !sized
	return &out, nil
}

// intentsAcceptedFloor validates execute's accept bounds and returns the
// floor checkQuoteBounds holds the committed quote's guaranteed minimum
// output to. For exact-output it is the requested output itself, and a
// previewed maximum input is required. For exact-input it is the larger of
// the previewed minimum output, which is required, and the target of a
// sized purchase (zero for an unsized one), so a sized purchase can never
// execute against a guarantee below the target.
func intentsAcceptedFloor(atoms uint64, exactOutput bool, minAtomsOut, maxAtomsIn, targetMinAtomsOut uint64) (uint64, error) {
	if exactOutput {
		if maxAtomsIn == 0 {
			return 0, fmt.Errorf("no previewed maximum input supplied")
		}
		if targetMinAtomsOut != 0 {
			return 0, fmt.Errorf("a target minimum output applies only to an exact-input swap")
		}
		// The service fixes the output at the requested amount; the floor
		// check still applies against it.
		return atoms, nil
	}
	if minAtomsOut == 0 {
		return 0, fmt.Errorf("no previewed minimum output supplied")
	}
	return max(minAtomsOut, targetMinAtomsOut), nil
}

// checkQuoteBounds rejects a committed quote whose terms fall outside the
// bounds the user authorized: the quote's guaranteed minimum output must
// clear the accepted floor, and the input the quote prices (committedIn)
// must not exceed the authorized input (maxIn) — the previewed ceiling
// for an exact-output swap, the requested deposit amount for exact-input
// (the service is expected to price the echoed amount; a quote requiring
// more would leave the deposit underfunded, parking the swap at
// INCOMPLETE_DEPOSIT until the deadline refund). These comparisons are
// the only check between a moved rate and a swap executed against terms
// the user never saw, so they live in their own function for direct unit
// testing.
func checkQuoteBounds(minCommittedOut, minAtomsOut, committedIn, maxIn uint64, originUnits, destUnits *util.UnitInfo) error {
	if minCommittedOut < minAtomsOut {
		return fmt.Errorf("the rate moved: the committed quote guarantees only %s, below the quoted minimum of %s; get a fresh quote",
			destUnits.FormatAtoms(minCommittedOut), destUnits.FormatAtoms(minAtomsOut))
	}
	if committedIn > maxIn {
		return fmt.Errorf("the rate moved: the committed quote requires %s, above the authorized input of %s; get a fresh quote",
			originUnits.FormatAtoms(committedIn), originUnits.FormatAtoms(maxIn))
	}
	return nil
}

// IntentsExecute obtains a committed quote and funds it: verifies and
// persists the quote, sends the origin-chain deposit from the origin
// wallet, and hands tracking to the status poller. The returned record is
// in state DEPOSIT_SENT on success. If the deposit send fails the record
// remains QUOTED and expires unfunded; no service-side action is needed.
//
// atoms is the origin amount for an exact-input swap, the desired
// destination amount for exact-output. Each direction echoes the accept
// bound from the IntentsPreview the caller displayed, and a committed
// quote that falls outside it is rejected before any funds move (the
// caller should obtain a fresh preview) — a swap cannot be executed
// against terms the user never saw:
//
//   - Exact-input: minAtomsOut, the preview's MinAtomsOut. The committed
//     quote's own guaranteed minimum (its minAmountOut, the least a solver
//     may deliver) must clear it.
//   - Exact-output: maxAtomsIn, the preview's AtomsIn. The committed
//     quote's required deposit (its amountIn, which the wallet will fund)
//     must not exceed it.
//
// targetMinAtomsOut is the target of a sized purchase (IntentsPreviewSized),
// executed as exact-input with atoms set to the preview's SizedAtomsIn,
// and zero otherwise. The floor is then the larger of minAtomsOut and the
// target (intentsAcceptedFloor).
func (c *Core) IntentsExecute(pw []byte, originAssetID, destAssetID uint32, atoms uint64, slippageBps int, exactOutput bool, minAtomsOut, maxAtomsIn, targetMinAtomsOut uint64) (*IntentsSwap, error) {
	eng, err := c.intentsEngine()
	if err != nil {
		return nil, err
	}
	if atoms == 0 {
		if exactOutput {
			return nil, fmt.Errorf("cannot swap for zero %s", unbip(destAssetID))
		}
		return nil, fmt.Errorf("cannot swap zero %s", unbip(originAssetID))
	}
	minAtomsOut, err = intentsAcceptedFloor(atoms, exactOutput, minAtomsOut, maxAtomsIn, targetMinAtomsOut)
	if err != nil {
		return nil, err
	}
	var crypter encrypt.Crypter
	if len(pw) > 0 {
		var err error
		crypter, err = c.encryptionKey(pw)
		if err != nil {
			return nil, fmt.Errorf("password error: %w", err)
		}
		defer crypter.Close()
	}

	ctx := c.ctx
	origin, dest, originWallet, destWallet, err := c.intentsPair(ctx, eng, originAssetID, destAssetID)
	if err != nil {
		return nil, err
	}
	if err := c.connectAndUnlock(crypter, originWallet); err != nil {
		return nil, err
	}
	if err := originWallet.checkPeersAndSyncStatus(); err != nil {
		return nil, err
	}

	req, err := c.intentsQuoteRequest(false, exactOutput, origin, dest, originWallet, destWallet, atoms, slippageBps)
	if err != nil {
		return nil, err
	}
	resp, err := eng.client.Quote(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := eng.verifyQuoteAssets(ctx, resp, originAssetID, destAssetID); err != nil {
		return nil, err
	}
	quote := &resp.Quote
	if quote.DepositAddress == "" {
		return nil, fmt.Errorf("committed quote carries no deposit address")
	}
	if quote.DepositMemo != "" {
		// None of the wallet's chains use memo-mode deposits. Refusing here
		// beats sending a deposit that cannot be attributed.
		return nil, fmt.Errorf("memo-mode deposits are not supported")
	}

	envelope, err := resp.Envelope()
	if err != nil {
		return nil, fmt.Errorf("error persisting quote envelope: %w", err)
	}
	atomsOut, err := fromIntentsAmount(quote.AmountOut, &destWallet.Info().UnitInfo, dest.Decimals)
	if err != nil {
		return nil, err
	}
	// The committed quote is a fresh quote, not the previewed one. Honor
	// the terms the user actually accepted: what a solver may actually
	// deliver is bounded by the committed quote's own minAmountOut, so
	// that — not the committed amountOut, which sits a full slippage
	// tolerance above it — must clear the "Min received" floor the user
	// was shown. Reject before anything is persisted or sent; the
	// unfunded quote expires service-side with no consequence.
	//
	// For EXACT_OUTPUT this check requires that the service not apply the
	// slippage tolerance to minAmountOut. Verified against the production
	// service (dry quote, 2026-09-03): an exact-output quote with a
	// nonzero slippageTolerance returns minAmountOut equal to the
	// requested output, with slippage expressed on the input side
	// (minAmountIn below amountIn) — matching the simnet mock.
	minCommittedOut, err := fromIntentsAmount(quote.MinAmountOut, &destWallet.Info().UnitInfo, dest.Decimals)
	if err != nil {
		return nil, fmt.Errorf("bad committed minAmountOut: %w", err)
	}
	// The deposit funds exactly what the committed quote prices. For
	// exact-input that is the requested amount (the quote is expected to
	// echo it; the service's amount may sit a truncation below when the
	// wallet's atomic unit is finer than the Intents scale, and
	// over-depositing the dust is harmless — but the bounds check below
	// verifies the quote does not price MORE than the deposit will fund,
	// rather than assuming the echo). For exact-output the service
	// computes it, and the ceiling the user accepted caps it. The
	// conversion rounds up: the service's amountIn is not quantized to
	// wallet atoms, and a deposit truncated below it is never recognized
	// as complete — the swap would sit INCOMPLETE_DEPOSIT until the
	// deadline refund.
	committedIn, err := fromIntentsAmountCeil(quote.AmountIn, &originWallet.Info().UnitInfo, origin.Decimals)
	if err != nil {
		return nil, fmt.Errorf("bad committed amountIn: %w", err)
	}
	sendAtoms, maxIn := atoms, atoms
	if exactOutput {
		if committedIn == 0 {
			return nil, fmt.Errorf("committed quote prices a zero deposit")
		}
		sendAtoms, maxIn = committedIn, maxAtomsIn
	}
	if err := checkQuoteBounds(minCommittedOut, minAtomsOut, committedIn, maxIn,
		&originWallet.Info().UnitInfo, &destWallet.Info().UnitInfo); err != nil {
		return nil, err
	}
	eng.log.Debugf("Committed quote %s: guaranteed min out %d atoms (accepted floor %d), deposit %d atoms",
		quote.DepositAddress, minCommittedOut, minAtomsOut, sendAtoms)
	deadline, err := time.Parse(time.RFC3339, quote.Deadline)
	if err != nil {
		eng.log.Warnf("Unparseable quote deadline %q: %v", quote.Deadline, err)
		deadline = time.Now().Add(intentsDeadline(originAssetID))
	}

	// Resolve the deposit fee rate before persisting anything, so a
	// fee-rate failure leaves no orphaned QUOTED record. Only UTXO wallets
	// price a transaction to a specific rate; account-based wallets compute
	// their own fees, so the rate is zeroed. A zero live estimate for a
	// UTXO wallet means the send must not proceed with a made-up rate, and
	// the rate is bounded like a plain send (ceiling, live-rate band, and
	// mainnet USD cap) so a poisoned fee source cannot broadcast a runaway
	// fee the user never sees.
	var feeRate uint64
	if originWallet.Info().BlockchainClass == asset.BlockchainClassUTXO {
		if feeRate = originWallet.usableFeeRate(); feeRate == 0 {
			return nil, fmt.Errorf("no live fee-rate estimate for %s deposit", unbip(originAssetID))
		}
		if err := c.validateSendFeeRate(originWallet, quote.DepositAddress, sendAtoms, feeRate, false); err != nil {
			return nil, fmt.Errorf("deposit fee rate rejected: %w", err)
		}
		eng.log.Debugf("Using fee rate %d for the %s deposit", feeRate, unbip(originAssetID))
	} else {
		// Account-based wallets don't price a rate to check here, but the
		// deposit is a plain Send of atoms, so Available (which already
		// accounts for whatever that wallet reserves for its own fee) is
		// the same gate Send itself will apply. Checking it now, before the
		// quote is persisted, avoids committing a doomed quote and leaving
		// a QUOTED record to sit until the deadline timeout for a failure
		// that was already knowable.
		bal, err := originWallet.Wallet.Balance()
		if err != nil {
			return nil, fmt.Errorf("error checking %s balance: %w", unbip(originAssetID), err)
		}
		if bal.Available < sendAtoms {
			return nil, asset.ErrInsufficientBalance
		}
	}

	swap := &IntentsSwap{
		DepositAddress: quote.DepositAddress,
		State:          IntentsStateQuoted,
		OriginAssetID:  originAssetID,
		DestAssetID:    destAssetID,
		OriginAsset:    origin.AssetID,
		DestAsset:      dest.AssetID,
		AtomsIn:        sendAtoms,
		AmountIn:       quote.AmountIn,
		AmountOut:      quote.AmountOut,
		AtomsOut:       atomsOut,
		USDIn:          parseUSD(quote.AmountInUsd),
		USDOut:         parseUSD(quote.AmountOutUsd),
		Recipient:      req.Recipient,
		RefundTo:       req.RefundTo,
		Deadline:       deadline,
		TimeEstimate:   quote.TimeEstimate,
		AppFees:        resp.Request.AppFees,
		QuoteEnvelope:  envelope,
		CreatedAt:      time.Now(),
	}
	if err := eng.db.StoreIntentsSwap(swap); err != nil {
		return nil, fmt.Errorf("error persisting swap record: %w", err)
	}
	eng.log.Infof("Committed swap quote %s: %s → %s (guaranteed min %s), deadline %s",
		quote.DepositAddress,
		originWallet.Info().UnitInfo.FormatAtoms(sendAtoms),
		destWallet.Info().UnitInfo.FormatAtoms(atomsOut),
		destWallet.Info().UnitInfo.FormatAtoms(minCommittedOut),
		deadline.Format(time.RFC3339))

	coin, err := originWallet.Wallet.Send(quote.DepositAddress, sendAtoms, feeRate)
	if err != nil {
		// The wallet recorded no send, so the record stays QUOTED and
		// expires unfunded; poke the poller so its deadline timeout runs
		// even when the ticker was parked with no other active swap. The
		// message claims only that — a Send contract that errored after
		// broadcasting would still be observed by the service through the
		// deposit address, and in any case pays the user's own recipient.
		eng.poke()
		return nil, fmt.Errorf("deposit send failed (no deposit was recorded, the quote will expire): %w", err)
	}

	// The wallet's history has the send's network fee — exact for UTXO
	// wallets, an estimate for wallets that price fees at send time (EVM),
	// which the poller re-captures until the transaction settles. A lookup
	// miss leaves the fee zero for the poller to fill. The fee is priced in
	// USD immediately, while the catalog rate is closest to the fee event.
	var depositFee uint64
	var depositFeeUSD float64
	if tx, err := originWallet.WalletTransaction(ctx, coin.TxID()); err == nil && tx != nil && tx.Fees > 0 {
		depositFee = tx.Fees
		depositFeeUSD = eng.usdValue(ctx, intentsChainID(originAssetID), depositFee)
	}

	// Record the deposit under swapMtx, reloading so a concurrent poll that
	// already advanced the state is not regressed to DEPOSIT_SENT.
	eng.swapMtx.Lock()
	fresh, err := eng.db.IntentsSwap(swap.DepositAddress)
	if err == nil {
		if fresh.State == IntentsStateQuoted {
			fresh.State = IntentsStateDepositSent
		}
		if fresh.DepositTxID == "" {
			fresh.DepositTxID = coin.TxID()
		}
		if fresh.DepositTxFee == 0 {
			fresh.DepositTxFee = depositFee
			fresh.USDDepositFee = depositFeeUSD
		}
		if err := eng.db.StoreIntentsSwap(fresh); err != nil {
			eng.log.Errorf("Error updating swap record %s after deposit: %v", swap.DepositAddress, err)
		}
		swap = fresh
	} else {
		// The reload failed, so a concurrent writer's state cannot be
		// honored — but the deposit was broadcast and must be recorded.
		// The local record still holds every field (including CreatedAt);
		// persist it as DEPOSIT_SENT with the txid. Without this the record
		// stays QUOTED with no txid, and a later timeout would report "no
		// funds moved" for a deposit that did move.
		eng.log.Errorf("Error reloading swap record %s after deposit: %v", swap.DepositAddress, err)
		swap.State = IntentsStateDepositSent
		swap.DepositTxID = coin.TxID()
		swap.DepositTxFee = depositFee
		swap.USDDepositFee = depositFeeUSD
		if err := eng.db.StoreIntentsSwap(swap); err != nil {
			eng.log.Errorf("Error storing swap record %s after deposit: %v", swap.DepositAddress, err)
		}
	}
	eng.swapMtx.Unlock()
	eng.log.Infof("Swap %s deposit broadcast: %s tx %s (fee %d atoms)",
		swap.DepositAddress, unbip(originAssetID), swap.DepositTxID, swap.DepositTxFee)
	if err := eng.client.SubmitDeposit(ctx, swap.DepositAddress, swap.DepositTxID); err != nil {
		eng.log.Warnf("Deposit hint submission failed (service will detect on-chain): %v", err)
	} else {
		eng.log.Debugf("Deposit txid hint submitted for swap %s", swap.DepositAddress)
	}

	c.notify(newIntentsSwapNote(swap, "Swap deposit sent",
		fmt.Sprintf("Swapping %s for %s. Deposit %s broadcast.",
			strings.ToUpper(unbip(originAssetID)), strings.ToUpper(unbip(destAssetID)), swap.DepositTxID),
		db.Poke))
	c.updateAssetBalance(originAssetID)
	eng.poke()

	return swap, nil
}

// IntentsSwaps returns all persisted swap records, newest first.
func (c *Core) IntentsSwaps() ([]*IntentsSwap, error) {
	eng, err := c.intentsEngine()
	if err != nil {
		return nil, err
	}
	return eng.db.IntentsSwaps()
}

// IntentsRefresh polls the service for one swap immediately.
func (c *Core) IntentsRefresh(ctx context.Context, depositAddress string) (*IntentsSwap, error) {
	eng, err := c.intentsEngine()
	if err != nil {
		return nil, err
	}
	swap, err := eng.db.IntentsSwap(depositAddress)
	if err != nil {
		return nil, fmt.Errorf("no swap record for %s: %w", depositAddress, err)
	}
	// An Inferred terminal state is still correctable by the service; a
	// manual refresh may adopt a later service-reported status.
	if !swap.Terminal() || swap.Inferred {
		if err := eng.refreshSwap(ctx, swap); err != nil {
			return nil, err
		}
		// refreshSwap persists any status change to its own reloaded copy;
		// re-read so the caller receives the refreshed record rather than
		// the pre-refresh one.
		if swap, err = eng.db.IntentsSwap(depositAddress); err != nil {
			return nil, fmt.Errorf("error reloading swap record for %s: %w", depositAddress, err)
		}
	}
	return swap, nil
}

// intentsReconstructProbeLimit caps, per wallet, how many recent outgoing
// transactions are probed against the service during reconstruction.
const intentsReconstructProbeLimit = 25

// storeReconstructed persists a rebuilt swap record only when no record for
// its deposit address already exists, and reports whether it stored one.
// Reconstruction probes against a snapshot of known addresses taken at the
// start of the run, so a swap created live in between could otherwise be
// clobbered here — its signature-verified quote envelope replaced by the
// non-verifiable status-endpoint copy, its CreatedAt reset, and a
// concurrent state update regressed. A live record is authoritative over a
// rebuilt one, so the existence check runs under swapMtx at store time.
func (e *intentsEngine) storeReconstructed(swap *IntentsSwap) (stored bool, err error) {
	e.swapMtx.Lock()
	defer e.swapMtx.Unlock()
	switch _, err := e.db.IntentsSwap(swap.DepositAddress); {
	case err == nil:
		return false, nil // already tracked; leave the live record intact
	case !errors.Is(err, db.ErrIntentsSwapNotFound):
		return false, err
	}
	if err := e.db.StoreIntentsSwap(swap); err != nil {
		return false, err
	}
	return true, nil
}

// IntentsReconstruct rebuilds swap records lost with local state (e.g.
// after a seed restore) by probing the service's status endpoint with the
// recipients of recent outgoing transactions. Deposit addresses are
// unique per swap, so a hit identifies the swap unambiguously. Records
// rebuilt this way carry the service's re-serialized quote, which is not
// signature-verifiable, and are flagged Reconstructed.
func (c *Core) IntentsReconstruct(ctx context.Context) (found int, err error) {
	eng, err := c.intentsEngine()
	if err != nil {
		return 0, err
	}
	if !eng.reconstructing.CompareAndSwap(false, true) {
		return 0, errors.New("a reconstruction run is already in progress")
	}
	defer eng.reconstructing.Store(false)

	cat, err := eng.freshCatalog(ctx)
	if err != nil {
		return 0, err
	}
	resolveChain := func(assetID string) (uint32, *intents.Token, bool) {
		chainID, native, ok := cat.AssetChain(assetID)
		if !ok {
			return 0, nil, false
		}
		tok := cat.ByAssetID(assetID)
		if native {
			return chainID, tok, true
		}
		// A token side maps to the registered wallet token with the same
		// contract on that chain, when one exists.
		if ra := asset.Asset(chainID); ra != nil {
			for tokenID, rtok := range ra.Tokens {
				if strings.EqualFold(rtok.ContractAddress, tok.ContractAddress) {
					return tokenID, tok, true
				}
			}
		}
		return 0, nil, false
	}

	known := make(map[string]bool)
	swaps, err := eng.db.IntentsSwaps()
	if err != nil {
		return 0, err
	}
	for _, s := range swaps {
		known[s.DepositAddress] = true
	}
	eng.log.Debugf("Probing recent outgoing transactions for lost swap records (%d already known)", len(known))

	for _, w := range c.xcWallets() {
		if !w.connected() {
			continue
		}
		resp, err := w.TxHistory(&txdb.TxHistoryRequest{N: intentsReconstructProbeLimit})
		if err != nil {
			eng.log.Warnf("Error reading %s tx history: %v", unbip(w.AssetID), err)
			continue
		}
		for _, tx := range resp.Txs {
			if ctx.Err() != nil {
				return found, ctx.Err()
			}
			if tx.Type != txdb.Send || tx.Recipient == nil || known[*tx.Recipient] {
				continue
			}
			known[*tx.Recipient] = true // probe each address once

			status, err := eng.client.Status(ctx, *tx.Recipient)
			// Be polite to the open endpoint: space every probe, hit or
			// miss. Nearly all probed recipients are not deposit
			// addresses, so a throttle only on stored hits would leave
			// the common path an unthrottled burst.
			select {
			case <-time.After(250 * time.Millisecond):
			case <-ctx.Done():
				return found, ctx.Err()
			}
			if errors.Is(err, intents.ErrSwapNotFound) {
				continue
			}
			if err != nil {
				eng.log.Warnf("Status probe failed for %s: %v", *tx.Recipient, err)
				continue
			}
			swap, err := swapFromStatus(resolveChain, w.AssetID, *tx.Recipient, tx.ID, status)
			if err != nil {
				eng.log.Warnf("Error reconstructing swap %s: %v", *tx.Recipient, err)
				continue
			}
			// An origin that resolves to a different chain than the probed
			// wallet means the address matched a swap that did not originate
			// here (EVM address formats collide across chains), so the probed
			// transaction is not this swap's deposit. Un-mark the address so
			// the right chain's wallet can probe it later in the walk.
			if intentsChainID(swap.OriginAssetID) != intentsChainID(w.AssetID) {
				eng.log.Debugf("Skipping probed address %s: origin asset %s is not on the %s chain",
					*tx.Recipient, swap.OriginAsset, unbip(w.AssetID))
				delete(known, *tx.Recipient)
				continue
			}
			// The probed history transaction is the deposit send; its
			// recorded fee is the only shot at the fee for a swap that is
			// already terminal (the poller will never revisit it).
			swap.DepositTxFee = tx.Fees
			stored, err := eng.storeReconstructed(swap)
			if err != nil {
				return found, err
			}
			if !stored {
				continue // a live record for this address appeared mid-run
			}
			found++
			eng.log.Infof("Recovered swap record %s (%s → %s, state %s)", swap.DepositAddress,
				intentsAssetLabel(swap.OriginAssetID, swap.OriginAsset),
				intentsAssetLabel(swap.DestAssetID, swap.DestAsset), swap.State)
			c.notify(newIntentsSwapNote(swap, "Swap record recovered",
				fmt.Sprintf("Recovered a swap to deposit address %s.", swap.DepositAddress), db.Poke))
			// A record rebuilt already terminal is never polled again, so
			// refreshSwap's payout recording will not run for it. Hand the
			// service-reported txids to the receiving wallet here — this is
			// the seed-restore case IncomingTxRecorder exists for. The call
			// is a no-op for non-terminal states, and recording is
			// idempotent wallet-side.
			eng.recordIncomingTxs(swap)
		}
	}
	if found > 0 {
		eng.log.Infof("Reconstruction recovered %d swap record(s)", found)
		eng.poke()
	} else {
		eng.log.Debugf("Reconstruction found no unknown swap records")
	}
	return found, nil
}

// intentsAssetUnknown marks a swap side whose chain could not be resolved
// from the catalog (e.g. a since-delisted asset in a reconstructed
// record). It is deliberately not a valid BIP-44 ID, so it is never
// confused with a real chain such as BTC (0).
const intentsAssetUnknown = ^uint32(0)

// intentsAssetLabel returns a display label for a swap-side asset,
// preferring the wallet symbol and falling back to the Intents asset ID
// string when the chain is unknown (some reconstructed records).
func intentsAssetLabel(assetID uint32, intentsAssetID string) string {
	if assetID == intentsAssetUnknown {
		return intentsAssetID
	}
	return strings.ToUpper(unbip(assetID))
}

// intentsChainResolver maps an Intents asset ID to its wallet chain asset
// ID and the catalog token (for its decimals). Implemented over the
// catalog by IntentsReconstruct.
type intentsChainResolver func(intentsAssetID string) (uint32, *intents.Token, bool)

// swapFromStatus builds a Reconstructed swap record from a status
// response. Both sides are resolved through the catalog (resolveChain);
// an unresolved destination is recorded as intentsAssetUnknown rather
// than 0, which would be misread as BTC. The origin must be resolved
// too, not taken from the probed wallet: an EVM parent wallet's history
// includes its tokens' sends, so a token-origin swap surfaces under the
// parent's probe, and recording it as the parent's native asset would
// convert amounts at the wrong unit scale. An unresolvable origin (e.g.
// a since-delisted asset) falls back to probedAssetID with zero atoms
// fields.
func swapFromStatus(resolveChain intentsChainResolver, probedAssetID uint32, depositAddress, depositTxID string, status *intents.StatusResponse) (*IntentsSwap, error) {
	if status.QuoteResponse == nil {
		return nil, fmt.Errorf("status carries no quote")
	}
	echo := &status.QuoteResponse.Request
	quote := &status.QuoteResponse.Quote

	destAssetID := intentsAssetUnknown
	var destTok *intents.Token
	if id, tok, ok := resolveChain(echo.DestinationAsset); ok {
		destAssetID, destTok = id, tok
	}
	originAssetID := probedAssetID
	var originTok *intents.Token
	if id, tok, ok := resolveChain(echo.OriginAsset); ok {
		originAssetID, originTok = id, tok
	}

	// Reconstruction is best-effort: an unresolvable side or a bad amount
	// string leaves the atoms field zero rather than dropping the record.
	atoms := func(assetID uint32, tok *intents.Token, amt string) uint64 {
		if assetID == intentsAssetUnknown || tok == nil || amt == "" {
			return 0
		}
		unitInfo, err := asset.UnitInfo(assetID)
		if err != nil {
			return 0
		}
		v, err := fromIntentsAmount(amt, &unitInfo, tok.Decimals)
		if err != nil {
			return 0
		}
		return v
	}

	// Prefer the realized fill over the quoted output, as mergeStatus does
	// for live records: history shows what was actually delivered. A
	// reconstructed record's AmountOut already matching the details means a
	// later poll's realizedAtomsOut will never revisit it, so it must be
	// converted here.
	amountOut := quote.AmountOut
	if status.SwapDetails.AmountOut != "" {
		amountOut = status.SwapDetails.AmountOut
	}

	// The status endpoint's re-serialized quote is the copy least likely
	// to carry a well-formed deadline. A parse failure must not produce a
	// zero Deadline: applyTimeout would read it as long past and
	// immediately fail the swap, terminally. Mirror IntentsExecute's
	// fallback instead.
	deadline, err := time.Parse(time.RFC3339, quote.Deadline)
	if err != nil {
		deadline = time.Now().Add(intentsDeadline(originAssetID))
	}
	state := status.Status
	if state == intents.StatusPendingDeposit {
		state = IntentsStateDepositSent
	}
	envelope, err := status.QuoteResponse.Envelope()
	if err != nil {
		envelope = nil
	}

	// The re-serialized quote preserves the service's original USD pricing,
	// superseded by the swap details' execution-time pricing when reported.
	// USDDepositFee and USDRefunded stay zero: their event-time rates are
	// unknowable after the fact.
	usdIn, usdOut := parseUSD(quote.AmountInUsd), parseUSD(quote.AmountOutUsd)
	if usd := parseUSD(status.SwapDetails.AmountInUsd); usd != 0 {
		usdIn = usd
	}
	if usd := parseUSD(status.SwapDetails.AmountOutUsd); usd != 0 {
		usdOut = usd
	}

	return &IntentsSwap{
		DepositAddress: depositAddress,
		DepositMemo:    quote.DepositMemo,
		State:          state,
		OriginAssetID:  originAssetID,
		DestAssetID:    destAssetID,
		OriginAsset:    echo.OriginAsset,
		DestAsset:      echo.DestinationAsset,
		// The quote's own AmountIn, never echo.Amount: for an EXACT_OUTPUT
		// request the echoed amount is the destination amount, and recording
		// it as the input would misprice the origin side. For exact-input the
		// two agree. This mirrors what IntentsExecute records.
		AtomsIn:        atoms(originAssetID, originTok, quote.AmountIn),
		AmountIn:       quote.AmountIn,
		AmountOut:      amountOut,
		AtomsOut:       atoms(destAssetID, destTok, amountOut),
		USDIn:          usdIn,
		USDOut:         usdOut,
		Recipient:      echo.Recipient,
		RefundTo:       echo.RefundTo,
		Deadline:       deadline,
		TimeEstimate:   quote.TimeEstimate,
		AppFees:        echo.AppFees,
		DepositTxID:    depositTxID,
		NearTxHashes:   status.SwapDetails.NearTxHashes,
		DestinationTxs: txHashes(status.SwapDetails.DestinationChainTxs),
		RefundTxs:      refundTxHashes(status.SwapDetails.OriginChainTxs, depositTxID),
		RefundedAmount: status.SwapDetails.RefundedAmount,
		RefundedAtoms:  atoms(originAssetID, originTok, status.SwapDetails.RefundedAmount),
		RefundReason:   status.SwapDetails.RefundReason,
		QuoteEnvelope:  envelope,
		Reconstructed:  true,
		CreatedAt:      time.Now(),
	}, nil
}
