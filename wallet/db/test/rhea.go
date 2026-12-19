// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package dbtest

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
)

// testRheaOps exercises RHEA operation storage: round trip, newest-first
// listing, the active set, and leaving the active set on a terminal
// re-store. A withdrawal whose 1Click leg is refunded stays active.
func testRheaOps(t *testing.T, d db.DB) {
	if _, err := d.RheaOp("nope"); !errors.Is(err, db.ErrRheaOpNotFound) {
		t.Fatalf("expected ErrRheaOpNotFound, got %v", err)
	}
	if ops, err := d.RheaOps(); err != nil || len(ops) != 0 {
		t.Fatalf("RheaOps on empty store: %d, %v", len(ops), err)
	}
	if err := d.StoreRheaOp(&db.RheaOp{Kind: db.RheaOpSupply}); err == nil {
		t.Fatal("stored an operation without an ID")
	}

	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	op := func(i int, kind, state string) *db.RheaOp {
		return &db.RheaOp{
			ID:        fmt.Sprintf("op%d", i),
			Kind:      kind,
			State:     state,
			MCA:       "rhea000001.multica.near",
			Amount:    fmt.Sprint(i + 1),
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
			Relayer:   &db.RheaRelayerLeg{Nonce: uint64(i)},
		}
	}
	ops := []*db.RheaOp{
		op(0, db.RheaOpSupply, intents.StatusRefunded),         // terminal
		op(1, db.RheaOpWithdraw, db.RheaStateSubmitUnknown),    // active
		op(2, db.RheaOpWithdraw, intents.StatusRefunded),       // active: refund to attribute
		op(3, db.RheaOpSupply, db.RheaStateDeliveryUnresolved), // active
	}
	for _, i := range []int{2, 0, 3, 1} {
		if err := d.StoreRheaOp(ops[i]); err != nil {
			t.Fatalf("StoreRheaOp(%d): %v", i, err)
		}
	}
	got, err := d.RheaOp("op1")
	if err != nil || got.State != db.RheaStateSubmitUnknown || got.Relayer == nil || got.Relayer.Nonce != 1 || got.UpdatedAt.IsZero() {
		t.Fatalf("RheaOp round trip: %+v, %v", got, err)
	}
	all, err := d.RheaOps()
	if err != nil || len(all) != 4 {
		t.Fatalf("RheaOps: %d, %v", len(all), err)
	}
	for i, want := range []string{"op3", "op2", "op1", "op0"} {
		if all[i].ID != want {
			t.Fatalf("listing position %d is %s, want %s", i, all[i].ID, want)
		}
	}
	active, err := d.ActiveRheaOps()
	if err != nil || len(active) != 3 {
		t.Fatalf("ActiveRheaOps: %d, %v", len(active), err)
	}
	for i, want := range []string{"op1", "op2", "op3"} {
		if active[i].ID != want {
			t.Fatalf("active position %d is %s, want %s", i, active[i].ID, want)
		}
	}

	// Re-storing in a terminal state leaves the active set.
	ops[1].State = db.RheaStateNotExecuted
	if err := d.StoreRheaOp(ops[1]); err != nil {
		t.Fatalf("StoreRheaOp: %v", err)
	}
	if active, err = d.ActiveRheaOps(); err != nil || len(active) != 2 {
		t.Fatalf("ActiveRheaOps after terminal re-store: %d, %v", len(active), err)
	}
	if all, err = d.RheaOps(); err != nil || len(all) != 4 {
		t.Fatalf("RheaOps after re-store: %d, %v", len(all), err)
	}

	// Decimals are stored; the fields set for display are not.
	dec := uint8(18)
	shown := op(4, db.RheaOpSupply, db.RheaStateSupplied)
	shown.ServiceDecimals, shown.TokenDecimals = &dec, &dec
	shown.Outcome, shown.WalletAtoms, shown.InterestToken = db.RheaOutcomeDone, "5", "6"
	if err := d.StoreRheaOp(shown); err != nil {
		t.Fatalf("StoreRheaOp(display): %v", err)
	}
	if got, err = d.RheaOp("op4"); err != nil || got.ServiceDecimals == nil || *got.ServiceDecimals != 18 ||
		got.TokenDecimals == nil || *got.TokenDecimals != 18 || got.Outcome != "" || got.WalletAtoms != "" || got.InterestToken != "" {
		t.Fatalf("display round trip: %+v, %v", got, err)
	}
}

// testRheaAccounts exercises MCA account records, keyed by account
// manager, derivation version, and identity.
func testRheaAccounts(t *testing.T, d db.DB) {
	if _, err := d.RheaAccount("multica.near", 1, "ab"); !errors.Is(err, db.ErrRheaAccountNotFound) {
		t.Fatalf("expected ErrRheaAccountNotFound, got %v", err)
	}
	for _, bad := range []*db.RheaAccount{
		{Identity: "ab", MCA: "m"},
		{AccountManager: "multica.near", MCA: "m"},
		{AccountManager: "multica.near", Identity: "ab"},
	} {
		if err := d.StoreRheaAccount(bad); err == nil {
			t.Fatalf("stored incomplete account %+v", bad)
		}
	}
	seen := time.Unix(0, 1794949549020383055)
	a := &db.RheaAccount{
		AccountManager:    "multica.near",
		Identity:          "ab",
		DerivationVersion: 1,
		MCA:               "rhea000001.multica.near",
		FirstSeenHeight:   225016693,
		FirstSeenHash:     "4jRB",
		FirstSeenTime:     seen,
		VerifiedBelow:     7,
	}
	if err := d.StoreRheaAccount(a); err != nil {
		t.Fatalf("StoreRheaAccount: %v", err)
	}
	got, err := d.RheaAccount("multica.near", 1, "ab")
	if err != nil || got.MCA != a.MCA || !got.FirstSeenTime.Equal(seen) || got.VerifiedBelow != 7 || got.FirstSeenHeight != 225016693 {
		t.Fatalf("RheaAccount round trip: %+v, %v", got, err)
	}
	// Other versions and account managers are separate records.
	if _, err := d.RheaAccount("multica.near", 2, "ab"); !errors.Is(err, db.ErrRheaAccountNotFound) {
		t.Fatalf("version 2 lookup: %v", err)
	}
	if _, err := d.RheaAccount("other.near", 1, "ab"); !errors.Is(err, db.ErrRheaAccountNotFound) {
		t.Fatalf("other account manager lookup: %v", err)
	}
	a.VerifiedBelow = 9
	if err := d.StoreRheaAccount(a); err != nil {
		t.Fatalf("StoreRheaAccount: %v", err)
	}
	if got, err = d.RheaAccount("multica.near", 1, "ab"); err != nil || got.VerifiedBelow != 9 {
		t.Fatalf("replaced record: %+v, %v", got, err)
	}
}

// testRheaInferredOps checks that a terminal leg state inferred locally
// keeps the operation active, and that only a service-reported status or
// deliberate retirement removes it.
func testRheaInferredOps(t *testing.T, d db.DB) {
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	inferred := func(id, state, from string) *db.RheaOp {
		return &db.RheaOp{
			ID: id, Kind: db.RheaOpSupply, State: state, CreatedAt: base,
			Leg: &db.RheaLeg{DepositAddress: id, Inferred: true, InferredFrom: from},
		}
	}
	failed := inferred("failed", intents.StatusFailed, intents.StatusPendingDeposit)
	expired := inferred("expired", db.IntentsStateExpired, intents.StatusPendingDeposit)
	refundedWithdraw := &db.RheaOp{ID: "wd", Kind: db.RheaOpWithdraw, State: intents.StatusRefunded, CreatedAt: base}
	for _, op := range []*db.RheaOp{failed, expired, refundedWithdraw} {
		if !op.Terminal() && op.Kind == db.RheaOpSupply {
			t.Fatalf("%s: state should be terminal", op.ID)
		}
		if !op.Active() {
			t.Fatalf("%s: not active", op.ID)
		}
		if err := d.StoreRheaOp(op); err != nil {
			t.Fatalf("StoreRheaOp(%s): %v", op.ID, err)
		}
	}
	activeIDs := func() map[string]bool {
		t.Helper()
		ops, err := d.ActiveRheaOps()
		if err != nil {
			t.Fatalf("ActiveRheaOps: %v", err)
		}
		ids := make(map[string]bool, len(ops))
		for _, op := range ops {
			ids[op.ID] = true
		}
		return ids
	}
	if ids := activeIDs(); !ids["failed"] || !ids["expired"] || !ids["wd"] || len(ids) != 3 {
		t.Fatalf("active set %v", ids)
	}
	// Re-stored still inferred: still active.
	if err := d.StoreRheaOp(failed); err != nil {
		t.Fatal(err)
	}
	if !activeIDs()["failed"] {
		t.Fatalf("inferred FAILED left the active set on re-store")
	}
	// A service-reported status supersedes the inference: final.
	failed.State = intents.StatusRefunded
	failed.Leg.Inferred, failed.Leg.InferredFrom = false, ""
	if err := d.StoreRheaOp(failed); err != nil {
		t.Fatal(err)
	}
	// Deliberate retirement makes the inferred EXPIRED final.
	expired.RetireInference()
	if expired.Leg.Inferred || expired.Leg.InferredFrom != "" || expired.Active() {
		t.Fatalf("RetireInference left %+v", expired.Leg)
	}
	if err := d.StoreRheaOp(expired); err != nil {
		t.Fatal(err)
	}
	if ids := activeIDs(); ids["failed"] || ids["expired"] || !ids["wd"] {
		t.Fatalf("active set after finalization %v", ids)
	}
	// Records persist through all of it.
	for _, id := range []string{"failed", "expired", "wd"} {
		if _, err := d.RheaOp(id); err != nil {
			t.Fatalf("RheaOp(%s): %v", id, err)
		}
	}
}

// testRheaInterest exercises the interest record's storage: an operation
// stored before pool flows existed decodes with its flows unknown; flows and
// the split round trip; periods list per position in start order; readings
// replace by position; the lookup flag stores and clears; and every lending
// store advances the revision.
func testRheaInterest(t *testing.T, d db.DB) {
	rev := func() uint64 {
		t.Helper()
		r, err := d.RheaRevision()
		if err != nil {
			t.Fatalf("RheaRevision: %v", err)
		}
		return r
	}
	advanced := func(before uint64, what string) uint64 {
		t.Helper()
		after := rev()
		if after <= before {
			t.Fatalf("%s did not advance the revision (%d to %d)", what, before, after)
		}
		return after
	}
	r0 := rev()

	// A record without the flow list reads as unknown, not as none.
	old := &db.RheaOp{ID: "old", Kind: db.RheaOpSupply, State: db.RheaStateSupplied, MCA: "m", TokenID: "usdc", CreatedAt: time.Now()}
	if err := d.StoreRheaOp(old); err != nil {
		t.Fatal(err)
	}
	r1 := advanced(r0, "StoreRheaOp")
	got, err := d.RheaOp("old")
	if err != nil || got.PoolFlowsKnown || got.PoolFlows != nil || got.Split != nil {
		t.Fatalf("old record: %+v, %v", got, err)
	}
	now := time.Now().Truncate(time.Second)
	w := &db.RheaOp{ID: "w", Kind: db.RheaOpWithdraw, State: db.RheaStateDelivering, MCA: "m", TokenID: "usdc", CreatedAt: time.Now(),
		PoolFlows: []db.RheaPoolFlow{{Key: db.RheaPoolFlowKey("r1", 0, 0, "usdc", "m"), ReceiptID: "r1", Token: "usdc", Account: "m",
			Internal: "5000", BlockHash: "h", Height: 10}},
		PoolFlowsKnown: true,
		Split: &db.RheaInterestSplit{PeriodID: "p1", ReadingHeight: 9, Earned: "300", Released: "5000", Interest: "300",
			Principal: "4700", SplitAt: &now},
		Leg: &db.RheaLeg{DepositAddress: "addr", DestTxIDs: []string{"0xdest"}, Delivered: "4990"}}
	if err := d.StoreRheaOp(w); err != nil {
		t.Fatal(err)
	}
	r1 = advanced(r1, "StoreRheaOp")
	if got, err = d.RheaOp("w"); err != nil || !got.PoolFlowsKnown || len(got.PoolFlows) != 1 || got.PoolFlows[0] != w.PoolFlows[0] ||
		!got.Split.Recorded() || got.Split.Interest != "300" || len(got.Leg.DestTxIDs) != 1 || got.Leg.DestTxIDs[0] != "0xdest" || got.Leg.Delivered != "4990" {
		t.Fatalf("flows and split round trip: %+v, %v", got, err)
	}

	// Readings replace by position, with their periods.
	periods := []*db.RheaPeriod{
		{ID: "p1", StartHeight: 5, StartBalance: "0", StartShares: "0", Reason: db.RheaPeriodFirstDeposit, CreatedAt: now,
			Ended: true, EndHeight: 19, FinalInterest: "42"},
		{ID: "p2", StartHeight: 20, StartBalance: "1", StartShares: "1", Reason: db.RheaPeriodRestarted, CreatedAt: now},
	}
	pt := &db.RheaReadingPoint{Height: 30, Hash: "h30", Time: now, Balance: "1000", Shares: "900", Collateral: "0", Debt: "0", Plain: "0",
		Unlisted: []string{"other.near"}, ReadAt: now}
	if err := d.StoreRheaReading(&db.RheaReading{AccountManager: "am", MCA: "m", Token: "usdc", Last: pt, LastSettled: pt, Periods: periods}); err != nil {
		t.Fatal(err)
	}
	r1 = advanced(r1, "StoreRheaReading")
	pt2 := *pt
	pt2.Height, pt2.Balance = 31, "1001"
	if err := d.StoreRheaReading(&db.RheaReading{AccountManager: "am", MCA: "m", Token: "usdc", Last: &pt2, LastSettled: pt, Periods: periods}); err != nil {
		t.Fatal(err)
	}
	r1 = advanced(r1, "StoreRheaReading")
	rs, err := d.RheaReadings()
	if err != nil || len(rs) != 1 || rs[0].Last.Height != 31 || rs[0].LastSettled.Height != 30 || rs[0].LastSettled.Balance != "1000" ||
		len(rs[0].LastSettled.Unlisted) != 1 || len(rs[0].Periods) != 2 || !rs[0].Periods[0].Ended || rs[0].Periods[0].FinalInterest != "42" ||
		rs[0].Periods[1].Reason != db.RheaPeriodRestarted {
		t.Fatalf("RheaReadings: %+v, %v", rs, err)
	}
	if err := d.StoreRheaReading(&db.RheaReading{Token: "usdc"}); err == nil {
		t.Fatal("stored a reading without an MCA")
	}

	// Account records advance the revision too.
	if err := d.StoreRheaAccount(&db.RheaAccount{AccountManager: "am", Identity: "id", DerivationVersion: 1, MCA: "m"}); err != nil {
		t.Fatal(err)
	}
	r1 = advanced(r1, "StoreRheaAccount")

	// The lookup flag.
	if l, err := d.RheaLookup(); err != nil || l != nil {
		t.Fatalf("RheaLookup on empty store: %+v, %v", l, err)
	}
	if err := d.SetRheaLookup(&db.RheaLookup{Pending: true, Status: db.RheaLookupPending}); err != nil {
		t.Fatal(err)
	}
	r1 = advanced(r1, "SetRheaLookup")
	if l, err := d.RheaLookup(); err != nil || l == nil || !l.Pending || l.Status != db.RheaLookupPending {
		t.Fatalf("RheaLookup: %+v, %v", l, err)
	}
	if err := d.SetRheaLookup(nil); err != nil {
		t.Fatal(err)
	}
	r1 = advanced(r1, "clearing the lookup flag")
	if l, err := d.RheaLookup(); err != nil || l != nil {
		t.Fatalf("cleared lookup flag: %+v, %v", l, err)
	}

	// The snapshot holds every lending record at its revision.
	snap, err := d.RheaSnapshot()
	if err != nil || snap.Revision != r1 || len(snap.Ops) != 2 || len(snap.Accounts) != 1 || len(snap.Readings) != 1 || snap.Lookup != nil {
		t.Fatalf("RheaSnapshot: %+v, %v", snap, err)
	}
	// Stores running beside snapshots: each snapshot's operations are those
	// stored at or below its revision, never a mix.
	revs := make(chan uint64, 50)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			if err := d.StoreRheaOp(&db.RheaOp{ID: fmt.Sprintf("c%02d", i), Kind: db.RheaOpSupply, CreatedAt: time.Now()}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer close(revs)
		for {
			select {
			case <-done:
				return
			default:
			}
			s, err := d.RheaSnapshot()
			if err != nil {
				t.Error(err)
				return
			}
			// Two operations were stored before, each later store adds one
			// operation and one revision.
			if got, want := len(s.Ops), 2+int(s.Revision-r1); got != want {
				t.Errorf("snapshot at revision %d holds %d operations, want %d", s.Revision, got, want)
				return
			}
			revs <- s.Revision
		}
	}()
	<-done
	for range revs {
	}
}

// testRheaPoolDays checks that daily pool rows are kept one per UTC day and
// market, oldest first, that a row of a stored day replaces it, and that
// storing rows leaves the lending revision alone.
func testRheaPoolDays(t *testing.T, d db.DB) {
	day := func(date string, bal string) *db.RheaPoolDay {
		tm, err := time.Parse(time.RFC3339, date)
		if err != nil {
			t.Fatal(err)
		}
		return &db.RheaPoolDay{Time: tm, Balance: bal, Shares: "100"}
	}
	rev, err := d.RheaRevision()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.StoreRheaPoolDays("usdc", []*db.RheaPoolDay{day("2026-03-01T00:00:40Z", "103"), day("2026-01-31T00:00:40Z", "101")}); err != nil {
		t.Fatal(err)
	}
	if err := d.StoreRheaPoolDays("usdt", []*db.RheaPoolDay{day("2026-02-01T00:00:40Z", "102")}); err != nil {
		t.Fatal(err)
	}
	// The service reports March 1 again, later in the day and differently.
	if err := d.StoreRheaPoolDays("usdc", []*db.RheaPoolDay{day("2026-03-01T00:00:50Z", "104")}); err != nil {
		t.Fatal(err)
	}
	got, err := d.RheaPoolDays("usdc")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Balance != "101" || got[1].Balance != "104" || got[1].Time.Second() != 50 {
		t.Fatalf("usdc rows %+v", got)
	}
	if got, err := d.RheaPoolDays("usdt"); err != nil || len(got) != 1 {
		t.Fatalf("usdt rows %+v, %v", got, err)
	}
	if got, err := d.RheaPoolDays("none"); err != nil || len(got) != 0 {
		t.Fatalf("no rows %+v, %v", got, err)
	}
	if r, err := d.RheaRevision(); err != nil || r != rev {
		t.Fatalf("revision %d, was %d (%v)", r, rev, err)
	}
}
