// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package wallet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/utxowallet/bisonwire"
	"github.com/bisoncraft/caribou/wallet/utxowallet/chain"
	"github.com/bisoncraft/caribou/wallet/utxowallet/electrum"
)

const (
	// feeEstimateConfTarget is the confirmation target for the electrum fee
	// estimate. A target of 1 tends to produce volatile estimatesmartfee values.
	feeEstimateConfTarget int32 = 2
	// feeEstimateTimeout bounds the whole fee-estimate attempt, so slow or
	// unreachable servers cannot stall the caller. proxiedFeeEstimateTimeout
	// replaces it when the short-lived connections go through a proxy.
	feeEstimateTimeout        = 15 * time.Second
	proxiedFeeEstimateTimeout = 25 * time.Second
	// walletServerFeeTimeout bounds the request over the wallet's existing
	// server connection, so a slow wallet server leaves time for the
	// short-lived connections. A round trip on an existing Tor circuit can
	// take longer than a direct one, and giving up on it means building
	// new circuits, so a proxied request gets
	// proxiedWalletServerFeeTimeout, which still leaves the proxied total
	// room for two short-lived connections.
	walletServerFeeTimeout        = 3 * time.Second
	proxiedWalletServerFeeTimeout = 5 * time.Second
	// fallbackServerFeeTimeout bounds each short-lived connection, dial
	// included, so one hanging server leaves time for the next. A proxied
	// connection builds an isolated Tor circuit first and gets
	// proxiedFallbackServerFeeTimeout.
	fallbackServerFeeTimeout        = 6 * time.Second
	proxiedFallbackServerFeeTimeout = 10 * time.Second
)

// FeeRate returns a fee-rate estimate in atoms per byte (e.g. sats/vByte)
// from an electrum server.
//
// When the wallet's own electrum backend is running, the estimate comes over
// its existing wallet-server connection, which already carries the configured
// proxy and the server pool's certificate and quarantine policy. Otherwise
// (the neutrino backend, which cannot estimate fees itself, an electrum
// backend not yet connected, or one whose server gave no estimate), FeeRate
// opens a short-lived connection to each of the wallet's configured servers
// in turn, through the configured proxy. Those connections enforce shipped
// certificate pins but are outside the server pool, so learned pins do not
// apply there. On mainnet, servers those connections cannot authenticate
// (plain tcp other than onion, or SkipVerify without a shipped pin) are
// skipped. So are servers the electrum backend's pool has quarantined, when
// that backend exists: a server refused for breaking a header rule is not
// asked for a fee rate either.
//
// The wallet-server request and each short-lived connection have their own
// time limits within the overall one, so no single slow server uses up the
// whole attempt.
//
// The estimate is electrum's blockchain.estimatefee (the backing daemon's
// estimatesmartfee), which is of variable quality, so it is intended as a
// fallback after external fee-rate APIs. It returns an error when no server
// can provide an estimate, in which case the caller has no rate and
// fee-dependent operations must error rather than substitute a default.
func (w *Wallet) FeeRate(ctx context.Context) (uint64, error) {
	total, walletServer, perServer := feeEstimateTimeout, walletServerFeeTimeout, fallbackServerFeeTimeout
	if w.torProxy != "" {
		total, walletServer, perServer = proxiedFeeEstimateTimeout,
			proxiedWalletServerFeeTimeout, proxiedFallbackServerFeeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()

	// One snapshot of the published chain client; Synchronize and Stop set
	// and clear it under chainClientLock.
	client := w.ChainClient()
	eb, isElectrum := client.(chain.ElectrumBackend)
	cb, canReport := client.(connectionReporter)
	var quarantined func(addr string) bool
	if isElectrum {
		if q, ok := eb.Network().(quarantineReporter); ok {
			quarantined = q.Quarantined
		}
	}
	if isElectrum && canReport && cb.Connected() {
		wctx, wcancel := context.WithTimeout(ctx, walletServer)
		rate, err := feeRateFrom(wctx, eb.Network())
		wcancel()
		if err == nil {
			return rate, nil
		}
		log.Debugf("Electrum fee estimate from the wallet server failed, trying "+
			"short-lived connections: %v", err)
	}

	servers := w.chainParams.ElectrumServers
	if len(servers) == 0 {
		return 0, errors.New("wallet: no electrum servers configured for fee estimation")
	}
	// The genesis hash, when known, lets NewNode reject a server on the wrong
	// chain; an empty string skips that check.
	var genesis string
	if w.chainParams.GenesisHash != nil {
		genesis = w.chainParams.GenesisHash.String()
	}

	mainnet := w.chainParams.Name == "mainnet"
	var lastErr error
	for _, srv := range servers {
		if ctx.Err() != nil {
			break
		}
		if mainnet && !dialAuthenticates(srv) {
			continue
		}
		if quarantined != nil && quarantined(srv.Addr) {
			continue
		}
		sctx, scancel := context.WithTimeout(ctx, perServer)
		rate, err := electrumFeeRate(sctx, srv, w.torProxy, genesis, bisonwire.Chain(w.chainParams.Chain))
		scancel()
		if err != nil {
			lastErr = err
			continue
		}
		return rate, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no estimate returned")
	}
	return 0, fmt.Errorf("wallet: electrum fee estimate failed: %w", lastErr)
}

// dialAuthenticates reports whether a short-lived connection to srv, outside
// the server pool, authenticates the server: an onion address, a shipped
// certificate pin, or CA verification.
func dialAuthenticates(srv *electrum.ServerAddr) bool {
	switch {
	case srv.Onion:
		return true
	case srv.Proto != "ssl":
		return false
	default:
		return len(srv.Cert) > 0 || !srv.SkipVerify
	}
}

// connectionReporter is implemented by chain clients that report whether they
// hold a live server connection, as the electrum wallet backend does.
type connectionReporter interface {
	Connected() bool
}

// quarantineReporter is implemented by the electrum network: it reports
// whether its server pool currently excludes the server at addr for
// misbehavior.
type quarantineReporter interface {
	Quarantined(addr string) bool
}

// feeEstimator is the electrum fee-estimate call shared by a single
// connection and the wallet's electrum network.
type feeEstimator interface {
	EstimateFee(ctx context.Context, confTarget int32) (int64, error)
}

// feeRateFrom requests a fee estimate and returns it in atoms per byte.
func feeRateFrom(ctx context.Context, est feeEstimator) (uint64, error) {
	satsPerKB, err := est.EstimateFee(ctx, feeEstimateConfTarget)
	if err != nil {
		return 0, err
	}
	if satsPerKB <= 0 {
		return 0, errors.New("electrum: non-positive fee estimate")
	}
	return uint64(util.IntDivUp(satsPerKB, 1000)), nil // sats/kB => sats/vByte
}

// electrumFeeRate dials a single electrum server for chainID, through torProxy
// when it is set, requests a fee estimate, and returns it in atoms per byte.
// The connection is closed before returning.
func electrumFeeRate(ctx context.Context, srv *electrum.ServerAddr, torProxy, genesis string,
	chainID bisonwire.Chain) (uint64, error) {

	node, err := electrum.NewNode(ctx, srv, torProxy, genesis, chainID)
	if err != nil {
		return 0, err
	}
	defer node.Close()
	return feeRateFrom(ctx, node)
}
