//go:build !harness && !botlive

package core

import (
	"errors"
	"math/big"
	"testing"
	"time"

	oneclickmock "github.com/bisoncraft/caribou/util/testing/one-click"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// simPoolInterest is 1% of the simnet USDC pool's starting balance, in
// internal units (10M tokens, 6 decimals and 12 extra).
var simPoolInterest = new(big.Int).Mul(big.NewInt(100_000), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))

// accrue adds interest to the simnet USDC pool and waits for a final block
// to carry it.
func (r *simnetRig) accrue(t *testing.T, internal *big.Int) {
	t.Helper()
	if err := r.world.Accrue(simUSDC, internal); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
}

// periods returns the USDC position's counting periods, stored in its
// reading record.
func (r *simnetRig) periods(t *testing.T, mca string) []*db.RheaPeriod {
	t.Helper()
	rs, err := r.rig.db.RheaReadings()
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range rs {
		if rec.AccountManager == rhea.Simnet.AccountManager && rec.MCA == mca && rec.Token == simUSDC {
			return rec.Periods
		}
	}
	return nil
}

func amountInt(t *testing.T, s string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		t.Fatalf("bad amount %q", s)
	}
	return v
}

// TestRheaSimnetInterest runs the interest record through the cases that
// end, restart or divide a counting period.
func TestRheaSimnetInterest(t *testing.T) {
	t.Run("first supply just before a restart", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		// No reading is taken before the engine restarts.
		r.restart(t, false)
		ms := r.marketSummary(t)
		ps := r.periods(t, op.MCA)
		// The share check passes from the supply's starting reading, so
		// counting starts there, at zero.
		if len(ps) != 1 || ps[0].Reason != db.RheaPeriodFirstDeposit || ps[0].StartBalance != "0" || ps[0].StartShares != "0" ||
			op.StartReading == nil || ps[0].StartHeight != op.StartReading.Height {
			t.Fatalf("periods %+v", ps)
		}
		if ms.InterestSince == nil || ms.InterestAllPeriods.Amount != "0" || ms.InterestThisPeriod.Amount != "0" || ms.Lent.Amount != op.Supplied {
			t.Fatalf("summary: since %v, interest %+v, lent %+v", ms.InterestSince, ms.InterestAllPeriods, ms.Lent)
		}
	})

	t.Run("second withdrawal after the interest was taken", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		earned1 := amountInt(t, r.marketSummary(t).InterestAllPeriods.Amount)
		if earned1.Sign() <= 0 {
			t.Fatalf("no interest")
		}
		r.openAdmission(t)
		w1 := r.await(t, r.withdraw(t, "10000000").ID, db.RheaStateWithdrawn)
		if w1.Split == nil || !rheaAmountNear(rhea.FromInternal(amountInt(t, w1.Split.Interest), 12).String(), earned1) {
			t.Fatalf("first split %+v, earned %s", w1.Split, earned1)
		}
		if ms := r.marketSummary(t); !rheaAmountNear(ms.InterestInBalance.Amount, big.NewInt(0)) {
			t.Fatalf("interest left after the first withdrawal: %+v", ms.InterestInBalance)
		}
		r.verifyNonces(t)
		r.accrue(t, simPoolInterest)
		ms := r.marketSummary(t)
		total := amountInt(t, ms.InterestAllPeriods.Amount)
		earned2 := new(big.Int).Sub(total, earned1)
		if earned2.Sign() <= 0 || !rheaAmountNear(ms.InterestInBalance.Amount, earned2) {
			t.Fatalf("second interest: total %s, first %s, in balance %+v", total, earned1, ms.InterestInBalance)
		}
		// The second withdrawal takes only what was earned since the
		// first: the first's interest is split out of the period.
		w2 := r.await(t, r.withdraw(t, "1000000").ID, db.RheaStateWithdrawn)
		if w2.Split == nil || w2.Split.PeriodID != w1.Split.PeriodID ||
			!rheaAmountNear(rhea.FromInternal(amountInt(t, w2.Split.Interest), 12).String(), earned2) {
			t.Fatalf("second split %+v, earned since %s", w2.Split, earned2)
		}
		ms = r.marketSummary(t)
		if !rheaAmountNear(ms.InterestAllPeriods.Amount, total) || !rheaAmountNear(ms.InterestInBalance.Amount, big.NewInt(0)) {
			t.Fatalf("after both: interest %+v, in balance %+v, want %s", ms.InterestAllPeriods, ms.InterestInBalance, total)
		}
		if ps := r.periods(t, op.MCA); len(ps) != 1 {
			t.Fatalf("periods %+v", ps)
		}
	})

	t.Run("share price fall", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, new(big.Int).Neg(simPoolInterest))
		ms := r.marketSummary(t)
		lost := new(big.Int).Sub(r.world.Supplied(op.MCA, simUSDC), amountInt(t, op.Supplied))
		if lost.Sign() >= 0 || !rheaAmountNear(ms.InterestAllPeriods.Amount, lost) {
			t.Fatalf("interest after a fall %+v, want %s", ms.InterestAllPeriods, lost)
		}
		// The shares did not change: the period goes on.
		if ps := r.periods(t, op.MCA); len(ps) != 1 {
			t.Fatalf("periods %+v", ps)
		}
	})

	t.Run("outside deposit without local flows", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		earned := amountInt(t, r.marketSummary(t).InterestAllPeriods.Amount)
		r.world.SupplyFor(op.MCA, simUSDC, new(big.Int).Mul(big.NewInt(5), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
		time.Sleep(50 * time.Millisecond)
		ms := r.marketSummary(t)
		ps := r.periods(t, op.MCA)
		if len(ps) != 2 || !ps[0].Ended || ps[1].Reason != db.RheaPeriodRestarted || ps[1].Ended {
			t.Fatalf("periods %+v", ps)
		}
		// The ended period keeps what it earned, and counting starts again
		// at the reading after the deposit.
		if !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) || ms.InterestThisPeriod.Amount != "0" || ms.InterestSince == nil ||
			!ms.InterestSince.Equal(ps[1].StartTime) || ms.Lent.Amount != r.world.Supplied(op.MCA, simUSDC).String() {
			t.Fatalf("summary: interest %+v (earned %s), this period %+v, since %v, lent %+v", ms.InterestAllPeriods, earned,
				ms.InterestThisPeriod, ms.InterestSince, ms.Lent)
		}
	})

	t.Run("deposit with local flows", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		r.openAdmission(t)
		r.fund(t, op.MCA, 1_000_000)
		r.verifyNonces(t)
		spv, err := r.c.RheaSweepPreview(tCtx, simUSDC, nil, "")
		if err != nil {
			t.Fatalf("RheaSweepPreview: %v", err)
		}
		sop, err := testSweepExecute(r.c, tPW, simUSDC, nil, "", 0, spv.Fee)
		if err != nil {
			t.Fatalf("RheaSweepExecute: %v", err)
		}
		sop = r.await(t, sop.ID, db.RheaStateSupplied)
		if !sop.PoolFlowsKnown || len(sop.PoolFlows) == 0 {
			t.Fatalf("sweep flows %+v known %t", sop.PoolFlows, sop.PoolFlowsKnown)
		}
		ms := r.marketSummary(t)
		if ps := r.periods(t, op.MCA); len(ps) != 1 {
			t.Fatalf("a recorded deposit restarted the period: %+v", ps)
		}
		earned := new(big.Int).Sub(r.world.Supplied(op.MCA, simUSDC), amountInt(t, op.Supplied))
		earned.Sub(earned, amountInt(t, sop.Supplied))
		if d := new(big.Int).Sub(amountInt(t, ms.InterestAllPeriods.Amount), earned); d.CmpAbs(big.NewInt(2)) > 0 {
			t.Fatalf("interest %+v, want %s", ms.InterestAllPeriods, earned)
		}
	})

	t.Run("withdrawal in transit counted once", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		lent := amountInt(t, r.marketSummary(t).Lent.Amount)
		r.openAdmission(t)
		w := r.withdraw(t, "10000000")
		pf, err := r.c.RheaPortfolio()
		if err != nil || pf.Lending == nil {
			t.Fatalf("portfolio: %v", err)
		}
		var ms *RheaMarketSummary
		for _, m := range pf.Lending.Markets {
			if m.TokenID == simUSDC {
				ms = m
			}
		}
		// From signing, the lent balance shows the withdrawal and its fee
		// taken out, and the withdrawal shows in transit: never both in and
		// out.
		gross := new(big.Int).Add(big.NewInt(10_000_000), amountInt(t, w.Fee))
		if want := new(big.Int).Sub(lent, gross); ms.Lent.Amount != want.String() || ms.Lent.Status != RheaAmountChecking {
			t.Fatalf("lent while signed %+v, want %s", ms.Lent, want)
		}
		// The amount is in whole coins, scaled by the withdrawal's own token
		// decimals.
		if len(ms.Transit) != 1 || ms.Transit[0].OpID != w.ID || ms.Transit[0].Unit != "coins" || ms.Transit[0].Amount != "10" {
			t.Fatalf("transit %+v", ms.Transit)
		}
		r.await(t, w.ID, db.RheaStateWithdrawn)
		ms = r.marketSummary(t)
		if len(ms.Transit) != 0 || ms.Lent.Amount != r.world.Supplied(op.MCA, simUSDC).String() || ms.Lent.Status != RheaAmountCurrent {
			t.Fatalf("after: transit %+v, lent %+v, world %s", ms.Transit, ms.Lent, r.world.Supplied(op.MCA, simUSDC))
		}
		// Readings grow old without a fresh one.
		r.eng.now = func() time.Time { return r.world.ChainTime().Add(rheaReadingOld) }
		pf, _ = r.c.RheaPortfolio()
		for _, m := range pf.Lending.Markets {
			if m.TokenID == simUSDC && m.Lent.Status != RheaAmountOld {
				t.Fatalf("lent status %s after %s", m.Lent.Status, rheaReadingOld)
			}
		}
	})

	t.Run("late and repeated attribution", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		earned := amountInt(t, r.marketSummary(t).InterestAllPeriods.Amount)
		r.openAdmission(t)
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2, HoldReceipts: true})
		w := r.withdraw(t, "10000000")
		deadline := time.Now().Add(10 * time.Second)
		for r.world.Nonce(op.MCA) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		for i := 0; i < 10; i++ {
			r.eng.pollOps(tCtx)
			time.Sleep(10 * time.Millisecond)
		}
		// The exec is unattributed: no reading settles, and the summary
		// keeps the last settled figures, marked as being checked.
		ms := r.marketSummary(t)
		if ms.Lent.Status != RheaAmountChecking || !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) {
			t.Fatalf("while held: lent %+v, interest %+v", ms.Lent, ms.InterestAllPeriods)
		}
		r.world.SetFaults(oneclickmock.RheaFaults{FinalLag: 2})
		got := r.await(t, w.ID, db.RheaStateWithdrawn)
		flows := len(got.PoolFlows)
		// Each release is dated where Burrow lowered the balance, its
		// withdraw_started, below its withdraw_succeeded.
		for _, f := range got.PoolFlows {
			if !f.Deposit && (f.DebitHeight == 0 || f.DebitHeight >= f.Height) {
				t.Fatalf("release %s debited at %d, succeeded at %d", f.Key, f.DebitHeight, f.Height)
			}
		}
		// Attribution run again changes nothing.
		for i := 0; i < 3; i++ {
			r.eng.clearAttributionBackoff(w.ID)
			r.eng.pollOps(tCtx)
		}
		again, _ := r.rig.db.RheaOp(w.ID)
		if len(again.PoolFlows) != flows || !again.Split.Recorded() || again.Split.Released != got.Split.Released {
			t.Fatalf("attribution repeated: flows %d -> %d, split %+v -> %+v", flows, len(again.PoolFlows), got.Split, again.Split)
		}
		ms = r.marketSummary(t)
		if ms.Lent.Status != RheaAmountCurrent || !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) || !rheaAmountNear(ms.InterestInBalance.Amount, big.NewInt(0)) {
			t.Fatalf("after: lent %+v, interest %+v, in balance %+v", ms.Lent, ms.InterestAllPeriods, ms.InterestInBalance)
		}
	})

	t.Run("supply in transit", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		r.tw.sendCoin = &tCoin{txID: "simnet-btc-send"}
		pv, err := r.c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000)
		if err != nil {
			t.Fatalf("RheaSupplyPreview: %v", err)
		}
		op, err := testSupplyExecute(r.c, tPW, 0, simUSDC, 100_000, pv.MinDelivered, true, pv.CreationFee.Amount)
		if err != nil {
			t.Fatalf("RheaSupplyExecute: %v", err)
		}
		pf, err := r.c.RheaPortfolio()
		if err != nil || pf.Lending == nil {
			t.Fatalf("portfolio %+v: %v", pf, err)
		}
		// While the supply is open, no settled reading includes it: it is on
		// its own row, nothing is subtracted from the wallet, and the total
		// is not withheld.
		var tr *RheaTransit
		for _, m := range pf.Lending.Markets {
			if m.TokenID == simUSDC && len(m.Transit) == 1 {
				tr = m.Transit[0]
			}
		}
		if tr == nil || tr.OpID != op.ID || tr.Unit != "wallet" || tr.Amount != "100000" || pf.Lending.Checking {
			t.Fatalf("open supply: transit %+v, checking %t", tr, pf.Lending.Checking)
		}
		r.deposit(t, op.Leg.DepositAddress, 100_000)
		op = r.await(t, op.ID, db.RheaStateSupplied)
		// Ended: the total is withheld until the source balance is read.
		if pf, _ = r.c.RheaPortfolio(); !pf.Lending.Checking {
			t.Fatalf("ended supply counted before the source balance was read")
		}
		// The market whose lending side may count the money twice is named,
		// and no other.
		for _, m := range pf.Lending.Markets {
			if m.SourceUnread != (m.TokenID == simUSDC) {
				t.Fatalf("%s source unread %t", m.Symbol, m.SourceUnread)
			}
		}
		ms := r.marketSummary(t)
		if len(ms.Transit) != 0 || ms.Lent.Amount != op.Supplied {
			t.Fatalf("delivered: transit %+v, lent %+v", ms.Transit, ms.Lent)
		}
		stored, err := r.rig.db.RheaOp(op.ID)
		if err != nil || stored.EndedAt == nil || !stored.SourceBalanceRead {
			t.Fatalf("marks: %+v, %v", stored, err)
		}
		if pf, _ = r.c.RheaPortfolio(); pf.Lending.Checking || pf.Balances[0] == nil {
			t.Fatalf("after the read: checking %t, balance %+v", pf.Lending.Checking, pf.Balances[0])
		}
		for _, m := range pf.Lending.Markets {
			if m.SourceUnread {
				t.Fatalf("%s source unread after the read", m.Symbol)
			}
		}
	})

	t.Run("source balance unread after delivery", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		xcw := r.c.wallets[0]
		setSynced := func(synced bool) {
			xcw.mtx.Lock()
			xcw.syncStatus = &asset.SyncStatus{Synced: synced}
			xcw.mtx.Unlock()
		}
		checking := func() bool {
			t.Helper()
			pf, err := r.c.RheaPortfolio()
			if err != nil || pf.Lending == nil || pf.LendingError != "" {
				t.Fatalf("portfolio %+v: %v", pf, err)
			}
			return pf.Lending.Checking
		}
		marked := func(id string) bool {
			t.Helper()
			op, err := r.rig.db.RheaOp(id)
			if err != nil {
				t.Fatal(err)
			}
			return op.SourceBalanceRead
		}
		pv, err := r.c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000)
		if err != nil {
			t.Fatalf("RheaSupplyPreview: %v", err)
		}
		op, err := testSupplyExecute(r.c, tPW, 0, simUSDC, 100_000, pv.MinDelivered, true, pv.CreationFee.Amount)
		if err != nil {
			t.Fatalf("RheaSupplyExecute: %v", err)
		}
		// The wallet stops reporting it is synced after the send.
		setSynced(false)
		r.deposit(t, op.Leg.DepositAddress, 100_000)
		op = r.await(t, op.ID, db.RheaStateSupplied)
		// A wallet that reports it is not synced can't show the send.
		r.marketSummary(t)
		if !checking() || marked(op.ID) {
			t.Fatalf("unsynced source: checking %t, marked %t", checking(), marked(op.ID))
		}
		// Synced, but the read fails.
		setSynced(true)
		r.tw.balErr = errors.New("balance unavailable")
		r.marketSummary(t)
		if !checking() || marked(op.ID) {
			t.Fatalf("failed read: checking %t, marked %t", checking(), marked(op.ID))
		}
		r.tw.balErr = nil
		r.marketSummary(t)
		if checking() || !marked(op.ID) {
			t.Fatalf("good read: checking %t, marked %t", checking(), marked(op.ID))
		}
	})

	t.Run("portfolio while a supply is marked", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		xcw := r.c.wallets[0]
		setSynced := func(synced bool) {
			xcw.mtx.Lock()
			xcw.syncStatus = &asset.SyncStatus{Synced: synced}
			xcw.mtx.Unlock()
		}
		pv, err := r.c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000)
		if err != nil {
			t.Fatalf("RheaSupplyPreview: %v", err)
		}
		op, err := testSupplyExecute(r.c, tPW, 0, simUSDC, 100_000, pv.MinDelivered, true, pv.CreationFee.Amount)
		if err != nil {
			t.Fatalf("RheaSupplyExecute: %v", err)
		}
		const before, after = 1e10, 9e9
		// The source wallet's balance still holds the money sent; the
		// wallet is unsynced, so a settled reading credits the supply but
		// the source balance isn't marked.
		setSynced(false)
		r.deposit(t, op.Leg.DepositAddress, 100_000)
		op = r.await(t, op.ID, db.RheaStateSupplied)
		if ms := r.marketSummary(t); ms.Lent.Amount != op.Supplied {
			t.Fatalf("lent %+v", ms.Lent)
		}
		if bal := xcw.balance; bal == nil || bal.Available != before {
			t.Fatalf("source balance %+v", bal)
		}
		// The engine reads the new balance and marks the supply between the
		// snapshot and the balance copy.
		setSynced(true)
		ran := false
		r.eng.afterSnapshot = func() {
			if ran {
				return
			}
			ran = true
			r.tw.bal = &asset.Balance{Available: after}
			r.eng.markSourceBalances()
		}
		pf, err := r.c.RheaPortfolio()
		if err != nil || pf.Lending == nil || !ran {
			t.Fatalf("portfolio %+v, %v, hook ran %t", pf, err, ran)
		}
		var lent string
		for _, m := range pf.Lending.Markets {
			if m.TokenID == simUSDC {
				lent = m.Lent.Amount
			}
		}
		bal := pf.Balances[0]
		if lent == op.Supplied && bal.Available == before && !pf.Lending.Checking {
			t.Fatalf("the lending credit, the old balance and no checking in one pair")
		}
		// The snapshot was taken before the mark: the pair is withheld as
		// being checked, with the new balance.
		if !pf.Lending.Checking || bal.Available != after {
			t.Fatalf("pair during the mark: checking %t, balance %d", pf.Lending.Checking, bal.Available)
		}
		if pf, _ = r.c.RheaPortfolio(); pf.Lending.Checking || pf.Balances[0].Available != after {
			t.Fatalf("pair after the mark: checking %t, balance %d", pf.Lending.Checking, pf.Balances[0].Available)
		}
	})

	t.Run("pair from one snapshot", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		// Every lending read but the snapshot fails: the summary is worked
		// out from the snapshot alone.
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaSnapshotOnly = true
		r.rig.db.rheaMtx.Unlock()
		pf, err := r.c.RheaPortfolio()
		if err != nil || pf.Lending == nil || pf.LendingError != "" {
			t.Fatalf("portfolio %+v: %v", pf, err)
		}
		rev := pf.Lending.Revision
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaSnapshotOnly = false
		want := r.rig.db.rheaRevision
		r.rig.db.rheaMtx.Unlock()
		if rev != want {
			t.Fatalf("summary revision %d, stored %d", rev, want)
		}
	})

	t.Run("a database error is not lending unused", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		r.supplyCreating(t, db.RheaStateSupplied)
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaErr = errors.New("disk on fire")
		r.rig.db.rheaMtx.Unlock()
		pf, err := r.c.RheaPortfolio()
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaErr = nil
		r.rig.db.rheaMtx.Unlock()
		if err != nil || pf.Lending != nil || pf.LendingError == "" {
			t.Fatalf("portfolio on a database error: %+v, %v", pf, err)
		}
		// The initial user payload carries the error too.
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaErr = errors.New("disk on fire")
		r.rig.db.rheaMtx.Unlock()
		u := r.c.User()
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaErr = nil
		r.rig.db.rheaMtx.Unlock()
		if u.Lending == nil || u.Lending.LendingError == "" || u.Lending.Lending != nil {
			t.Fatalf("user payload on a database error: %+v", u.Lending)
		}
	})

	// A second supply into the account created by supplyCreating.
	supplyMore := func(t *testing.T, r *simnetRig) *RheaOp {
		t.Helper()
		pv, err := r.c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000)
		if err != nil || pv.Creating {
			t.Fatalf("RheaSupplyPreview: %+v, %v", pv, err)
		}
		op, err := testSupplyExecute(r.c, tPW, 0, simUSDC, 100_000, pv.MinDelivered, false, "")
		if err != nil {
			t.Fatalf("RheaSupplyExecute: %v", err)
		}
		return op
	}

	t.Run("deposit into an existing account", func(t *testing.T) {
		r := newSimnetRig(t)
		first := r.supplyCreating(t, db.RheaStateSupplied)
		r.accrue(t, simPoolInterest)
		// A restore into a clean database: the account holds money this
		// installation has no record of.
		r.restart(t, true)
		r.eng.stop()
		held := r.world.Supplied(first.MCA, simUSDC)
		op := supplyMore(t, r)
		r.deposit(t, op.Leg.DepositAddress, 100_000)
		op = r.await(t, op.ID, db.RheaStateSupplied)
		ms := r.marketSummary(t)
		ps := r.periods(t, first.MCA)
		// The supply's preview read the position first: the money already
		// there is the period's start, never interest.
		if len(ps) != 1 || ps[0].Reason != db.RheaPeriodFound || ps[0].Ended ||
			rhea.FromInternal(amountInt(t, ps[0].StartBalance), 12).Cmp(held) != 0 {
			t.Fatalf("periods %+v, held %s", ps, held)
		}
		if v := amountInt(t, ms.InterestAllPeriods.Amount); v.CmpAbs(big.NewInt(2)) > 0 {
			t.Fatalf("interest %+v after a deposit into an account holding %s", ms.InterestAllPeriods, held)
		}
		if ms.Lent.Amount != r.world.Supplied(first.MCA, simUSDC).String() {
			t.Fatalf("lent %+v", ms.Lent)
		}
	})

	t.Run("old supply without flows doesn't hold up readings", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		// A completed supply stored before flows were kept.
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaOps[op.ID].PoolFlows, r.rig.db.rheaOps[op.ID].PoolFlowsKnown = nil, false
		r.rig.db.rheaMtx.Unlock()
		r.accrue(t, simPoolInterest)
		ms := r.marketSummary(t)
		if ms.Lent.Status != RheaAmountCurrent || ms.Lent.Amount != r.world.Supplied(op.MCA, simUSDC).String() {
			t.Fatalf("lent %+v", ms.Lent)
		}
	})

	t.Run("split read fails at signing", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		r.marketSummary(t)
		r.openAdmission(t)
		pv, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "10000000")
		if err != nil {
			t.Fatalf("RheaWithdrawPreview: %v", err)
		}
		withdrawals := func() int {
			t.Helper()
			ops, err := r.rig.db.RheaOps()
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, o := range ops {
				if o.Kind == db.RheaOpWithdraw {
					n++
				}
			}
			return n
		}
		// The operations read inside the split fails once.
		r.eng.beforeSplit = func() {
			r.rig.db.rheaMtx.Lock()
			r.rig.db.rheaOpsFails = 1
			r.rig.db.rheaMtx.Unlock()
		}
		if _, err := testWithdrawExecute(r.c, tPW, simUSDC, 0, pv.Amount, pv.MinAtomsOut, pv.Fee); err == nil {
			t.Fatalf("withdrawal signed without its split")
		}
		r.eng.beforeSplit = nil
		if n := withdrawals(); n != 0 || r.world.Nonce(op.MCA) != 0 {
			t.Fatalf("after the failure: %d withdrawals stored, nonce %d", n, r.world.Nonce(op.MCA))
		}
		w, err := testWithdrawExecute(r.c, tPW, simUSDC, 0, pv.Amount, pv.MinAtomsOut, pv.Fee)
		if err != nil {
			t.Fatalf("second try: %v", err)
		}
		w = r.await(t, w.ID, db.RheaStateWithdrawn)
		if w.Split == nil || w.Split.Unknown != "" || !w.Split.Recorded() || amountInt(t, w.Split.Interest).Sign() <= 0 {
			t.Fatalf("split %+v", w.Split)
		}
	})

	t.Run("withdrawal from a position without a baseline", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		r.supplyCreating(t, db.RheaStateSupplied)
		r.openAdmission(t)
		// The position has no reading record at signing.
		r.eng.beforeSplit = func() {
			r.rig.db.rheaMtx.Lock()
			r.rig.db.rheaReadings = nil
			r.rig.db.rheaMtx.Unlock()
		}
		w := r.withdraw(t, "10000000")
		r.eng.beforeSplit = nil
		if w.Split == nil || w.Split.Unknown == "" {
			t.Fatalf("split %+v", w.Split)
		}
		r.await(t, w.ID, db.RheaStateWithdrawn)
	})

	t.Run("withdrawal with an unknown split in an open period", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		earned := amountInt(t, r.marketSummary(t).InterestAllPeriods.Amount)
		r.openAdmission(t)
		w := r.withdraw(t, "10000000")
		// The split is unknown, as an earlier version could leave one.
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaOps[w.ID].Split = &db.RheaInterestSplit{Unknown: "no settled reading of the position"}
		r.rig.db.rheaMtx.Unlock()
		r.await(t, w.ID, db.RheaStateWithdrawn)
		ms := r.marketSummary(t)
		ps := r.periods(t, op.MCA)
		if len(ps) != 2 || !ps[0].Ended || ps[1].Reason != db.RheaPeriodRestarted || ps[1].Ended {
			t.Fatalf("periods %+v", ps)
		}
		// The interest earned before stays recorded; none is counted as
		// still in the balance.
		if !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) || !rheaAmountNear(ms.InterestInBalance.Amount, big.NewInt(0)) {
			t.Fatalf("interest %+v (earned %s), in balance %+v", ms.InterestAllPeriods, earned, ms.InterestInBalance)
		}
	})

	t.Run("damaged interest record", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		// The open period's stored start balance doesn't parse.
		r.rig.db.rheaMtx.Lock()
		var before uint64
		for _, rec := range r.rig.db.rheaReadings {
			if rec.MCA == op.MCA && rec.Token == simUSDC {
				rec.Periods[0].StartBalance = "bad"
				before = rec.LastSettled.Height
			}
		}
		r.rig.db.rheaMtx.Unlock()
		r.openAdmission(t)
		// The withdrawal goes through, with its split unknown.
		w := r.withdraw(t, "10000000")
		if w.Split == nil || w.Split.Unknown == "" {
			t.Fatalf("split %+v", w.Split)
		}
		r.await(t, w.ID, db.RheaStateWithdrawn)
		ms := r.marketSummary(t)
		ps := r.periods(t, op.MCA)
		// The next settled reading is stored, the damaged period ends with
		// its interest unknown, and a new one starts.
		if len(ps) != 2 || !ps[0].Ended || ps[0].FinalInterest != "" || ps[1].Reason != db.RheaPeriodRestarted || ps[1].Ended {
			t.Fatalf("periods %+v", ps)
		}
		r.rig.db.rheaMtx.Lock()
		var after uint64
		for _, rec := range r.rig.db.rheaReadings {
			if rec.MCA == op.MCA && rec.Token == simUSDC {
				after = rec.LastSettled.Height
			}
		}
		r.rig.db.rheaMtx.Unlock()
		if after <= before {
			t.Fatalf("settled reading stuck at %d (was %d)", after, before)
		}
		if ms.InterestAllPeriods.Status != RheaAmountUnknown || ms.InterestInBalance.Status == RheaAmountUnknown ||
			!rheaAmountNear(ms.InterestInBalance.Amount, big.NewInt(0)) || ms.Lent.Amount != r.world.Supplied(op.MCA, simUSDC).String() {
			t.Fatalf("all periods %+v, in balance %+v, lent %+v", ms.InterestAllPeriods, ms.InterestInBalance, ms.Lent)
		}
	})

	t.Run("damaged reading record of another market", func(t *testing.T) {
		const simUSDT = "usdt.test.near"
		r := newSimnetRig(t)
		r.eng.stop()
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		r.marketSummary(t)
		key := rhea.Simnet.AccountManager + "/" + op.MCA + "/" + simUSDT
		r.rig.db.rheaMtx.Lock()
		old := r.rig.db.rheaReadings[key]
		if old == nil || len(old.Periods) != 1 {
			r.rig.db.rheaMtx.Unlock()
			t.Fatalf("USDT record %+v", old)
		}
		oldStart := old.Periods[0].StartHeight
		r.rig.db.rheaDamaged = map[string]bool{key: true}
		r.rig.db.rheaMtx.Unlock()
		// The USDC withdrawal and its split work.
		r.openAdmission(t)
		w := r.withdraw(t, "10000000")
		if w.Split == nil || w.Split.Unknown != "" {
			t.Fatalf("split %+v", w.Split)
		}
		w = r.await(t, w.ID, db.RheaStateWithdrawn)
		if !w.Split.Recorded() || amountInt(t, w.Split.Interest).Sign() <= 0 {
			t.Fatalf("recorded split %+v", w.Split)
		}
		// The next USDT reading stores a fresh record with a fresh period.
		r.marketSummary(t)
		r.rig.db.rheaMtx.Lock()
		fresh, damaged := r.rig.db.rheaReadings[key], r.rig.db.rheaDamaged[key]
		r.rig.db.rheaMtx.Unlock()
		if damaged || fresh == nil || len(fresh.Periods) != 1 || fresh.Periods[0].Reason != db.RheaPeriodFound ||
			fresh.Periods[0].StartHeight <= oldStart {
			t.Fatalf("USDT record after the next reading %+v (damaged %t, old start %d)", fresh, damaged, oldStart)
		}
	})

	t.Run("period change interrupted", func(t *testing.T) {
		r := newSimnetRig(t)
		r.eng.stop()
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		earned := amountInt(t, r.marketSummary(t).InterestAllPeriods.Amount)
		r.world.SupplyFor(op.MCA, simUSDC, new(big.Int).Mul(big.NewInt(5), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
		time.Sleep(50 * time.Millisecond)
		// Interrupted before the write: neither the reading nor the period
		// change is kept.
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaReadingFails = 1
		r.rig.db.rheaMtx.Unlock()
		r.eng.refresh(tCtx)
		if ps := r.periods(t, op.MCA); len(ps) != 1 || ps[0].Ended {
			t.Fatalf("periods after an interrupted write %+v", ps)
		}
		// The next reading makes the change from what was stored.
		ms := r.marketSummary(t)
		ps := r.periods(t, op.MCA)
		if len(ps) != 2 || !ps[0].Ended || ps[1].Reason != db.RheaPeriodRestarted || ps[1].Ended || ps[0].EndHeight < ps[0].StartHeight ||
			!rheaAmountNear(rhea.FromInternal(amountInt(t, ps[0].FinalInterest), 12).String(), earned) {
			t.Fatalf("periods %+v, earned %s", ps, earned)
		}
		if !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) {
			t.Fatalf("interest %+v, earned %s", ms.InterestAllPeriods, earned)
		}
		// Interrupted after the write: a restart and another reading leave
		// the stored change as it is.
		r.restart(t, false)
		r.eng.stop()
		ms = r.marketSummary(t)
		again := r.periods(t, op.MCA)
		if len(again) != 2 || again[0].ID != ps[0].ID || again[0].FinalInterest != ps[0].FinalInterest || again[1].ID != ps[1].ID || again[1].Ended {
			t.Fatalf("periods after a restart %+v, before %+v", again, ps)
		}
		if !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) {
			t.Fatalf("interest after a restart %+v, earned %s", ms.InterestAllPeriods, earned)
		}
	})

	t.Run("dismissed supply that never reached the pool", func(t *testing.T) {
		r := newSimnetRig(t)
		first := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		// The deposit is never sent, so the money never reaches the pool.
		op := supplyMore(t, r)
		ms := r.marketSummary(t)
		if ms.Lent.Status != RheaAmountChecking || len(ms.Transit) != 1 {
			t.Fatalf("open: lent %+v, transit %+v", ms.Lent, ms.Transit)
		}
		// Unresolved on final evidence, as a leg refund that could not be
		// attributed leaves it.
		if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
			o.State, o.EvidenceFinal = db.RheaStateDeliveryUnresolved, true
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.c.RheaDismissOp(tCtx, op.ID); err != nil {
			t.Fatalf("RheaDismissOp: %v", err)
		}
		// Dismissed: not open and not in transit, so a reading settles.
		ms = r.marketSummary(t)
		if ms.Lent.Status != RheaAmountCurrent || len(ms.Transit) != 0 || ms.Lent.Amount != first.Supplied {
			t.Fatalf("dismissed: lent %+v, transit %+v", ms.Lent, ms.Transit)
		}
		if ps := r.periods(t, first.MCA); len(ps) != 1 || ps[0].Ended {
			t.Fatalf("periods %+v", ps)
		}
	})

	t.Run("dismissed supply whose money arrived", func(t *testing.T) {
		r := newSimnetRig(t)
		first := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		op := supplyMore(t, r)
		// The record is dismissed before its delivery lands, so the
		// delivery is never attributed to it.
		r.rig.db.rheaMtx.Lock()
		now := time.Now()
		r.rig.db.rheaOps[op.ID].Dismissal = &db.RheaDismissal{At: now}
		r.rig.db.rheaMtx.Unlock()
		before := r.world.Supplied(first.MCA, simUSDC)
		r.deposit(t, op.Leg.DepositAddress, 100_000)
		deadline := time.Now().Add(10 * time.Second)
		for r.world.Supplied(first.MCA, simUSDC).Cmp(before) == 0 && time.Now().Before(deadline) {
			r.eng.pollOps(tCtx)
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		ms := r.marketSummary(t)
		ps := r.periods(t, first.MCA)
		if len(ps) != 2 || !ps[0].Ended || ps[1].Reason != db.RheaPeriodRestarted {
			t.Fatalf("periods %+v", ps)
		}
		if len(ms.Transit) != 0 || ms.Lent.Amount != r.world.Supplied(first.MCA, simUSDC).String() || ms.InterestSince == nil {
			t.Fatalf("summary: transit %+v, lent %+v, since %v", ms.Transit, ms.Lent, ms.InterestSince)
		}
	})

	t.Run("collateral ends the period once", func(t *testing.T) {
		r := newSimnetRig(t)
		op := r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		earned := amountInt(t, r.marketSummary(t).InterestAllPeriods.Amount)
		oneUSDC := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
		r.world.SetCollateral(op.MCA, simUSDC, oneUSDC)
		// Several readings while the collateral stays: one ended period,
		// no new one.
		for i := 0; i < 3; i++ {
			time.Sleep(30 * time.Millisecond)
			ms := r.marketSummary(t)
			if ms.Collateral.Amount != "1000000" || !rheaAmountNear(ms.InterestAllPeriods.Amount, earned) || ms.Value.Status != RheaAmountUnknown {
				t.Fatalf("with collateral: collateral %+v, interest %+v, value %+v", ms.Collateral, ms.InterestAllPeriods, ms.Value)
			}
		}
		if ps := r.periods(t, op.MCA); len(ps) != 1 || !ps[0].Ended {
			t.Fatalf("periods with collateral %+v", ps)
		}
		if pf, _ := r.c.RheaPortfolio(); len(pf.Lending.Incomplete) == 0 {
			t.Fatalf("total not marked incomplete with collateral")
		}
		r.world.SetCollateral(op.MCA, simUSDC, new(big.Int))
		time.Sleep(50 * time.Millisecond)
		ms := r.marketSummary(t)
		ps := r.periods(t, op.MCA)
		if len(ps) != 2 || ps[1].Ended || ps[1].Reason != db.RheaPeriodRestarted || ms.InterestSince == nil {
			t.Fatalf("periods after the collateral %+v", ps)
		}
	})

	t.Run("NEAR unreachable", func(t *testing.T) {
		r := newSimnetRig(t)
		r.supplyCreating(t, db.RheaStateSupplied)
		r.marketSummary(t)
		r.accrue(t, simPoolInterest)
		before := r.marketSummary(t)
		if before.Lent.Time == nil || before.InterestAllPeriods.Amount == "0" {
			t.Fatalf("no reading before the outage: %+v", before)
		}
		// Every NEAR read fails from here on, and time passes.
		r.hs.Close()
		r.eng.now = func() time.Time { return r.world.ChainTime().Add(rheaReadingOld) }
		ms := r.marketSummary(t)
		for name, pair := range map[string][2]RheaAmount{
			"lent":     {before.Lent, ms.Lent},
			"value":    {before.Value, ms.Value},
			"interest": {before.InterestAllPeriods, ms.InterestAllPeriods},
		} {
			was, now := pair[0], pair[1]
			if now.Amount != was.Amount || now.Amount == "0" || now.Time == nil || !now.Time.Equal(*was.Time) || now.Status != RheaAmountOld {
				t.Fatalf("%s during the outage %+v, before %+v", name, now, was)
			}
		}
	})
}
