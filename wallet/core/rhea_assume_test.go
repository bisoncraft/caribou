//go:build !harness && !botlive

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// assumeRig is a test rig whose account is first seen, with nonce, by a
// refresh at the fake chain's current block.
func assumeRig(t *testing.T, nonce uint64) *rheaTestRig {
	t.Helper()
	r := newRheaTestRig(t)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, fmt.Sprintf(`"%d"`, nonce))
	r.eng.viewed.Store(true)
	r.eng.tickerRates = tripRates(t)
	r.eng.refresh(context.Background())
	a := storedAccount(t, r)
	if a.FirstSeenHeight != r.chain.block.Height || a.AssumedHeight != 0 {
		t.Fatalf("first sight: %+v", a)
	}
	// A restore is a gap seen at first sight.
	if g := a.GapSince; (nonce > 0) != (g != nil) || g != nil && (g.Nonce != nonce || g.Height != a.FirstSeenHeight || !g.Time.Equal(a.FirstSeenTime)) {
		t.Fatalf("gap at first sight: %+v", g)
	}
	return r
}

// advance moves the fake chain's final block blocks higher, to chain time
// at. The fake's captured account views name one block hash, which the
// final block keeps unless rehash is set.
func (r *rheaTestRig) advance(blocks uint64, at time.Time, rehash bool) {
	r.chain.mtx.Lock()
	b := *r.chain.block
	b.Height += blocks
	if rehash {
		b.Hash = fmt.Sprintf("block%d", b.Height)
	}
	b.Timestamp = at
	r.chain.block = &b
	r.chain.mtx.Unlock()
	r.now = at
}

func (r *rheaTestRig) setNonce(n uint64) {
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, fmt.Sprintf(`"%d"`, n))
}

func storedAccount(t *testing.T, r *rheaTestRig) *db.RheaAccount {
	t.Helper()
	a, err := r.db.RheaAccount("multica.near", 1, string(rheaTestIdentity))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (r *rheaTestRig) refreshQuiet() {
	r.eng.clearWalkBackoff()
	r.eng.refresh(context.Background())
}

func (r *rheaTestRig) admission(t *testing.T) *RheaAdmission {
	t.Helper()
	return r.accountView(t).Admission
}

// accountView reads the account view, which reads fiat rates, so the
// refreshes' trap on them is lifted for it.
func (r *rheaTestRig) accountView(t *testing.T) *RheaAccountView {
	t.Helper()
	trap := r.eng.tickerRates
	r.eng.tickerRates = nil
	defer func() { r.eng.tickerRates = trap }()
	view, err := r.eng.account(context.Background())
	if err != nil {
		t.Fatalf("account: %v", err)
	}
	return view
}

func TestRheaGapAssumption(t *testing.T) {
	opens := rheaTestBlockTime.Add(rheaGapWait)

	t.Run("restore", func(t *testing.T) {
		r := assumeRig(t, 1)
		// During the window, the window alone says why.
		if a := r.admission(t); a.Open || !slices.Equal(a.Codes, []string{RheaAdmitWindow}) || a.LastWalk == nil || a.LastWalk.Error == "" {
			t.Fatalf("admission at first sight: %+v", a)
		}
		// Before the wait is over: nothing is assumed.
		r.advance(1000, opens.Add(-time.Second), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedHeight != 0 || a.VerifiedBelow != 0 || a.GapSince == nil {
			t.Fatalf("assumed before the wait is over: %+v", a)
		}
		// At its end, the assumption is taken at this refresh's final
		// block, without reading the history or any transaction.
		r.advance(10, opens.Add(time.Second), false)
		pages, txs := r.history.pages, r.chain.txCalls
		r.refreshQuiet()
		a := storedAccount(t, r)
		if a.AssumedBelow != 1 || a.AssumedHeight != r.chain.block.Height || a.VerifiedBelow != 1 || a.GapSince != nil {
			t.Fatalf("assumption %+v at block %d", a, r.chain.block.Height)
		}
		if r.history.pages != pages || r.chain.txCalls != txs {
			t.Fatalf("the refresh read %d history pages and %d transactions", r.history.pages-pages, r.chain.txCalls-txs)
		}
		// The walk that failed at first sight no longer shows.
		adm := r.admission(t)
		if !adm.Open || adm.LastWalk != nil {
			t.Fatalf("admission after the assumption: %+v", adm)
		}
		view := r.accountView(t)
		if view.Assumed == nil || view.Assumed.Below != 1 || view.Assumed.Height != a.AssumedHeight {
			t.Fatalf("account view assumption %+v", view.Assumed)
		}
		// Nothing more to assume: a later refresh moves nothing.
		r.advance(10, opens.Add(time.Minute), false)
		r.refreshQuiet()
		if b := storedAccount(t, r); b.AssumedHeight != a.AssumedHeight || b.AssumedBelow != 1 || b.GapSince != nil {
			t.Fatalf("assumption moved: %+v", b)
		}
	})

	t.Run("the wait restarts when the nonce moves", func(t *testing.T) {
		r := assumeRig(t, 1)
		// A request during the window moves the gap to the refresh that
		// reads it.
		r.setNonce(2)
		moved := opens.Add(-time.Minute)
		r.advance(1000, moved, false)
		r.refreshQuiet()
		if g := storedAccount(t, r).GapSince; g == nil || g.Nonce != 2 || !g.Time.Equal(moved) || g.Height != r.chain.block.Height {
			t.Fatalf("gap after the nonce moved: %+v", g)
		}
		// Past the first sight's window, the gap's wait isn't over: it has
		// its own code.
		r.advance(10, opens.Add(time.Second), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedHeight != 0 {
			t.Fatalf("assumed before the moved wait is over: %+v", a)
		}
		if a := r.admission(t); a.Open || !slices.Equal(a.Codes, []string{RheaAdmitGap}) {
			t.Fatalf("admission while the moved gap waits: %+v", a)
		}
		r.advance(10, moved.Add(rheaGapWait), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedBelow != 2 || a.VerifiedBelow != 2 || a.GapSince != nil {
			t.Fatalf("assumption after the moved wait: %+v", a)
		}
	})

	t.Run("a gap recorded in another time zone", func(t *testing.T) {
		// A zone whose offset is not a whole hour and not the local one at
		// that time: each decode of a time with that offset makes a zone of
		// its own.
		zone := time.FixedZone("+0530", 5*3600+1800)
		if _, off := opens.In(time.Local).Zone(); off == 5*3600+1800 {
			zone = time.FixedZone("+0545", 5*3600+2700)
		}
		// The gap is recorded at a block whose time has that offset. It is
		// stored in UTC.
		r := assumeRig(t, 1)
		r.setNonce(2)
		moved := opens.Add(-time.Minute)
		r.advance(1000, moved.In(zone), false)
		r.refreshQuiet()
		g := storedAccount(t, r).GapSince
		if g == nil || g.Nonce != 2 || !g.Time.Equal(moved) || g.Time.Location() != time.UTC {
			t.Fatalf("gap stored: %+v", g)
		}
		r.advance(10, moved.Add(rheaGapWait), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedBelow != 2 || a.GapSince != nil {
			t.Fatalf("assumption after a gap recorded in UTC: %+v", a)
		}

		// A record stored by an earlier build keeps the offset. The account
		// a refresh reads and the one assumeGap reads again under its lock
		// are two decodes of that record, each with a zone of its own, and
		// they still name one gap.
		r = assumeRig(t, 1)
		enc, err := json.Marshal(storedAccount(t, r).GapSince.Time.In(zone))
		if err != nil {
			t.Fatal(err)
		}
		decode := func() time.Time {
			var tm time.Time
			if err := json.Unmarshal(enc, &tm); err != nil {
				t.Fatal(err)
			}
			return tm
		}
		if decode().Location() == decode().Location() {
			t.Fatal("two decodes share a zone")
		}
		a := storedAccount(t, r)
		stored := *a.GapSince
		stored.Time = decode()
		a.GapSince = &stored
		if err := r.db.StoreRheaAccount(a); err != nil {
			t.Fatal(err)
		}
		read := storedAccount(t, r)
		refreshed := *read.GapSince
		refreshed.Time = decode()
		read.GapSince = &refreshed
		block := &nearrpc.BlockHeader{Height: read.FirstSeenHeight + 1000, Timestamp: opens.Add(time.Second)}
		got, err := r.eng.assumeGap(read, 1, block)
		if err != nil {
			t.Fatal(err)
		}
		if got.AssumedBelow != 1 || got.VerifiedBelow != 1 || got.GapSince != nil {
			t.Fatalf("assumption after a gap stored with an offset: %+v", got)
		}
		if a := storedAccount(t, r); a.AssumedBelow != 1 || a.AssumedHeight != block.Height || a.GapSince != nil {
			t.Fatalf("stored assumption: %+v", a)
		}
	})

	t.Run("a wallet back long after", func(t *testing.T) {
		// The wallet was closed for thirty days after its first sight. The
		// fake chain refuses a read at any block but the current one.
		r := assumeRig(t, 3)
		r.advance(4_500_000, opens.Add(30*24*time.Hour), true)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedBelow != 3 || a.AssumedHeight != r.chain.block.Height || a.VerifiedBelow != 3 {
			t.Fatalf("assumption %+v", a)
		}
		// A nonce that moved while it was closed is a new gap, which waits
		// from the refresh that reads it.
		r = assumeRig(t, 3)
		r.setNonce(5)
		back := opens.Add(30 * 24 * time.Hour)
		r.advance(4_500_000, back, true)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedHeight != 0 || a.GapSince == nil || a.GapSince.Nonce != 5 || !a.GapSince.Time.Equal(back) {
			t.Fatalf("a nonce moved while closed: %+v", a)
		}
	})

	t.Run("another device", func(t *testing.T) {
		// This wallet created the account and verifies its own requests.
		r := assumeRig(t, 0)
		if err := r.db.StoreRheaOp(&db.RheaOp{ID: "c", Kind: db.RheaOpSupply, State: db.RheaStateSupplied, MCA: rheaTestMCA,
			Identity: string(rheaTestIdentity), Creation: true, CreatedAt: r.now}); err != nil {
			t.Fatal(err)
		}
		r.chain.execTx("tx0", rheaTestMCA, 0, true, true)
		r.history.add(rhea.HistoryTypeRelayer, "tx0")
		r.setNonce(1)
		r.advance(1000, opens.Add(time.Second), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.VerifiedBelow != 1 || a.GapSince != nil {
			t.Fatalf("own request: %+v", a)
		}
		// Another device's request, which the history doesn't list, makes
		// a gap: it has its own code, and the walk backs off.
		r.setNonce(2)
		seen := opens.Add(time.Minute)
		r.advance(10, seen, false)
		r.refreshQuiet()
		if g := storedAccount(t, r).GapSince; g == nil || g.Nonce != 2 || !g.Time.Equal(seen) {
			t.Fatalf("gap: %+v", g)
		}
		if a := r.admission(t); a.Open || !slices.Equal(a.Codes, []string{RheaAdmitGap}) {
			t.Fatalf("admission over the gap: %+v", a)
		}
		// The gap survives a restart and is assumed once the nonce has
		// held still for the wait, above what was verified.
		r.eng = newRheaEngine(tLogger, rhea.Mainnet, r.chain, r.history, r.db, func() []rheaIdentity { return r.ids })
		r.eng.now = func() time.Time { return r.now }
		r.eng.viewed.Store(true)
		r.eng.tickerRates = tripRates(t)
		r.advance(10, seen.Add(rheaGapWait), false)
		pages := r.history.pages
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedBelow != 2 || a.VerifiedBelow != 2 || a.GapSince != nil {
			t.Fatalf("assumption over the gap: %+v", a)
		}
		if r.history.pages != pages {
			t.Fatalf("the assumption read %d history pages", r.history.pages-pages)
		}
		if a := r.admission(t); !a.Open {
			t.Fatalf("admission after the assumption: %+v", a)
		}
		// Above the assumption the walk works as before, and needs nothing
		// below it: the records of nonces 0 and 1 can't be read.
		r.chain.execTx("tx1", rheaTestMCA, 1, true, true)
		r.chain.execTx("tx2", rheaTestMCA, 2, true, true)
		r.history.add(rhea.HistoryTypeRelayer, "tx1")
		r.history.add(rhea.HistoryTypeRelayer, "tx2")
		r.chain.txErr = map[string]error{"tx0": errors.New("down"), "tx1": errors.New("down")}
		r.setNonce(3)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.VerifiedBelow != 3 || a.AssumedBelow != 2 || a.GapSince != nil {
			t.Fatalf("after nonce 2's exec: %+v", a)
		}
	})

	t.Run("a gap the walk closes", func(t *testing.T) {
		r := assumeRig(t, 1)
		r.chain.execTx("tx0", rheaTestMCA, 0, true, true)
		r.history.add(rhea.HistoryTypeRelayer, "tx0")
		r.advance(10, rheaTestBlockTime.Add(time.Minute), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.VerifiedBelow != 1 || a.GapSince != nil || a.AssumedHeight != 0 {
			t.Fatalf("walk over the gap: %+v", a)
		}
	})

	t.Run("a business that may still be admitted", func(t *testing.T) {
		for _, state := range []string{db.RheaStateSigned, db.RheaStateSubmitted, db.RheaStateSubmitUnknown} {
			r := assumeRig(t, 1)
			op := &db.RheaOp{ID: "w", Kind: db.RheaOpWithdraw, State: state, MCA: rheaTestMCA, Identity: string(rheaTestIdentity),
				Relayer: &db.RheaRelayerLeg{Nonce: 1}, CreatedAt: r.now}
			if err := r.db.StoreRheaOp(op); err != nil {
				t.Fatal(err)
			}
			// No assumption, and the gap stays as it was.
			r.advance(1000, opens.Add(time.Second), false)
			r.refreshQuiet()
			if a := storedAccount(t, r); a.AssumedHeight != 0 || a.VerifiedBelow != 0 || a.GapSince == nil || a.GapSince.Nonce != 1 {
				t.Fatalf("%s: %+v", state, a)
			}
			// No gap is recorded while one may still be admitted.
			r.setNonce(2)
			r.refreshQuiet()
			if a := storedAccount(t, r); a.GapSince.Nonce != 1 {
				t.Fatalf("%s: gap recorded: %+v", state, a.GapSince)
			}
			// Once it ends, the gap moves and waits again.
			op.State = db.RheaStateWithdrawn
			if err := r.db.StoreRheaOp(op); err != nil {
				t.Fatal(err)
			}
			r.refreshQuiet()
			if a := storedAccount(t, r); a.AssumedHeight != 0 || a.GapSince.Nonce != 2 {
				t.Fatalf("%s ended: %+v", state, a)
			}
		}
	})

	t.Run("a take-out whose reply was lost", func(t *testing.T) {
		// This wallet's take-out consumed nonce 1, but its exec was never
		// found: the gap is assumed after the wait, the gate opens, and
		// the operation keeps its state.
		r := assumeRig(t, 0)
		r.advance(1000, opens.Add(time.Second), false)
		r.refreshQuiet()
		op := &db.RheaOp{ID: "w", Kind: db.RheaOpWithdraw, State: db.RheaStateNonceConsumedUnattributed, MCA: rheaTestMCA,
			Identity: string(rheaTestIdentity), Relayer: &db.RheaRelayerLeg{Nonce: 0}, CreatedAt: r.now}
		if err := r.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		r.setNonce(1)
		seen := opens.Add(time.Minute)
		r.advance(10, seen, false)
		r.refreshQuiet()
		if a := r.admission(t); a.Open || !slices.Equal(a.Codes, []string{RheaAdmitVerifying}) {
			t.Fatalf("admission while the lost reply waits: %+v", a)
		}
		r.advance(10, seen.Add(rheaGapWait), false)
		r.refreshQuiet()
		if a := storedAccount(t, r); a.AssumedBelow != 1 || a.VerifiedBelow != 1 {
			t.Fatalf("assumption over a lost reply: %+v", a)
		}
		if a := r.admission(t); !a.Open {
			t.Fatalf("admission after the assumption: %+v", a)
		}
		got, err := r.db.RheaOp("w")
		if err != nil || got.State != db.RheaStateNonceConsumedUnattributed {
			t.Fatalf("operation after the assumption: %+v, %v", got, err)
		}
	})
}
