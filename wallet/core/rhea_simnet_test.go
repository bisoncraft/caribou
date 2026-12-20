//go:build !harness && !botlive

package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encrypt"
	oneclickmock "github.com/bisoncraft/caribou/util/testing/one-click"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

const simUSDC = "usdc.test.near"

// simnetRig is a Core on simnet whose lending engine and 1Click client
// talk HTTP to the simnet mock (util/testing/one-click) with its RHEA
// world, through the same wiring the app uses (startRheaEngine with a
// RheaTest configuration). The mock's BTC side is in memory.
type simnetRig struct {
	rig   *testRig
	c     *Core
	eng   *rheaEngine
	btc   *oneclickmock.MemDriver
	world *oneclickmock.RheaWorld
	tw    *TXCWallet
	url   string
	hs    *httptest.Server
}

func newSimnetRig(t *testing.T) *simnetRig {
	t.Helper()
	btc := oneclickmock.NewMemDriver("btc")
	srv, err := oneclickmock.New(&oneclickmock.Config{
		Drivers:         map[string]oneclickmock.Driver{"btc": btc},
		ProcessingDelay: time.Millisecond,
		Rhea:            &oneclickmock.RheaConfig{BlockInterval: 5 * time.Millisecond},
		Logger:          log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(tCtx)
	t.Cleanup(cancel)
	srv.Run(ctx)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return newSimnetWallet(t, btc, srv.Rhea(), hs)
}

// device starts another wallet on the same seed against the rig's mock, as
// a second installation would be: its own database, from empty.
func (r *simnetRig) device(t *testing.T) *simnetRig {
	t.Helper()
	return newSimnetWallet(t, r.btc, r.world, r.hs)
}

// newSimnetWallet starts a wallet against a running mock.
func newSimnetWallet(t *testing.T, btc *oneclickmock.MemDriver, world *oneclickmock.RheaWorld, hs *httptest.Server) *simnetRig {
	t.Helper()
	var err error
	r := &simnetRig{rig: newTestRig(), btc: btc, world: world, url: hs.URL, hs: hs}
	t.Cleanup(r.rig.shutdown)
	c := r.rig.core
	r.c = c
	c.net = util.Simnet
	cc := &copyCrypter{}
	c.reCrypter = func([]byte, []byte) (encrypt.Crypter, error) { return cc, nil }
	c.setRheaIdentities(c.creds().EncSeed) // the test crypter stores the seed in the clear

	ieng := newTestIntentsEngine(r.rig)
	_, pub := oneclickmock.DevSigningKey()
	if ieng.client, err = intents.NewClient(&intents.Config{BaseURL: hs.URL, SigningKey: pub, AppFees: intentsAppFees()}, tLogger); err != nil {
		t.Fatal(err)
	}
	c.intentsEng.Store(ieng)

	xcw, tw := newTWallet(0)
	tw.info = &asset.WalletInfo{BlockchainClass: asset.BlockchainClassAccount, UnitInfo: tWalletInfo.UnitInfo}
	tw.bal = &asset.Balance{Available: 1e10}
	tw.sendCoin = &tCoin{}
	xcw.address = "bc1qrefund"
	c.wallets[0] = xcw
	if err := xcw.Connect(); err != nil {
		t.Fatal(err)
	}
	r.tw = tw

	dep := *rhea.Simnet
	dep.RelayerAPI = hs.URL + "/rhea/relayer"
	dep.HistoryAPI = hs.URL + "/rhea/data"
	rpc := []string{hs.URL + "/rhea/rpc"}
	c.cfg.RheaTest = &RheaTestConfig{Deployment: &dep, RPCEndpoints: rpc, ArchivalEndpoints: rpc}
	c.startRheaEngine(c.ctx)
	if r.eng, err = c.rheaEngine(); err != nil {
		t.Fatal(err)
	}
	// The host clock follows the simulated chain clock, which a test warps
	// past the admission window.
	r.eng.now = r.world.ChainTime
	r.eng.tickerRates = simnetRates
	return r
}

// simnetRates gives the simnet markets' tickers and NEAR a rate of 1. The
// engine reads it in place of the app's ticker rates, which cover only
// assets registered in this test binary.
func simnetRates() map[string]float64 {
	rates := map[string]float64{rheaGasFiatTicker: 1}
	for _, m := range rhea.Simnet.Markets {
		rates[m.FiatTicker] = 1
	}
	return rates
}

// await polls the engine until the operation reaches state, failing after
// a timeout. Attribution backoff is cleared on each pass in place of
// waiting it out.
func (r *simnetRig) await(t *testing.T, id, state string) *RheaOp {
	t.Helper()
	return r.awaitWhere(t, id, state, func(*RheaOp) bool { return true })
}

// awaitWhere is await with a further condition on the operation.
func (r *simnetRig) awaitWhere(t *testing.T, id, state string, cond func(*RheaOp) bool) *RheaOp {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var op *RheaOp
	for time.Now().Before(deadline) {
		r.eng.clearAttributionBackoff(id)
		r.eng.pollOps(tCtx)
		var err error
		if op, err = r.rig.db.RheaOp(id); err != nil {
			t.Fatal(err)
		}
		if op.State == state && cond(op) {
			return op
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("operation %s reached %s, not %s (%s)", id, op.State, state, op.Notes)
	return nil
}

// openAdmission records the account's first sighting, then advances chain
// time past the admission window.
func (r *simnetRig) openAdmission(t *testing.T) {
	t.Helper()
	if _, err := r.c.RheaAccount(tCtx); err != nil {
		t.Fatalf("RheaAccount: %v", err)
	}
	r.world.Warp(rhea.MaxDeadlineWindow + 3*time.Minute)
	time.Sleep(50 * time.Millisecond) // final blocks carry the warped time
}

// fund credits the MCA's plain balance and waits for the credit to reach
// a final block.
func (r *simnetRig) fund(t *testing.T, mca string, amount int64) {
	t.Helper()
	if err := r.world.Fund(simUSDC, mca, big.NewInt(amount)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
}

// verifyNonces runs the refresh that walks the relayer history and
// advances the nonce checkpoint, which admission pokes in the background.
// The walk's back-off is cleared in place of waiting it out.
func (r *simnetRig) verifyNonces(t *testing.T) {
	t.Helper()
	r.eng.clearWalkBackoff()
	r.eng.refresh(tCtx)
	r.eng.walkMtx.Lock()
	defer r.eng.walkMtx.Unlock()
	for mca, w := range r.eng.lastWalks {
		if w.Error != "" {
			t.Fatalf("nonce walk for %s: %s", mca, w.Error)
		}
	}
}

// TestRheaSimnetEndToEnd runs supply with account creation, withdrawal,
// and both sweeps through the simnet mock over HTTP.
func TestRheaSimnetEndToEnd(t *testing.T) {
	r := newSimnetRig(t)
	c := r.c

	// Supply 0.001 BTC (60 USD at the mock's fallback price), creating the
	// lending account.
	pv, err := c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000)
	if err != nil {
		t.Fatalf("RheaSupplyPreview: %v", err)
	}
	if !pv.Creating || pv.CreationFee == nil || pv.CreationFee.Amount != "600000" || !pv.CreationFee.OneTime {
		t.Fatalf("supply preview %+v", pv)
	}
	op, err := testSupplyExecute(c, tPW, 0, simUSDC, 100_000, pv.MinDelivered, true, pv.CreationFee.Amount)
	if err != nil {
		t.Fatalf("RheaSupplyExecute: %v", err)
	}
	r.deposit(t, op.Leg.DepositAddress, 100_000)
	op = r.await(t, op.ID, db.RheaStateSupplied)
	mca := r.world.MCA(string(c.rheaIdentities()[0].Identity))
	if mca == "" || op.MCA != mca {
		t.Fatalf("supplied to %q, world has %q", op.MCA, mca)
	}
	supplied := r.world.Supplied(mca, simUSDC)
	if op.Supplied != supplied.String() || supplied.Sign() == 0 {
		t.Fatalf("op supplied %s, world %s", op.Supplied, supplied)
	}

	// The first settled reading starts the count at the deposit: no
	// interest yet.
	ms := r.marketSummary(t)
	if ms.Lent.Amount != supplied.String() || ms.Lent.Status != RheaAmountCurrent || ms.InterestAllPeriods.Amount != "0" || ms.Started == nil {
		t.Fatalf("summary after supply: lent %+v, interest %+v", ms.Lent, ms.InterestAllPeriods)
	}

	// Interest: the pool's balance grows by 1% with no new shares, so each
	// share is worth 1% more.
	pool := new(big.Int).Mul(big.NewInt(100_000), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	if err := r.world.Accrue(simUSDC, pool); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	grown := r.world.Supplied(mca, simUSDC)
	earned := new(big.Int).Sub(grown, supplied)
	if earned.Sign() <= 0 || r.world.Shares(mca, simUSDC).Cmp(grown) == 0 {
		t.Fatalf("no interest in the mock: %s -> %s", supplied, grown)
	}
	ms = r.marketSummary(t)
	if ms.Lent.Amount != grown.String() || !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) || !rheaAmountNear(ms.InterestInBalance.Amount, earned) {
		t.Fatalf("summary after interest: lent %+v, interest %+v, in balance %+v, want %s", ms.Lent, ms.InterestAllPeriods, ms.InterestInBalance, earned)
	}

	// Withdraw everything to BTC once admission opens.
	r.openAdmission(t)
	wpv, err := c.RheaWithdrawPreview(tCtx, simUSDC, 0, "")
	if err != nil {
		t.Fatalf("RheaWithdrawPreview: %v", err)
	}
	wop, err := testWithdrawExecute(c, tPW, simUSDC, 0, wpv.Amount, wpv.MinAtomsOut, wpv.Fee)
	if err != nil {
		t.Fatalf("RheaWithdrawExecute: %v", err)
	}
	wop = r.await(t, wop.ID, db.RheaStateWithdrawn)
	if r.world.Nonce(mca) != 1 || wop.Fees != wpv.Fee {
		t.Fatalf("withdrawn: nonce %d, fees %s (%s)", r.world.Nonce(mca), wop.Fees, wop.Notes)
	}
	// The withdrawal took the interest first.
	if sp := wop.Split; sp == nil || !sp.Recorded() || sp.Interest == "" || sp.Interest == "0" {
		t.Fatalf("withdrawal split %+v", wop.Split)
	}
	res, err := c.RheaWithdrawResult(wop.ID)
	if err != nil || !res.Known || res.Fee != wpv.Fee || res.Released == "" {
		t.Fatalf("withdrawal result %+v, %v", res, err)
	}
	// The interest stays counted after the money leaves.
	ms = r.marketSummary(t)
	if !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) || !rheaAmountNear(ms.InterestInBalance.Amount, big.NewInt(0)) {
		t.Fatalf("summary after withdrawal: interest %+v, in balance %+v, want %s", ms.InterestAllPeriods, ms.InterestInBalance, earned)
	}
	left := r.world.Supplied(mca, simUSDC)
	if res, err = c.RheaWithdrawResult(wop.ID); err != nil || res.Remaining != left.String() || ms.Lent.Amount != left.String() ||
		res.RemainingAt == nil || !res.RemainingAt.Equal(*ms.Lent.Time) {
		t.Fatalf("after withdrawal: result %+v (%v), lent %+v, world %s", res, err, ms.Lent, left)
	}
	if r.btc.Sent("bc1qrefund").Sign() == 0 {
		t.Fatalf("no BTC paid out")
	}

	// A plain balance of unknown origin is swept back into supply.
	r.fund(t, mca, 1_000_000)
	r.verifyNonces(t)
	spv, err := c.RheaSweepPreview(tCtx, simUSDC, nil, "")
	if err != nil {
		t.Fatalf("RheaSweepPreview: %v", err)
	}
	if spv.Recovered != "1000000" || spv.Attributed != "0" {
		t.Fatalf("sweep preview %+v", spv)
	}
	sop, err := testSweepExecute(c, tPW, simUSDC, nil, "", 0, spv.Fee)
	if err != nil {
		t.Fatalf("RheaSweepExecute: %v", err)
	}
	sop = r.await(t, sop.ID, db.RheaStateSupplied)
	if sop.Supplied != "1000000" || sop.Fees != spv.Fee {
		t.Fatalf("swept into supply: %+v (%s)", sop, sop.Notes)
	}

	// And another out to the wallet.
	r.fund(t, mca, 1_000_000)
	r.verifyNonces(t)
	var dest uint32
	opv, err := c.RheaSweepPreview(tCtx, simUSDC, &dest, "")
	if err != nil {
		t.Fatalf("RheaSweepPreview out: %v", err)
	}
	oop, err := testSweepExecute(c, tPW, simUSDC, &dest, "", opv.MinAtomsOut, opv.Fee)
	if err != nil {
		t.Fatalf("RheaSweepExecute out: %v", err)
	}
	r.await(t, oop.ID, db.RheaStateWithdrawn)
	if n := r.world.Nonce(mca); n != 3 {
		t.Fatalf("nonce %d after three businesses", n)
	}
}

// marketSummary refreshes the engine, which reads the account's positions,
// and returns the USDC market's lending summary.
func (r *simnetRig) marketSummary(t *testing.T) *RheaMarketSummary {
	t.Helper()
	r.eng.refresh(tCtx)
	pf, err := r.c.RheaPortfolio()
	if err != nil {
		t.Fatalf("RheaPortfolio: %v", err)
	}
	if pf.Lending == nil {
		t.Fatalf("no lending summary")
	}
	for _, ms := range pf.Lending.Markets {
		if ms.TokenID == simUSDC {
			return ms
		}
	}
	t.Fatalf("no USDC market in %+v", pf.Lending)
	return nil
}

// rheaAmountNear reports whether a summary amount is within one base unit
// of want: the summary scales internal amounts down once, after summing,
// and the mock scales each balance down on its own.
func rheaAmountNear(amount string, want *big.Int) bool {
	v, ok := new(big.Int).SetString(amount, 10)
	if !ok {
		return false
	}
	d := new(big.Int).Sub(v, want)
	return d.CmpAbs(big.NewInt(1)) <= 0
}

// supplyCreating supplies 0.001 BTC to USDC, creating the account, and
// returns the operation once it reaches state.
func (r *simnetRig) supplyCreating(t *testing.T, state string) *RheaOp {
	t.Helper()
	pv, err := r.c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000)
	if err != nil {
		t.Fatalf("RheaSupplyPreview: %v", err)
	}
	op, err := testSupplyExecute(r.c, tPW, 0, simUSDC, 100_000, pv.MinDelivered, true, pv.CreationFee.Amount)
	if err != nil {
		t.Fatalf("RheaSupplyExecute: %v", err)
	}
	r.deposit(t, op.Leg.DepositAddress, 100_000)
	return r.await(t, op.ID, state)
}

// withdraw executes a withdrawal of amount (empty for the most) to BTC.
func (r *simnetRig) withdraw(t *testing.T, amount string) *RheaOp {
	t.Helper()
	pv, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, amount)
	if err != nil {
		t.Fatalf("RheaWithdrawPreview: %v", err)
	}
	op, err := testWithdrawExecute(r.c, tPW, simUSDC, 0, pv.Amount, pv.MinAtomsOut, pv.Fee)
	if err != nil {
		t.Fatalf("RheaWithdrawExecute: %v", err)
	}
	return op
}

// deposit credits a BTC deposit to a swap's deposit address and tells the
// mock, which otherwise finds it on its next poll.
func (r *simnetRig) deposit(t *testing.T, addr string, atoms int64) {
	t.Helper()
	r.btc.Credit(addr, big.NewInt(atoms))
	resp, err := http.Post(r.url+"/v0/deposit/submit", "application/json",
		bytes.NewReader([]byte(`{"depositAddress":"`+addr+`","txHash":"simnet-btc-deposit"}`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// restart stops the running engine and waits for its loop to exit, then
// starts a replacement on the same Core and mock. With wipe, every local
// lending operation and account record is discarded first: a restore of
// the same seed into a clean database.
func (r *simnetRig) restart(t *testing.T, wipe bool) {
	t.Helper()
	old := r.eng
	old.stop()
	if wipe {
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaOps = nil
		r.rig.db.rheaAccounts = nil
		r.rig.db.rheaReadings = nil
		r.rig.db.rheaMtx.Unlock()
	}
	r.c.startRheaEngine(r.c.ctx)
	eng, err := r.c.rheaEngine()
	if err != nil || eng == old {
		t.Fatalf("engine not replaced: %v", err)
	}
	eng.now = r.world.ChainTime
	eng.tickerRates = simnetRates
	r.eng = eng
}

// account returns the stored account record for the rig's identity.
func (r *simnetRig) account(t *testing.T) *db.RheaAccount {
	t.Helper()
	id := r.c.rheaIdentities()[0]
	acct, err := r.rig.db.RheaAccount(rhea.Simnet.AccountManager, uint32(id.Version), string(id.Identity))
	if err != nil {
		t.Fatalf("account record: %v", err)
	}
	return acct
}

// walkError runs the nonce walk and returns its error text ("" on
// success).
func (r *simnetRig) walkError(mca string) string {
	r.eng.clearWalkBackoff()
	r.eng.refresh(tCtx)
	r.eng.walkMtx.Lock()
	defer r.eng.walkMtx.Unlock()
	if w := r.eng.lastWalks[mca]; w != nil {
		return w.Error
	}
	return ""
}

// force arms a 1Click outcome for the next swap.
func (r *simnetRig) force(t *testing.T, outcome string) {
	t.Helper()
	resp, err := http.Post(r.url+"/test/force", "application/json", bytes.NewReader([]byte(`{"outcome":"`+outcome+`"}`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// TestRheaSimnetFaults drives the engine through the mock's fault
// injections.
func TestRheaSimnetFaults(t *testing.T) {
	t.Run("lost relayer reply", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		// The withdrawal finds its exec through the relayer history, which
		// lists Caribou's requests here only with ListAllRequests. On
		// mainnet the history does not list them, so a withdrawal whose
		// reply is lost and whose exec is missing from the batch result
		// stays NONCE_CONSUMED_UNATTRIBUTED.
		r.world.SetFaults(oneclickmock.RheaFaults{LostResponses: 1, ListAllRequests: true})
		op := r.withdraw(t, "1000000")
		if op.State != db.RheaStateSubmitUnknown {
			t.Fatalf("lost reply: %s", op.State)
		}
		// The identical resubmission fails on the consumed nonce; the
		// original exec is found and attributed.
		op = r.await(t, op.ID, db.RheaStateWithdrawn)
		if !strings.Contains(op.Notes, "fee paid true") {
			t.Fatalf("notes: %s", op.Notes)
		}
	})

	t.Run("failed Withdraw", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FailWithdraws: 1})
		op := r.await(t, r.withdraw(t, "1000000").ID, db.RheaStateExecFailed)
		if op.Fees == "" || op.Stranded != "" || op.Active() {
			t.Fatalf("failed Withdraw: %+v (%s)", op, op.Notes)
		}
	})

	t.Run("refunded withdrawal leg", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		r.force(t, "REFUND")
		op := r.await(t, r.withdraw(t, "1000000").ID, db.RheaStateStranded)
		mca := op.MCA
		if r.world.Balance(simUSDC, mca).String() != op.Stranded || op.Stranded == "" {
			t.Fatalf("stranded %s, MCA holds %s (%s)", op.Stranded, r.world.Balance(simUSDC, mca), op.Notes)
		}
		// The attributed refund is swept back into supply.
		r.verifyNonces(t)
		pv, err := r.c.RheaSweepPreview(tCtx, simUSDC, nil, "")
		if err != nil {
			t.Fatalf("RheaSweepPreview: %v", err)
		}
		if pv.Attributed != op.Stranded || pv.Recovered != "0" {
			t.Fatalf("sweep preview %+v", pv)
		}
		sop, err := testSweepExecute(r.c, tPW, simUSDC, nil, "", 0, pv.Fee)
		if err != nil {
			t.Fatalf("RheaSweepExecute: %v", err)
		}
		// The sweep's transfer out, at its own block, takes the refund's
		// record.
		sop = r.await(t, sop.ID, db.RheaStateSupplied)
		ops, _ := r.rig.db.RheaOps()
		if a, ids := attributedStranded(ops, mca, simUSDC, nil); a.Sign() != 0 || len(sop.Ledger) == 0 {
			t.Fatalf("after the sweep %s %v attributed; sweep ledger %+v", a, ids, sop.Ledger)
		}
	})

	t.Run("expired deadline", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2, ExecDelay: 300 * time.Millisecond})
		op := r.withdraw(t, "1000000")
		mca := op.MCA
		// Chain time passes the deadline before the exec is included.
		r.world.Warp(rhea.DeadlineWindow + time.Minute)
		time.Sleep(500 * time.Millisecond)
		r.world.Warp(rheaNotExecutedMargin + time.Minute)
		time.Sleep(50 * time.Millisecond)
		op = r.await(t, op.ID, db.RheaStateNotExecuted)
		if !op.Relayer.Unconfirmed || r.world.Nonce(mca) != 0 {
			t.Fatalf("not executed: %+v, nonce %d", op.Relayer, r.world.Nonce(mca))
		}
	})

	t.Run("stale nonce", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2, ExecDelay: 300 * time.Millisecond})
		op := r.withdraw(t, "1000000")
		// Another business consumes the nonce first.
		r.world.SetNonce(op.MCA, 1)
		op = r.await(t, op.ID, db.RheaStateNonceConsumedUnattributed)
		if !op.Active() {
			t.Fatalf("unattributed op inactive")
		}
	})

	t.Run("held receipts", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2, HoldReceipts: true})
		op := r.withdraw(t, "1000000")
		// The exec consumes the nonce while its child receipts wait; the
		// operation stays unresolved and no further business is admitted.
		deadline := time.Now().Add(10 * time.Second)
		for r.world.Nonce(op.MCA) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		for i := 0; i < 20; i++ {
			r.eng.pollOps(tCtx)
			time.Sleep(10 * time.Millisecond)
		}
		if got, _ := r.rig.db.RheaOp(op.ID); got.State != db.RheaStateSubmitted || !strings.Contains(got.Notes, "receipts pending") {
			t.Fatalf("held: %s (%s)", got.State, got.Notes)
		}
		if _, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "1000000"); err == nil {
			t.Fatalf("second withdrawal admitted while receipts are held")
		}
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2})
		r.await(t, op.ID, db.RheaStateWithdrawn)
	})

	t.Run("delivery refused by Burrow", func(t *testing.T) {
		r := newSimnetRig(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2, RejectBurrowDeposits: 1})
		op := r.supplyCreating(t, db.RheaStateStranded)
		if op.Stranded == "" || r.world.Balance(simUSDC, op.MCA).String() != op.Stranded {
			t.Fatalf("stranded %s, MCA holds %s (%s)", op.Stranded, r.world.Balance(simUSDC, op.MCA), op.Notes)
		}
		// The ledger holds the delivery into the new account, the supply
		// transfer out and Burrow's return, each at its receipt's block:
		// the return is above the transfer out.
		if len(op.Ledger) != 3 || !op.Ledger[0].Credit || op.Ledger[1].Credit || !op.Ledger[2].Credit ||
			op.Ledger[2].Height <= op.Ledger[1].Height {
			t.Fatalf("supply ledger %+v", op.Ledger)
		}
		ops, _ := r.rig.db.RheaOps()
		if a, _ := attributedStranded(ops, op.MCA, simUSDC, nil); a.String() != op.Stranded {
			t.Fatalf("attributed %s, stranded %s", a, op.Stranded)
		}
		if a, _ := attributedStranded(ops, op.MCA, simUSDC, &op.Ledger[1].Height); a.Sign() != 0 {
			t.Fatalf("stranded before Burrow's return: %s", a)
		}
	})

	t.Run("forward returned to the account manager", func(t *testing.T) {
		r := newSimnetRig(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2, RejectForwards: 1})
		op := r.supplyCreating(t, db.RheaStateDeliveryUnresolved)
		// Unresolved while receipts are pending too; wait for the evidence.
		op = r.awaitWhere(t, op.ID, db.RheaStateDeliveryUnresolved, func(o *RheaOp) bool { return len(o.Refunds) > 0 })
		if len(op.Refunds) != 1 || op.Refunds[0].Account != rhea.Simnet.AccountManager || !op.Active() {
			t.Fatalf("returned to the account manager: %+v (%s)", op.Refunds, op.Notes)
		}
	})

	t.Run("restart mid-flight", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		op := r.withdraw(t, "1000000")
		// The first engine is stopped before a new one over the same
		// database picks the operation up.
		r.restart(t, false)
		r.await(t, op.ID, db.RheaStateWithdrawn)
	})
}

// TestRheaSimnetLookup runs the restore lookup to each outcome: an account
// found, none, more than one, and the lookup unavailable.
func TestRheaSimnetLookup(t *testing.T) {
	setPending := func(t *testing.T, r *simnetRig) {
		t.Helper()
		if err := r.rig.db.SetRheaLookup(&db.RheaLookup{Pending: true, Status: db.RheaLookupPending}); err != nil {
			t.Fatal(err)
		}
	}
	lookup := func(t *testing.T, r *simnetRig) *db.RheaLookup {
		t.Helper()
		l, err := r.rig.db.RheaLookup()
		if err != nil {
			t.Fatal(err)
		}
		return l
	}

	t.Run("found", func(t *testing.T) {
		r := newSimnetRig(t)
		mca := r.supplyCreating(t, db.RheaStateSupplied).MCA
		// A restore into a clean database: only the flag engages lending.
		r.restart(t, true)
		ids := r.eng.identities()
		if mustEngaged(t, r.eng, ids) {
			t.Fatalf("engaged with no records and no lookup")
		}
		setPending(t, r)
		if !mustEngaged(t, r.eng, ids) {
			t.Fatalf("not engaged while the lookup is pending")
		}
		ms := r.marketSummary(t)
		if l := lookup(t, r); l != nil {
			t.Fatalf("flag after the account was found: %+v", l)
		}
		// The position was found with money in it: interest is counted
		// from the reading that found it, not from the first deposit.
		if ms.Lent.Amount != r.world.Supplied(mca, simUSDC).String() || ms.InterestSince == nil || ms.InterestAllPeriods.Amount != "0" {
			t.Fatalf("found position: lent %+v, since %v, interest %+v", ms.Lent, ms.InterestSince, ms.InterestAllPeriods)
		}
		periods := r.periods(t, mca)
		if len(periods) != 1 || periods[0].Reason != db.RheaPeriodFound {
			t.Fatalf("periods %+v", periods)
		}
	})

	t.Run("none", func(t *testing.T) {
		r := newSimnetRig(t)
		setPending(t, r)
		r.eng.refresh(tCtx)
		if l := lookup(t, r); l != nil {
			t.Fatalf("flag after no account was found: %+v", l)
		}
		if mustEngaged(t, r.eng, r.eng.identities()) {
			t.Fatalf("still engaged after the lookup found nothing")
		}
	})

	t.Run("none at an old block", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		setPending(t, r)
		// The local clock is a week past the final block: its absence of an
		// account says nothing about now.
		r.eng.now = func() time.Time { return r.world.ChainTime().Add(7 * 24 * time.Hour) }
		r.eng.refresh(tCtx)
		if l := lookup(t, r); l == nil || !l.Pending || l.Status != db.RheaLookupUnavailable {
			t.Fatalf("flag after a stale absence: %+v", l)
		}
		if !mustEngaged(t, r.eng, r.eng.identities()) {
			t.Fatalf("not engaged while the lookup is pending")
		}
		r.eng.now = r.world.ChainTime
		r.eng.refresh(tCtx)
		if l := lookup(t, r); l != nil {
			t.Fatalf("flag after a recent absence: %+v", l)
		}
	})

	t.Run("multiple and unavailable", func(t *testing.T) {
		r := newSimnetRig(t)
		setPending(t, r)
		block, err := r.eng.chain.FinalBlock(tCtx)
		if err != nil {
			t.Fatal(err)
		}
		ids := r.eng.identities()
		r.eng.settleLookup(tCtx, ids, &rheaDiscovery{Status: RheaMultiple}, block, nil)
		if l := lookup(t, r); l == nil || !l.Pending || l.Status != db.RheaLookupMultiple {
			t.Fatalf("multiple: %+v", l)
		}
		pf, err := r.c.RheaPortfolio()
		if err != nil || pf.Lending == nil || len(pf.Lending.Incomplete) == 0 {
			t.Fatalf("portfolio with more than one account: %+v, %v", pf, err)
		}
		r.eng.settleLookup(tCtx, ids, &rheaDiscovery{Status: RheaUnavailable, Bindings: []*RheaBinding{{Error: "rpc down"}}}, block, nil)
		if l := lookup(t, r); l == nil || !l.Pending || l.Status != db.RheaLookupUnavailable || l.Error != "rpc down" {
			t.Fatalf("unavailable: %+v", l)
		}
		// An account found but not recorded keeps the flag.
		r.eng.settleLookup(tCtx, ids, &rheaDiscovery{Status: RheaFound, found: &RheaBinding{MCA: "x"}}, block, errors.New("disk full"))
		if l := lookup(t, r); l == nil || !l.Pending || l.Error != "disk full" {
			t.Fatalf("found but not recorded: %+v", l)
		}
	})
}

// TestRheaSimnetRestore restores the identity into a clean database
// against the same mock: no local operation or account record survives.
//
// The mainnet relayer history lists only the requests RHEA's site submits
// with display data, not Caribou's, and the simnet history does the same
// by default, so a restored wallet can't find the execs of its earlier
// requests. It takes them as complete once the nonce has held still for
// the signature window since the gap was seen (the gap assumption), and
// reads nothing below the assumed nonce.
func TestRheaSimnetRestore(t *testing.T) {
	t.Run("restore assumption", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		op := r.await(t, r.withdraw(t, "1000000").ID, db.RheaStateWithdrawn)
		mca := op.MCA

		r.restart(t, true)
		if _, err := r.c.RheaAccount(tCtx); err != nil {
			t.Fatalf("RheaAccount: %v", err)
		}
		// Held for the window, with nothing assumed.
		if _, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "1000000"); !notAdmittedFor(err, RheaAdmitWindow) {
			t.Fatalf("withdrawal during the window: %v", err)
		}
		if a := r.account(t); a.AssumedHeight != 0 || a.VerifiedBelow != 0 {
			t.Fatalf("account during the window: %+v", a)
		}
		// The balance counts during the window: the first reading after the
		// lookup gives the lent amount in full, with interest unknown.
		lentShown := func(when string) *RheaMarketSummary {
			t.Helper()
			ms := r.marketSummary(t)
			pf, err := r.c.RheaPortfolio()
			if err != nil {
				t.Fatalf("RheaPortfolio: %v", err)
			}
			v, ok := new(big.Int).SetString(ms.Value.Amount, 10)
			if !ok || v.Sign() <= 0 || ms.Value.Status != RheaAmountCurrent || pf.Lending.Lookup != nil || len(pf.Lending.Incomplete) != 0 {
				t.Fatalf("balance %s: value %+v, lookup %+v, incomplete %v", when, ms.Value, pf.Lending.Lookup, pf.Lending.Incomplete)
			}
			return ms
		}
		if ms := lentShown("during the window"); ms.InterestAllPeriods.Status != RheaAmountUnknown {
			t.Fatalf("interest during the window: %+v", ms.InterestAllPeriods)
		}

		// Late in the window, a request of another device moves the nonce,
		// which restarts the wait: past the first sight's window, the gap
		// still holds the account, with its own code.
		r.world.Warp(rhea.MaxDeadlineWindow - time.Minute)
		r.world.SetNonce(mca, 2)
		time.Sleep(50 * time.Millisecond)
		r.eng.refresh(tCtx)
		if g := r.account(t).GapSince; g == nil || g.Nonce != 2 {
			t.Fatalf("gap after the nonce moved: %+v", g)
		}
		r.world.Warp(4 * time.Minute)
		time.Sleep(50 * time.Millisecond)
		r.eng.refresh(tCtx)
		if a := r.account(t); a.AssumedHeight != 0 || a.VerifiedBelow != 0 {
			t.Fatalf("assumed before the moved wait is over: %+v", a)
		}
		if _, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "1000000"); !notAdmittedFor(err, RheaAdmitGap) {
			t.Fatalf("withdrawal while the moved gap waits: %v", err)
		}

		// Once the nonce has held still for the wait, it is assumed, the
		// reading settles, and interest counts from it.
		r.world.Warp(rheaGapWait)
		time.Sleep(50 * time.Millisecond)
		ms := r.marketSummary(t)
		a := r.account(t)
		if a.VerifiedBelow != 2 || a.AssumedBelow != 2 || a.AssumedHeight <= a.FirstSeenHeight || a.GapSince != nil {
			t.Fatalf("account after the wait: %+v", a)
		}
		if !ms.Found || ms.Started == nil || ms.InterestAllPeriods.Amount != "0" {
			t.Fatalf("summary after the window: found %v, started %v, interest %+v", ms.Found, ms.Started, ms.InterestAllPeriods)
		}

		// A withdrawal is admitted and executes; this wallet's own request
		// moves the checkpoint, not the assumption.
		r.await(t, r.withdraw(t, "1000000").ID, db.RheaStateWithdrawn)
		r.verifyNonces(t)
		if a := r.account(t); a.VerifiedBelow != 3 || a.AssumedBelow != 2 {
			t.Fatalf("account after a withdrawal: %+v", a)
		}

		// A later request this wallet didn't make holds the account, and
		// the walk then backs off.
		r.world.SetNonce(mca, 4)
		time.Sleep(50 * time.Millisecond)
		if e := r.walkError(mca); !strings.Contains(e, "no exec found for nonce 3") {
			t.Fatalf("walk over a later gap: %q", e)
		}
		if _, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "1000000"); !notAdmittedFor(err, RheaAdmitGap) {
			t.Fatalf("withdrawal admitted over a later gap: %v", err)
		}
		lentShown("over a later gap")
		r.eng.walkMtx.Lock()
		last := r.eng.lastWalks[mca]
		r.eng.walkMtx.Unlock()
		if last == nil || last.RetryAt == nil || !last.RetryAt.After(last.At) {
			t.Fatalf("walk %+v sets no retry", last)
		}
		r.eng.refresh(tCtx)
		r.eng.walkMtx.Lock()
		again := r.eng.lastWalks[mca]
		r.eng.walkMtx.Unlock()
		if again != last {
			t.Fatal("walked during the back-off")
		}
		// It is assumed in turn once the nonce has held still for the wait.
		r.world.Warp(rheaGapWait + time.Minute)
		time.Sleep(50 * time.Millisecond)
		r.eng.refresh(tCtx)
		if a := r.account(t); a.VerifiedBelow != 4 || a.AssumedBelow != 4 || a.GapSince != nil {
			t.Fatalf("account after the later gap's wait: %+v", a)
		}
		if _, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "1000000"); err != nil {
			t.Fatalf("withdrawal after the later gap's wait: %v", err)
		}
	})

	t.Run("completed refund in the account", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		r.force(t, "REFUND")
		wop := r.await(t, r.withdraw(t, "1000000").ID, db.RheaStateStranded)
		mca := wop.MCA

		r.restart(t, true)
		r.openAdmission(t)
		if e := r.walkError(mca); e != "" {
			t.Fatalf("walk: %s", e)
		}
		if a := r.account(t); a.VerifiedBelow != 1 || a.AssumedBelow != 1 {
			t.Fatalf("assumption %+v", a)
		}
		// The refund is discovered as a balance of unknown origin and
		// swept without the operation that put it there.
		pv, err := r.c.RheaSweepPreview(tCtx, simUSDC, nil, "")
		if err != nil {
			t.Fatalf("RheaSweepPreview: %v", err)
		}
		if pv.Attributed != "0" || pv.Recovered != wop.Stranded || pv.Balance != wop.Stranded {
			t.Fatalf("restored sweep preview %+v, refund %s", pv, wop.Stranded)
		}
		sop, err := testSweepExecute(r.c, tPW, simUSDC, nil, "", 0, pv.Fee)
		if err != nil {
			t.Fatalf("RheaSweepExecute: %v", err)
		}
		sop = r.await(t, sop.ID, db.RheaStateSupplied)
		ops, _ := r.rig.db.RheaOps()
		if a, _ := attributedStranded(ops, mca, simUSDC, nil); a.Sign() != 0 {
			t.Fatalf("restored sweep left %s attributed", a)
		}
		if len(ops) != 1 || ops[0].ID != sop.ID {
			t.Fatalf("%d operations after the restore", len(ops))
		}
	})
}

// TestRheaSimnetSecondDevice runs two installations of one seed against
// one mock. The first creates the account and verifies its own take-out by
// its batch; the second, restored, takes out too. The relayer history lists
// neither, so the first sees a gap, waits for the nonce to hold still,
// assumes it, and goes on: its interest counted before the gap is kept, a
// new counting period starts after it, and its next take-out is admitted.
func TestRheaSimnetSecondDevice(t *testing.T) {
	a := newSimnetRig(t)
	sop := a.supplyCreating(t, db.RheaStateSupplied)
	mca := sop.MCA
	a.marketSummary(t)
	pool := new(big.Int).Mul(big.NewInt(100_000), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	if err := a.world.Accrue(simUSDC, pool); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	a.openAdmission(t)
	a.await(t, a.withdraw(t, "1000000").ID, db.RheaStateWithdrawn)
	a.verifyNonces(t)
	if acct := a.account(t); acct.VerifiedBelow != 1 || acct.AssumedHeight != 0 || acct.GapSince != nil {
		t.Fatalf("first device after its take-out: %+v", acct)
	}
	before, ok := new(big.Int).SetString(a.marketSummary(t).InterestAllPeriods.Amount, 10)
	if !ok || before.Sign() <= 0 {
		t.Fatalf("no interest before the gap")
	}

	// The second device, on the same seed, finds the account, assumes the
	// first device's take-out once its window has passed, and takes out.
	b := a.device(t)
	if b.c.rheaIdentities()[0].Identity != a.c.rheaIdentities()[0].Identity {
		t.Fatal("the second device has another identity")
	}
	b.openAdmission(t)
	b.marketSummary(t)
	if acct := b.account(t); acct.MCA != mca || acct.AssumedBelow != 1 || acct.VerifiedBelow != 1 {
		t.Fatalf("second device: %+v", acct)
	}
	b.await(t, b.withdraw(t, "1000000").ID, db.RheaStateWithdrawn)
	if n := a.world.Nonce(mca); n != 2 {
		t.Fatalf("nonce %d after two take-outs", n)
	}

	// The first device sees the gap: take-outs wait, and the balance shows.
	ms := a.marketSummary(t)
	acct := a.account(t)
	if g := acct.GapSince; g == nil || g.Nonce != 2 || acct.VerifiedBelow != 1 {
		t.Fatalf("first device over the gap: %+v", acct)
	}
	if _, err := a.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "1000000"); !notAdmittedFor(err, RheaAdmitGap) {
		t.Fatalf("take-out over the gap: %v", err)
	}
	if ms.Value.Amount != a.world.Supplied(mca, simUSDC).String() {
		t.Fatalf("balance over the gap %+v, world %s", ms.Value, a.world.Supplied(mca, simUSDC))
	}

	// After the wait, the gap is assumed and the readings settle again.
	a.world.Warp(rheaGapWait + time.Minute)
	time.Sleep(50 * time.Millisecond)
	ms = a.marketSummary(t)
	if acct := a.account(t); acct.VerifiedBelow != 2 || acct.AssumedBelow != 2 || acct.GapSince != nil {
		t.Fatalf("first device after the wait: %+v", acct)
	}
	// The interest before the gap is kept in a period that ended, and a
	// new one counts from the first settled reading after it.
	recs, err := a.rig.db.RheaReadings()
	if err != nil {
		t.Fatal(err)
	}
	var periods []*db.RheaPeriod
	for _, rec := range recs {
		if rec.MCA == mca && rec.Token == simUSDC {
			periods = rec.Periods
		}
	}
	if len(periods) != 2 || !periods[0].Ended || periods[1].Ended {
		t.Fatalf("periods across the gap: %d", len(periods))
	}
	final, ok := new(big.Int).SetString(periods[0].FinalInterest, 10)
	if !ok || final.Sign() <= 0 {
		t.Fatalf("first period's interest %q", periods[0].FinalInterest)
	}
	if !rheaAmountNear(ms.InterestAllPeriods.Amount, before) {
		t.Fatalf("interest after the gap %+v, before %s", ms.InterestAllPeriods, before)
	}

	// The first device's next take-out is admitted.
	a.await(t, a.withdraw(t, "1000000").ID, db.RheaStateWithdrawn)
}
