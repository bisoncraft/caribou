//go:build !harness && !botlive

package core

import (
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// readingAt is a settled reading of a position with a pool share price of
// poolBal/poolShares.
func readingAt(height uint64, bal, shares, poolBal, poolShares string) *db.RheaReadingPoint {
	return &db.RheaReadingPoint{Height: height, Balance: bal, Shares: shares, Collateral: "0", Debt: "0",
		Plain: "0", PoolBalance: poolBal, PoolShares: poolShares, ExtraDecimals: 12, Decimals: 6}
}

func poolFlow(key string, height uint64, deposit bool, internal string) db.RheaPoolFlow {
	return db.RheaPoolFlow{Key: key, ReceiptID: key, Token: "usdc", Account: "mca", Deposit: deposit, Internal: internal, Height: height}
}

func TestSharesMatch(t *testing.T) {
	// The share price rises from 1 to 1.1 between the readings.
	prev := readingAt(10, "1000", "1000", "1000000", "1000000")
	at := func(shares string) *db.RheaReadingPoint { return readingAt(20, "0", shares, "1100000", "1000000") }
	tests := []struct {
		name   string
		shares string
		flows  []db.RheaPoolFlow
		want   bool
	}{
		{"no change, no flows", "1000", nil, true},
		{"change without flows", "1001", nil, false},
		// A deposit of 110 buys floor(110/1.1) = 100 shares at the high
		// price and floor(110/1) = 110 at the low one.
		{"deposit at the high price", "1100", []db.RheaPoolFlow{poolFlow("d", 15, true, "110")}, true},
		{"deposit at the low price", "1110", []db.RheaPoolFlow{poolFlow("d", 15, true, "110")}, true},
		{"deposit buying too many", "1111", []db.RheaPoolFlow{poolFlow("d", 15, true, "110")}, false},
		{"deposit buying too few", "1099", []db.RheaPoolFlow{poolFlow("d", 15, true, "110")}, false},
		// A withdrawal of 100 costs ceil(100/1) = 100 shares at the low
		// price and ceil(100/1.1) = 91 at the high one.
		{"withdrawal at the low price", "900", []db.RheaPoolFlow{poolFlow("w", 15, false, "100")}, true},
		{"withdrawal at the high price", "909", []db.RheaPoolFlow{poolFlow("w", 15, false, "100")}, true},
		{"withdrawal costing too little", "910", []db.RheaPoolFlow{poolFlow("w", 15, false, "100")}, false},
		{"withdrawal costing too much", "899", []db.RheaPoolFlow{poolFlow("w", 15, false, "100")}, false},
		{"deposit and withdrawal", "1000", []db.RheaPoolFlow{poolFlow("d", 12, true, "110"), poolFlow("w", 18, false, "100")}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := sharesMatch(prev, at(tt.shares), tt.flows)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tt.want {
				t.Fatalf("got %t, want %t", ok, tt.want)
			}
		})
	}
	// A fall in the share price uses the same bounds the other way round.
	fall := readingAt(20, "0", "1100", "900000", "1000000")
	if ok, err := sharesMatch(prev, fall, []db.RheaPoolFlow{poolFlow("d", 15, true, "99")}); err != nil || !ok {
		t.Fatalf("deposit across a fall: %t, %v", ok, err)
	}
	// Flows with no price at either reading can't be checked.
	empty := readingAt(10, "0", "0", "0", "0")
	if _, err := sharesMatch(empty, readingAt(20, "0", "10", "0", "0"), []db.RheaPoolFlow{poolFlow("d", 15, true, "10")}); err == nil {
		t.Fatalf("no error without a share price")
	}
}

func TestPeriodInterest(t *testing.T) {
	p := &db.RheaPeriod{StartHeight: 10, StartBalance: "1000"}
	op := func(flows ...db.RheaPoolFlow) *RheaOp { return &RheaOp{PoolFlows: flows} }
	ops := []*RheaOp{
		op(poolFlow("before", 10, true, "1000")), // at the start: inside the start balance
		op(poolFlow("dep", 12, true, "500")),
		op(poolFlow("wd", 15, false, "300"), poolFlow("fee", 15, false, "5")),
		op(poolFlow("later", 30, true, "999")), // above the reading
	}
	// The same flow on two operations counts once.
	ops = append(ops, op(poolFlow("dep", 12, true, "500")))
	r := readingAt(20, "1250", "0", "1", "1")
	got, err := periodInterest(p, "mca", "usdc", r, ops)
	if err != nil {
		t.Fatal(err)
	}
	// 1250 - 1000 + (300 + 5) - 500 = 55.
	if got.String() != "55" {
		t.Fatalf("interest %s, want 55", got)
	}
	// A fall in value gives negative interest.
	if got, _ := periodInterest(p, "mca", "usdc", readingAt(20, "1100", "0", "1", "1"), ops); got.String() != "-95" {
		t.Fatalf("interest after a fall %s, want -95", got)
	}
}

func TestRecordSplit(t *testing.T) {
	e := &rheaEngine{now: func() time.Time { return time.Unix(1, 0) }, db: &TDB{}, log: tLogger}
	op := &RheaOp{
		PoolFlows: []db.RheaPoolFlow{poolFlow("wd", 15, false, "300"), poolFlow("fee", 15, false, "5")},
		Split:     &db.RheaInterestSplit{PeriodID: "p", ReadingHeight: 10, Earned: "100"},
	}
	e.recordSplit(op)
	s := op.Split
	if !s.Recorded() || s.Released != "305" || s.Interest != "100" || s.Principal != "205" {
		t.Fatalf("split %+v", s)
	}
	// Recorded once: a later attribution leaves it as it is.
	op.PoolFlows = append(op.PoolFlows, poolFlow("more", 16, false, "1000"))
	e.recordSplit(op)
	if s.Released != "305" {
		t.Fatalf("split recorded again: %+v", s)
	}
	// Less released than available: all of it is interest.
	small := &RheaOp{PoolFlows: []db.RheaPoolFlow{poolFlow("wd", 15, false, "40")},
		Split: &db.RheaInterestSplit{PeriodID: "p", Earned: "100"}}
	e.recordSplit(small)
	if small.Split.Interest != "40" || small.Split.Principal != "0" {
		t.Fatalf("small split %+v", small.Split)
	}
	// Unknown at signing stays unknown.
	unknown := &RheaOp{PoolFlows: []db.RheaPoolFlow{poolFlow("wd", 15, false, "40")},
		Split: &db.RheaInterestSplit{Unknown: "no settled reading"}}
	e.recordSplit(unknown)
	if unknown.Split.Recorded() {
		t.Fatalf("unknown split recorded: %+v", unknown.Split)
	}
	// splitOut sums the recorded splits of one period.
	other := &RheaOp{Split: &db.RheaInterestSplit{PeriodID: "q", Interest: "7", Released: "7", SplitAt: s.SplitAt}}
	if got := splitOut([]*RheaOp{op, small, unknown, other}, "p"); got.String() != "140" {
		t.Fatalf("split out %s, want 140", got)
	}
}

func TestMergePoolFlows(t *testing.T) {
	a := poolFlow("a", 10, true, "100")
	b := poolFlow("b", 11, false, "50")
	o := &RheaOp{ID: "o", PoolFlows: []db.RheaPoolFlow{a}}
	other := &RheaOp{ID: "x", PoolFlows: []db.RheaPoolFlow{b}}
	all := []*RheaOp{o, other}

	// Seen again: nothing added.
	added, err := mergePoolFlows(o, []db.RheaPoolFlow{a}, all)
	if err != nil || added || len(o.PoolFlows) != 1 {
		t.Fatalf("repeat: added %t, %v, %d flows", added, err, len(o.PoolFlows))
	}
	// A conflicting copy of a recorded flow refuses the phase.
	bad := a
	bad.Internal = "101"
	if _, err := mergePoolFlows(o, []db.RheaPoolFlow{poolFlow("c", 12, true, "1"), bad}, all); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflict not refused: %v", err)
	}
	if len(o.PoolFlows) != 1 {
		t.Fatalf("refused phase added flows: %+v", o.PoolFlows)
	}
	badB := b
	badB.Height = 99
	if _, err := mergePoolFlows(o, []db.RheaPoolFlow{badB}, all); err == nil {
		t.Fatalf("conflict with another operation's flow not refused")
	}
	// A new flow is added once.
	c := poolFlow("c", 12, true, "1")
	added, err = mergePoolFlows(o, []db.RheaPoolFlow{c, c}, all)
	if err != nil || !added || len(o.PoolFlows) != 2 {
		t.Fatalf("new flow: added %t, %v, flows %+v", added, err, o.PoolFlows)
	}
	if !poolFlowsHave(o, []db.RheaPoolFlow{a, c}) || poolFlowsHave(o, []db.RheaPoolFlow{b}) {
		t.Fatalf("poolFlowsHave disagrees with %+v", o.PoolFlows)
	}
}

func TestLendingSideSubtractions(t *testing.T) {
	signed := &db.RheaRelayerLeg{Nonce: 1}
	wd := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: db.RheaStateSubmitted,
		GrossInternal: "1000", Relayer: signed}
	sweep := &RheaOp{ID: "s", Kind: db.RheaOpSweep, MCA: "mca", TokenID: "usdc", State: db.RheaStateSubmitted,
		Amount: "70", Relayer: signed, Leg: &db.RheaLeg{}}
	// An attributed withdrawal whose release lies above the reading still
	// counts; one at or below it is in the balance already.
	above := &RheaOp{ID: "a", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: intents.StatusSuccess,
		GrossInternal: "300", Relayer: signed, PoolFlows: []db.RheaPoolFlow{poolFlow("a", 25, false, "300")}, PoolFlowsKnown: true}
	below := &RheaOp{ID: "b", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: intents.StatusSuccess,
		GrossInternal: "200", Relayer: signed, PoolFlows: []db.RheaPoolFlow{poolFlow("b", 15, false, "200")}, PoolFlowsKnown: true}
	never := &RheaOp{ID: "n", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: db.RheaStateNotExecuted,
		GrossInternal: "5000", Relayer: signed}
	otherToken := &RheaOp{ID: "o", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdt", State: db.RheaStateSubmitted,
		GrossInternal: "5000", Relayer: signed}
	pt := readingAt(20, "0", "0", "1", "1")
	lent, plain := lendingSideSubtractions([]*RheaOp{wd, sweep, above, below, never, otherToken}, "mca", "usdc", pt)
	if lent.String() != "1300" || plain.String() != "70" {
		t.Fatalf("lent %s, plain %s", lent, plain)
	}

	// A withdrawal dismissed in EXECUTED, its exec never attributed, and a
	// dismissed sweep out: both are subtracted until a settled reading
	// whose block was requested after they ended.
	ended := time.Unix(1000, 0)
	dismissed := &RheaOp{ID: "d", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: db.RheaStateExecuted,
		GrossInternal: "400", Relayer: signed, Dismissal: &db.RheaDismissal{At: ended}, EndedAt: &ended}
	dsweep := &RheaOp{ID: "ds", Kind: db.RheaOpSweep, MCA: "mca", TokenID: "usdc", State: db.RheaStateExecuted,
		Amount: "30", Relayer: signed, Leg: &db.RheaLeg{}, Dismissal: &db.RheaDismissal{At: ended}, EndedAt: &ended}
	ops := []*RheaOp{dismissed, dsweep}
	for _, tt := range []struct {
		name        string
		fetchStart  time.Time
		lent, plain string
	}{
		{"block time unknown", time.Time{}, "400", "30"},
		{"block requested before the end", ended.Add(-time.Second), "400", "30"},
		{"block requested at the end", ended, "400", "30"},
		{"block requested after the end", ended.Add(time.Second), "0", "0"},
	} {
		pt := readingAt(20, "0", "0", "1", "1")
		pt.FetchStart = tt.fetchStart
		lent, plain := lendingSideSubtractions(ops, "mca", "usdc", pt)
		if lent.String() != tt.lent || plain.String() != tt.plain {
			t.Fatalf("%s: lent %s, plain %s; want %s, %s", tt.name, lent, plain, tt.lent, tt.plain)
		}
	}
	// A dismissed withdrawal whose flows are known counts by height, as an
	// attributed one does.
	known := *dismissed
	known.PoolFlowsKnown, known.PoolFlows = true, []db.RheaPoolFlow{poolFlow("k", 25, false, "400")}
	if lent, _ := lendingSideSubtractions([]*RheaOp{&known}, "mca", "usdc", readingAt(20, "0", "0", "1", "1")); lent.String() != "400" {
		t.Fatalf("known flows above the reading: lent %s", lent)
	}
	if lent, _ := lendingSideSubtractions([]*RheaOp{&known}, "mca", "usdc", readingAt(25, "0", "0", "1", "1")); lent.Sign() != 0 {
		t.Fatalf("known flows at the reading: lent %s", lent)
	}
}

// TestRheaOpenRules checks which operations hold up settled readings: a
// supply is open while it is active and its flows are not known.
func TestRheaOpenRules(t *testing.T) {
	inferredFailed := &RheaOp{Kind: db.RheaOpSupply, State: intents.StatusFailed,
		Leg: &db.RheaLeg{Status: intents.StatusFailed, Inferred: true}}
	retiredFailed := &RheaOp{Kind: db.RheaOpSupply, State: intents.StatusFailed,
		Leg: &db.RheaLeg{Status: intents.StatusFailed}}
	expired := &RheaOp{Kind: db.RheaOpSupply, State: IntentsStateExpired,
		Leg: &db.RheaLeg{Status: IntentsStateExpired, DepositTxID: "tx"}}
	oldSupplied := &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateSupplied, Leg: &db.RheaLeg{Status: intents.StatusSuccess}}
	sending := &RheaOp{Kind: db.RheaOpSupply, State: IntentsStateDepositSent, Leg: &db.RheaLeg{Status: IntentsStateDepositSent}}
	dismissed := &RheaOp{Kind: db.RheaOpSupply, State: IntentsStateDepositSent, Leg: &db.RheaLeg{},
		Dismissal: &db.RheaDismissal{At: time.Unix(1, 0)}}
	for _, tt := range []struct {
		name       string
		op         *RheaOp
		open       bool
		neverFunds bool
	}{
		// A FAILED inferred from a timeout can still settle late.
		{"inferred FAILED", inferredFailed, true, false},
		{"retired FAILED", retiredFailed, false, true},
		// An expired quote proves nothing about the money, but the record
		// is no longer active: it ends, and money of its that arrives is
		// found by the share check.
		{"EXPIRED", expired, false, false},
		{"SUPPLIED from before flows were kept", oldSupplied, false, false},
		{"deposit sent", sending, true, false},
		{"dismissed", dismissed, false, false},
	} {
		if got := opOpen(tt.op); got != tt.open {
			t.Errorf("%s: open %t, want %t", tt.name, got, tt.open)
		}
		if got := supplyNeverFunded(tt.op); got != tt.neverFunds {
			t.Errorf("%s: never funded %t, want %t", tt.name, got, tt.neverFunds)
		}
	}
}

// TestReadingSettled checks that a reading settles only with the nonce
// checkpoint equal to the account's nonce.
func TestReadingSettled(t *testing.T) {
	pt := readingAt(20, "0", "0", "1", "1")
	for _, tt := range []struct {
		verified, nonce uint64
		want            bool
	}{{10, 10, true}, {9, 10, false}, {50, 10, false}} {
		acct := &db.RheaAccount{MCA: "mca", VerifiedBelow: tt.verified}
		if got := readingSettled(acct, "usdc", pt, tt.nonce, nil, nil); got != tt.want {
			t.Errorf("checkpoint %d at nonce %d: settled %t, want %t", tt.verified, tt.nonce, got, tt.want)
		}
	}
}

// TestNextPeriods checks where counting periods start and end.
func TestNextPeriods(t *testing.T) {
	e := &rheaEngine{log: tLogger, now: func() time.Time { return time.Unix(1, 0) },
		identities: func() []rheaIdentity { return []rheaIdentity{{Identity: "id"}} }}
	acct := &db.RheaAccount{AccountManager: "am", MCA: "mca"}
	// The creation supply's starting reading: no shares, a pool price of 1.
	start := readingAt(5, "0", "0", "1000000", "1000000")
	creation := &RheaOp{Kind: db.RheaOpSupply, Creation: true, Identity: "id", TokenID: "usdc", StartReading: start,
		PoolFlows: []db.RheaPoolFlow{poolFlow("dep", 8, true, "100")}, PoolFlowsKnown: true}
	ops := []*RheaOp{creation}

	t.Run("creation checked from its starting reading", func(t *testing.T) {
		ps, err := e.nextPeriods(acct, "usdc", nil, nil, readingAt(10, "100", "100", "1000100", "1000100"), ops)
		if err != nil || len(ps) != 1 || ps[0].Reason != db.RheaPeriodFirstDeposit || ps[0].StartHeight != 5 || ps[0].StartBalance != "0" {
			t.Fatalf("periods %+v, %v", ps, err)
		}
	})
	t.Run("outside deposit before the first settled reading", func(t *testing.T) {
		// 55 more shares than the recorded deposit explains.
		cur := readingAt(10, "155", "155", "1000155", "1000155")
		ps, err := e.nextPeriods(acct, "usdc", nil, nil, cur, ops)
		if err != nil || len(ps) != 1 || ps[0].Reason != db.RheaPeriodFound || ps[0].StartHeight != 10 || ps[0].StartBalance != "155" {
			t.Fatalf("periods %+v, %v", ps, err)
		}
	})
	t.Run("another token starts at its first settled reading", func(t *testing.T) {
		cur := readingAt(200, "155", "155", "1000", "1000")
		ps, err := e.nextPeriods(acct, "usdt", nil, nil, cur, ops)
		if err != nil || len(ps) != 1 || ps[0].Reason != db.RheaPeriodFound || ps[0].StartBalance != "155" {
			t.Fatalf("periods %+v, %v", ps, err)
		}
	})
	t.Run("foreign exec before the first settled reading", func(t *testing.T) {
		cur := readingAt(10, "100", "100", "1000100", "1000100")
		cur.ForeignNonce = 3
		ps, err := e.nextPeriods(acct, "usdc", nil, nil, cur, ops)
		if err != nil || len(ps) != 1 || ps[0].Reason != db.RheaPeriodFound {
			t.Fatalf("periods %+v, %v", ps, err)
		}
	})
	t.Run("an end below the period's start is refused", func(t *testing.T) {
		open := []*db.RheaPeriod{{ID: "p", StartHeight: 20, StartBalance: "200", StartShares: "200"}}
		prev := readingAt(10, "100", "100", "1", "1")
		cur := readingAt(21, "300", "300", "1", "1")
		if _, err := e.nextPeriods(acct, "usdc", open, prev, cur, nil); err == nil {
			t.Fatalf("period ended below its start")
		}
		if open[0].Ended {
			t.Fatalf("the stored list was changed")
		}
	})
	t.Run("a release with an unknown split ends the period", func(t *testing.T) {
		open := []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "100", StartShares: "100"}}
		prev := readingAt(20, "100", "100", "1", "1")
		cur := readingAt(30, "80", "80", "1", "1")
		wd := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, PoolFlows: []db.RheaPoolFlow{poolFlow("w", 25, false, "20")}, PoolFlowsKnown: true}
		// A split only waiting to be recorded leaves the period open.
		wd.Split = &db.RheaInterestSplit{PeriodID: "p", Earned: "0"}
		ps, err := e.nextPeriods(acct, "usdc", open, prev, cur, []*RheaOp{wd})
		if err != nil || len(ps) != 1 || ps[0].Ended {
			t.Fatalf("pending split: %+v, %v", ps, err)
		}
		wd.Split = &db.RheaInterestSplit{Unknown: "no settled reading of the position"}
		ps, err = e.nextPeriods(acct, "usdc", open, prev, cur, []*RheaOp{wd})
		if err != nil || len(ps) != 2 || !ps[0].Ended || ps[0].EndHeight != 20 || ps[1].Reason != db.RheaPeriodRestarted || ps[1].StartHeight != 30 {
			t.Fatalf("unknown split: %+v, %v", ps, err)
		}
	})
	t.Run("unmatched activity ends the period at the last settled reading", func(t *testing.T) {
		open := []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "100", StartShares: "100"}}
		prev := readingAt(20, "110", "100", "11", "10")
		cur := readingAt(30, "210", "190", "11", "10")
		ps, err := e.nextPeriods(acct, "usdc", open, prev, cur, nil)
		if err != nil || len(ps) != 2 || !ps[0].Ended || ps[0].EndHeight != 20 || ps[0].FinalInterest != "10" ||
			ps[1].Reason != db.RheaPeriodRestarted || ps[1].StartHeight != 30 {
			t.Fatalf("periods %+v, %v", ps, err)
		}
	})
	// A gap assumption takes nonces this wallet didn't record as complete:
	// what they did isn't known, so the period ends once at the last settled
	// reading before it, however well the shares match.
	t.Run("an assumption ends the period once", func(t *testing.T) {
		assumed := &db.RheaAccount{AccountManager: "am", MCA: "mca", AssumedBelow: 4, AssumedHeight: 300}
		open := []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "100", StartShares: "100"}}
		// The pool grew by 3%, and the shares match.
		prev := readingAt(100, "100", "100", "100", "100")
		for _, h := range []uint64{300, 310, 5000} { // at, after, and a first good read long after
			cur := readingAt(h, "103", "100", "103", "100")
			ps, err := e.nextPeriods(assumed, "usdc", open, prev, cur, nil)
			if err != nil || len(ps) != 2 || !ps[0].Ended || ps[0].EndHeight != 100 || ps[0].FinalInterest != "0" ||
				ps[1].Reason != db.RheaPeriodRestarted || ps[1].StartHeight != h {
				t.Fatalf("read at %d: periods %+v, %v", h, ps, err)
			}
		}
		// Below the assumption, and once past it, the period stays open.
		for _, pair := range [][2]uint64{{100, 299}, {300, 310}, {310, 320}} {
			prev := readingAt(pair[0], "100", "100", "100", "100")
			cur := readingAt(pair[1], "103", "100", "103", "100")
			ps, err := e.nextPeriods(assumed, "usdc", open, prev, cur, nil)
			if err != nil || len(ps) != 1 || ps[0].Ended {
				t.Fatalf("%d to %d: periods %+v, %v", pair[0], pair[1], ps, err)
			}
		}
	})
	t.Run("an assumption isn't bridged by the creation's starting reading", func(t *testing.T) {
		assumed := &db.RheaAccount{AccountManager: "am", MCA: "mca", AssumedBelow: 4, AssumedHeight: 9}
		ps, err := e.nextPeriods(assumed, "usdc", nil, nil, readingAt(10, "100", "100", "1000100", "1000100"), ops)
		if err != nil || len(ps) != 1 || ps[0].Reason != db.RheaPeriodFound || ps[0].StartHeight != 10 {
			t.Fatalf("periods %+v, %v", ps, err)
		}
		// An assumption at or below the starting reading is no gap in it.
		assumed.AssumedHeight = 5
		ps, err = e.nextPeriods(assumed, "usdc", nil, nil, readingAt(10, "100", "100", "1000100", "1000100"), ops)
		if err != nil || len(ps) != 1 || ps[0].Reason != db.RheaPeriodFirstDeposit {
			t.Fatalf("assumed at the start: periods %+v, %v", ps, err)
		}
	})
}

func TestRheaTokenPerNEAR(t *testing.T) {
	tests := []struct {
		name              string
		isNEAR            bool
		nearUSD, tokenUSD float64
		decimals          uint8
		want              string
	}{
		{"usdc at 2.168", false, 2.168, 1, 6, "2168000"},
		{"usdc at 3", false, 3, 1, 6, "3000000"},
		{"usdc at 0.625", false, 3, 0.625, 6, "4800000"},
		{"rounds up", false, 1, 3, 6, "333334"},
		{"wnear", true, 0, 0, 24, "1000000000000000000000000"},
	}
	for _, tt := range tests {
		got, err := rheaTokenPerNEAR(tt.isNEAR, tt.nearUSD, tt.tokenUSD, tt.decimals)
		if err != nil || got.String() != tt.want {
			t.Fatalf("%s: %v, %v; want %s", tt.name, got, err, tt.want)
		}
	}
	// The mainnet vector: GAS_FEE 3000 with one deposit at those prices.
	perNEAR, _ := rheaTokenPerNEAR(false, 2.168, 1, 6)
	if fee, err := rhea.RelayerFee(big.NewInt(3000), perNEAR, 1); err != nil || fee.String() != "5710" {
		t.Fatalf("fee %v, %v; want 5710", fee, err)
	}
	if _, err := rheaTokenPerNEAR(false, 0, 1, 6); err == nil {
		t.Fatalf("no error for a zero NEAR price")
	}
}

// TestRheaSummaryFromRecords checks the summary's withheld values and
// unknown amounts, worked out from stored records alone.
func TestRheaSummaryFromRecords(t *testing.T) {
	r := newRheaTestRig(t)
	r.eng.tickerRates = func() map[string]float64 {
		rates := make(map[string]float64)
		for _, m := range rhea.Mainnet.Markets {
			rates[m.FiatTicker] = 1
		}
		return rates
	}
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	id := r.ids[0]
	summary := func() (*RheaSummary, *RheaMarketSummary) {
		t.Helper()
		snap, err := r.db.RheaSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		s := r.eng.summary(snap, nil)
		for _, ms := range s.Markets {
			if ms.TokenID == token {
				return s, ms
			}
		}
		t.Fatalf("no %s market", token)
		return nil, nil
	}
	has := func(reasons []string, part string) bool {
		for _, r := range reasons {
			if strings.Contains(r, part) {
				return true
			}
		}
		return false
	}
	store := func(pt *db.RheaReadingPoint) {
		t.Helper()
		pt.Time, pt.ReadAt = r.now, r.now
		if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt}); err != nil {
			t.Fatal(err)
		}
	}

	// An account record alone names the account: its markets are unread,
	// and the total says so.
	if err := r.db.StoreRheaAccount(&db.RheaAccount{AccountManager: am, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), MCA: "mca"}); err != nil {
		t.Fatal(err)
	}
	if s, ms := summary(); s.MCA != "mca" || !has(s.Incomplete, "has not been read") || ms.Value.Status != RheaAmountUnknown {
		t.Fatalf("account record alone: %+v", s)
	}

	// Debt: the parts are shown and the value is withheld.
	pt := readingAt(20, "100000000000000000000", "100", "1", "1")
	pt.Debt = "40000000000000000000"
	store(pt)
	s, ms := summary()
	if ms.Value.Status != RheaAmountUnknown || ms.Lent.Amount != "100000000" || ms.Debt.Amount != "40000000" ||
		!has(s.Incomplete, "collateral or debt") {
		t.Fatalf("debt: %+v, incomplete %v", ms, s.Incomplete)
	}

	// Debt below one token unit still withholds the value.
	pt = readingAt(20, "100000000000000000000", "100", "1", "1")
	pt.Debt = "1"
	store(pt)
	if s, ms = summary(); ms.Value.Status != RheaAmountUnknown || ms.Debt.Amount != "0" || !has(s.Incomplete, "collateral or debt") {
		t.Fatalf("debt below a unit: %+v, incomplete %v", ms, s.Incomplete)
	}

	// An asset outside the allowlist: the value is withheld and named.
	pt = readingAt(21, "100000000000000000000", "100", "1", "1")
	pt.Unlisted = []string{"other.near"}
	store(pt)
	if s, ms = summary(); ms.Value.Status != RheaAmountUnknown || len(s.Unlisted) != 1 || !has(s.Incomplete, "doesn't list") {
		t.Fatalf("unlisted: %+v, %+v", ms, s)
	}

	// A stored amount that can't be read is unknown, never zero.
	pt = readingAt(22, "100000000000000000000", "100", "1", "1")
	pt.Plain = ""
	store(pt)
	if s, ms = summary(); ms.Unlent.Status != RheaAmountUnknown || ms.Value.Status != RheaAmountUnknown ||
		ms.Lent.Amount != "100000000" || !has(s.Incomplete, "can't be read") {
		t.Fatalf("bad amount: %+v, incomplete %v", ms, s.Incomplete)
	}

	// Without any of those, the value is lent + unlent.
	store(readingAt(23, "100000000000000000000", "100", "1", "1"))
	if s, ms = summary(); ms.Value.Amount != "100000000" || ms.Value.Status != RheaAmountCurrent || has(s.Incomplete, "USDC") {
		t.Fatalf("value: %+v, incomplete %v", ms, s.Incomplete)
	}
}

// TestRheaReadingErrorOrder checks that a read clears only an error
// recorded before it.
func TestRheaReadingErrorOrder(t *testing.T) {
	r := newRheaTestRig(t)
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	acct := &db.RheaAccount{AccountManager: am, MCA: "mca"}
	errAt := r.now
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Error: "rpc down", ErrorAt: &errAt}); err != nil {
		t.Fatal(err)
	}
	stored := func() *db.RheaReading {
		t.Helper()
		rs, err := r.db.RheaReadings()
		if err != nil || len(rs) != 1 {
			t.Fatalf("readings %+v, %v", rs, err)
		}
		return rs[0]
	}
	older := readingAt(10, "1", "1", "1", "1")
	older.ReadAt = errAt.Add(-time.Second)
	if _, err := r.eng.storeReading(acct, token, older, 0); err != nil {
		t.Fatal(err)
	}
	if rec := stored(); rec.Error != "rpc down" || rec.Last.Height != 10 {
		t.Fatalf("an older read cleared a newer error: %+v", rec)
	}
	newer := readingAt(11, "1", "1", "1", "1")
	newer.ReadAt = errAt.Add(time.Second)
	if _, err := r.eng.storeReading(acct, token, newer, 0); err != nil {
		t.Fatal(err)
	}
	if rec := stored(); rec.Error != "" || rec.ErrorAt != nil {
		t.Fatalf("a newer read kept the error: %+v", rec)
	}
}

// TestRecordSplitOrder checks that withdrawals signed before either is
// attributed never split out more interest than the period earned, in
// either order of attribution and across a restart.
func TestRecordSplitOrder(t *testing.T) {
	for _, restart := range []bool{false, true} {
		r := newRheaTestRig(t)
		eng := r.eng
		// Both were signed at a reading where the period had earned 10.
		for _, id := range []string{"w1", "w2"} {
			op := &RheaOp{ID: id, Kind: db.RheaOpWithdraw, State: db.RheaStateExecuted, MCA: "mca", TokenID: "usdc",
				Relayer: &db.RheaRelayerLeg{}, Split: &db.RheaInterestSplit{PeriodID: "p", ReadingHeight: 10, Earned: "10"}}
			if err := r.db.StoreRheaOp(op); err != nil {
				t.Fatal(err)
			}
		}
		attribute := func(id string) {
			t.Helper()
			if _, err := eng.updateOp(id, func(o *RheaOp) bool {
				o.PoolFlows, o.PoolFlowsKnown = []db.RheaPoolFlow{poolFlow("r"+id, 20, false, "20")}, true
				return eng.recordSplit(o)
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Attributed in reverse order of signing.
		attribute("w2")
		if restart {
			eng = newRheaEngine(tLogger, rhea.Mainnet, r.chain, r.history, r.db, func() []rheaIdentity { return r.ids })
			eng.now = func() time.Time { return r.now }
		}
		attribute("w1")
		ops, err := r.db.RheaOps()
		if err != nil {
			t.Fatal(err)
		}
		total := new(big.Int)
		for _, op := range ops {
			if !op.Split.Recorded() {
				t.Fatalf("restart %t: split of %s not recorded", restart, op.ID)
			}
			total.Add(total, amountInt(t, op.Split.Interest))
		}
		if total.String() != "10" {
			t.Fatalf("restart %t: total interest %s, want 10", restart, total)
		}
	}

	// When the other withdrawals can't be read, nothing is recorded, and a
	// later pass records it.
	r := newRheaTestRig(t)
	op := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, State: db.RheaStateExecuted, MCA: "mca", TokenID: "usdc", Relayer: &db.RheaRelayerLeg{},
		PoolFlows: []db.RheaPoolFlow{poolFlow("rw", 20, false, "20")}, PoolFlowsKnown: true,
		Split: &db.RheaInterestSplit{PeriodID: "p", Earned: "10"}}
	if err := r.db.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
	r.db.rheaSnapshotOnly = true
	if r.eng.recordSplit(op) || op.Split.Recorded() {
		t.Fatalf("split recorded without the other withdrawals")
	}
	r.db.rheaSnapshotOnly = false
	r.eng.recordPendingSplits()
	if got, err := r.db.RheaOp("w"); err != nil || !got.Split.Recorded() || got.Split.Interest != "10" {
		t.Fatalf("pending split: %+v, %v", got.Split, err)
	}
}

// TestRheaValueTwoWithdrawals checks that the value takes both deductions
// together: 100 lent and 100 in the account's own balance, then two
// withdrawals of 70 with a 0.01 fee each before any newer settled reading.
func TestRheaValueTwoWithdrawals(t *testing.T) {
	r := newRheaTestRig(t)
	r.eng.tickerRates = func() map[string]float64 {
		rates := make(map[string]float64)
		for _, m := range rhea.Mainnet.Markets {
			rates[m.FiatTicker] = 1
		}
		return rates
	}
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	pt := readingAt(20, "100000000000000000000", "100", "1", "1")
	pt.Plain, pt.Time, pt.ReadAt = "100000000", r.now, r.now
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"w1", "w2"} {
		if err := r.db.StoreRheaOp(&RheaOp{ID: id, Kind: db.RheaOpWithdraw, State: db.RheaStateSubmitted, MCA: "mca", TokenID: token,
			Identity: string(r.ids[0].Identity), Relayer: &db.RheaRelayerLeg{Nonce: 1}, GrossInternal: "70010000000000000000"}); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := r.db.RheaSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, ms := range r.eng.summary(snap, nil).Markets {
		if ms.TokenID != token {
			continue
		}
		if ms.Value.Amount != "59980000" || ms.Lent.Amount != "0" || ms.Unlent.Amount != "100000000" {
			t.Fatalf("value %+v, lent %+v, unlent %+v", ms.Value, ms.Lent, ms.Unlent)
		}
		return
	}
	t.Fatalf("no %s market", token)
}

// TestRheaOldBlocks checks that a reading's age is its block's, and that an
// old or lower block can't announce a market reopening.
func TestRheaOldBlocks(t *testing.T) {
	r := newRheaTestRig(t)
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	// A week-old block read just now.
	pt := readingAt(20, "100000000000000000000", "100", "1", "1")
	pt.Time, pt.ReadAt = r.now.Add(-7*24*time.Hour), r.now
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt}); err != nil {
		t.Fatal(err)
	}
	snap, err := r.db.RheaSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, ms := range r.eng.summary(snap, nil).Markets {
		if ms.TokenID == token && (ms.Lent.Status != RheaAmountOld || !ms.Lent.Time.Equal(pt.Time)) {
			t.Fatalf("old block: %+v", ms.Lent)
		}
	}

	// A block far in the future is old too.
	pt = readingAt(21, "100000000000000000000", "100", "1", "1")
	pt.Time, pt.ReadAt = r.now.Add(rhea.MaxClockSkew+time.Hour), r.now
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt}); err != nil {
		t.Fatal(err)
	}
	if snap, err = r.db.RheaSnapshot(); err != nil {
		t.Fatal(err)
	}
	for _, ms := range r.eng.summary(snap, nil).Markets {
		if ms.TokenID == token && ms.Lent.Status != RheaAmountOld {
			t.Fatalf("future block: %+v", ms.Lent)
		}
	}

	var notes int
	r.eng.notify = func(Notification) { notes++ }
	m := rhea.Mainnet.Markets[0]
	at := func(height uint64, age time.Duration) RheaBlock {
		return RheaBlock{Height: height, Time: r.now.Add(-age)}
	}
	r.eng.noteMarketOpen(m, false, at(100, 0))
	// An old block saying Running is skipped.
	r.eng.noteMarketOpen(m, true, at(101, 7*24*time.Hour))
	// So is a lower block arriving late.
	r.eng.noteMarketOpen(m, true, at(99, 0))
	if notes != 0 {
		t.Fatalf("%d reopening notes from old or lower blocks", notes)
	}
	r.eng.noteMarketOpen(m, true, at(102, 0))
	if notes != 1 {
		t.Fatalf("%d notes for a reopening", notes)
	}
}

// TestSplitAtSigning checks that a position without a baseline has an
// unknown split, and a record that can't be read is an error.
func TestSplitAtSigning(t *testing.T) {
	r := newRheaTestRig(t)
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	if s, err := r.eng.splitAtSigning(r.ids[0], "mca", token); err != nil || s.Unknown == "" {
		t.Fatalf("no reading: %+v, %v", s, err)
	}
	pt := readingAt(20, "100", "100", "1", "1")
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt}); err != nil {
		t.Fatal(err)
	}
	if s, err := r.eng.splitAtSigning(r.ids[0], "mca", token); err != nil || s.Unknown == "" {
		t.Fatalf("no period: %+v, %v", s, err)
	}
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt,
		Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "90", StartShares: "90"}}}); err != nil {
		t.Fatal(err)
	}
	if s, err := r.eng.splitAtSigning(r.ids[0], "mca", token); err != nil || s.Earned != "10" || s.PeriodID != "p" {
		t.Fatalf("period: %+v, %v", s, err)
	}
	// After a gap assumption, a settled reading below it is no point to
	// split at: the nonces taken as complete may have taken the interest
	// out already. The split is unknown until a settled reading above it.
	id := r.ids[0]
	acct := &db.RheaAccount{AccountManager: am, Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
		MCA: "mca", VerifiedBelow: 4, AssumedBelow: 4, AssumedHeight: 300}
	if err := r.db.StoreRheaAccount(acct); err != nil {
		t.Fatal(err)
	}
	if s, err := r.eng.splitAtSigning(id, "mca", token); err != nil || s.Unknown == "" {
		t.Fatalf("settled below the assumption: %+v, %v", s, err)
	}
	after := readingAt(310, "100", "100", "1", "1")
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: after, LastSettled: after,
		Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "90", StartShares: "90", Ended: true, EndHeight: 20},
			{ID: "q", StartHeight: 310, StartBalance: "100", StartShares: "100"}}}); err != nil {
		t.Fatal(err)
	}
	if s, err := r.eng.splitAtSigning(id, "mca", token); err != nil || s.Unknown != "" || s.PeriodID != "q" || s.Earned != "0" {
		t.Fatalf("settled above the assumption: %+v, %v", s, err)
	}
	// Another account's assumption doesn't apply.
	acct.MCA = "other"
	if err := r.db.StoreRheaAccount(acct); err != nil {
		t.Fatal(err)
	}
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt,
		Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "90", StartShares: "90"}}}); err != nil {
		t.Fatal(err)
	}
	if s, err := r.eng.splitAtSigning(id, "mca", token); err != nil || s.Earned != "10" {
		t.Fatalf("another account's assumption: %+v, %v", s, err)
	}
	// A damaged record makes the split unknown, never an error.
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt,
		Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 10, StartBalance: "bad", StartShares: "90"}}}); err != nil {
		t.Fatal(err)
	}
	if s, err := r.eng.splitAtSigning(r.ids[0], "mca", token); err != nil || s.Unknown == "" {
		t.Fatalf("damaged record: %+v, %v", s, err)
	}
	r.db.rheaOpsFails = 1
	if s, err := r.eng.splitAtSigning(r.ids[0], "mca", token); err == nil {
		t.Fatalf("operations read failed: %+v", s)
	}
	r.db.rheaSnapshotOnly = true
	if s, err := r.eng.splitAtSigning(r.ids[0], "mca", token); err == nil {
		t.Fatalf("reading read failed: %+v", s)
	}
}

// TestRheaSummaryFound checks that a market is marked found only when its
// first counting period found money already in the position and no supply
// recorded here created the account: after a restore, or for an account
// opened elsewhere with the same key, but not when this wallet's own first
// supply couldn't be matched.
func TestRheaSummaryFound(t *testing.T) {
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	creation := func(state string) *RheaOp {
		return &RheaOp{ID: "s1", Kind: db.RheaOpSupply, State: state, MCA: "mca", TokenID: token, Creation: true}
	}
	// noMCA is a creation supply that hasn't learned its account yet.
	noMCA := func(state string, dismissed bool) *RheaOp {
		op := creation(state)
		op.MCA = ""
		if dismissed {
			op.Dismissal = &db.RheaDismissal{}
		}
		return op
	}
	otherMCA := creation(db.RheaStateSupplied)
	otherMCA.MCA = "other"
	tests := []struct {
		name   string
		reason string
		ops    []*RheaOp
		want   bool
		empty  bool
	}{
		{"restored, nothing recorded", db.RheaPeriodFound, nil, true, false},
		{"own first supply unmatched", db.RheaPeriodFound, []*RheaOp{creation(db.RheaStateSupplied)}, false, false},
		{"own first supply still open", db.RheaPeriodFound, []*RheaOp{creation(db.RheaStateDelivered)}, false, false},
		{"opened elsewhere, a later supply here", db.RheaPeriodFound,
			[]*RheaOp{{ID: "s2", Kind: db.RheaOpSupply, State: db.RheaStateSupplied, MCA: "mca", TokenID: token}}, true, false},
		{"own creation supply failed", db.RheaPeriodFound, []*RheaOp{creation(intents.StatusRefunded)}, true, false},
		{"counted from the first deposit", db.RheaPeriodFirstDeposit, []*RheaOp{creation(db.RheaStateSupplied)}, false, false},
		{"found empty", db.RheaPeriodFound, nil, false, true},
		{"first deposit from empty", db.RheaPeriodFirstDeposit, []*RheaOp{creation(db.RheaStateSupplied)}, false, true},
		{"creation of another account", db.RheaPeriodFound, []*RheaOp{otherMCA}, true, false},
		{"creation under way, account not known", db.RheaPeriodFound, []*RheaOp{noMCA(IntentsStateDepositSent, false)}, false, false},
		{"dismissed creation without an account", db.RheaPeriodFound, []*RheaOp{noMCA(IntentsStateDepositSent, true)}, true, false},
		{"ended creation without an account", db.RheaPeriodFound, []*RheaOp{noMCA(IntentsStateExpired, false)}, true, false},
	}
	for _, tt := range tests {
		r := newRheaTestRig(t)
		balance := "100000000000000000000"
		if tt.empty {
			balance = "0"
		}
		pt := readingAt(20, balance, "100", "1", "1")
		pt.Time, pt.ReadAt = r.now, r.now
		rec := &db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt,
			Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 20, StartTime: r.now, StartBalance: pt.Balance, StartShares: pt.Shares, Reason: tt.reason}}}
		if err := r.db.StoreRheaReading(rec); err != nil {
			t.Fatal(err)
		}
		for _, op := range tt.ops {
			op.Identity = string(r.ids[0].Identity)
			if err := r.db.StoreRheaOp(op); err != nil {
				t.Fatal(err)
			}
		}
		snap, err := r.db.RheaSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		var got *RheaMarketSummary
		for _, ms := range r.eng.summary(snap, nil).Markets {
			if ms.TokenID == token {
				got = ms
			}
		}
		if got == nil || got.Found != tt.want {
			t.Fatalf("%s: found %v, want %v", tt.name, got != nil && got.Found, tt.want)
		}
		// Only a found start with nothing lent leaves when earning began
		// unknown; a first deposit's period starting empty dates it.
		if wantUnlent := tt.empty && tt.reason == db.RheaPeriodFound; got.StartedUnlent != wantUnlent {
			t.Fatalf("%s: started unlent %v, want %v", tt.name, got.StartedUnlent, wantUnlent)
		}
	}
}

// TestRheaSummaryUnsettled checks which reading a market's amounts come
// from: the newest one, settled or not, while no operation of this wallet
// is open on the position, and the last settled one, with the money on its
// way listed apart, while one is.
func TestRheaSummaryUnsettled(t *testing.T) {
	r := newRheaTestRig(t)
	r.eng.tickerRates = func() map[string]float64 {
		rates := make(map[string]float64)
		for _, m := range rhea.Mainnet.Markets {
			rates[m.FiatTicker] = 1
		}
		return rates
	}
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	id := r.ids[0]
	if err := r.db.StoreRheaAccount(&db.RheaAccount{AccountManager: am, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), MCA: "mca"}); err != nil {
		t.Fatal(err)
	}
	summary := func() (*RheaSummary, *RheaMarketSummary) {
		t.Helper()
		snap, err := r.db.RheaSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		s := r.eng.summary(snap, nil)
		for _, ms := range s.Markets {
			if ms.TokenID == token {
				return s, ms
			}
		}
		t.Fatalf("no %s market", token)
		return nil, nil
	}
	// mine lists the reasons given for this market only: the others are
	// unread in this test.
	mine := func(s *RheaSummary) []string {
		var out []string
		for _, r := range s.Incomplete {
			if strings.Contains(r, "USDC") {
				out = append(out, r)
			}
		}
		return out
	}
	point := func(height uint64, bal string) *db.RheaReadingPoint {
		pt := readingAt(height, bal, "100", "1", "1")
		pt.Time, pt.ReadAt = r.now, r.now
		return pt
	}
	store := func(last, settled *db.RheaReadingPoint) {
		t.Helper()
		rec := &db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: last, LastSettled: settled}
		if settled != nil {
			rec.Periods = []*db.RheaPeriod{{ID: "p", StartHeight: settled.Height, StartTime: r.now,
				StartBalance: settled.Balance, StartShares: settled.Shares, Reason: db.RheaPeriodFound}}
		}
		if err := r.db.StoreRheaReading(rec); err != nil {
			t.Fatal(err)
		}
	}

	// A restore during the window: one reading, not settled. Its amounts
	// count in full, and interest is unknown, never zero.
	store(point(30, "100000000000000000000"), nil)
	s, ms := summary()
	if ms.Lent.Amount != "100000000" || ms.Value.Amount != "100000000" || ms.Value.Status != RheaAmountCurrent ||
		len(mine(s)) != 0 || ms.InterestAllPeriods.Status != RheaAmountUnknown {
		t.Fatalf("unsettled only: %+v, incomplete %v", ms, mine(s))
	}

	// A newer reading than the settled one is shown, interest still unknown.
	store(point(30, "100000000000000000000"), point(20, "50000000000000000000"))
	if s, ms = summary(); ms.Value.Amount != "100000000" || len(mine(s)) != 0 || ms.InterestAllPeriods.Status != RheaAmountUnknown {
		t.Fatalf("newer unsettled: %+v, incomplete %v", ms, mine(s))
	}
	// When interest began counting is known from the periods all the same.
	if ms.Started == nil || !ms.Started.Equal(r.now) {
		t.Fatalf("newer unsettled: started %v", ms.Started)
	}

	// Settled at the newest block: interest is counted.
	settled := point(30, "100000000000000000000")
	store(settled, settled)
	if _, ms = summary(); ms.Value.Amount != "100000000" || ms.InterestAllPeriods.Status == RheaAmountUnknown {
		t.Fatalf("settled: %+v", ms)
	}

	// A withdrawal of this wallet's open on the position: the settled
	// reading is shown, as against it the money on its way is listed.
	wd := &RheaOp{ID: "w1", Kind: db.RheaOpWithdraw, Identity: string(id.Identity), MCA: "mca", TokenID: token,
		State: db.RheaStateSubmitted, Relayer: &db.RheaRelayerLeg{}, CreatedAt: r.now}
	if err := r.db.StoreRheaOp(wd); err != nil {
		t.Fatal(err)
	}
	store(point(30, "100000000000000000000"), point(20, "50000000000000000000"))
	if s, ms = summary(); ms.Lent.Amount != "50000000" || ms.Value.Status != RheaAmountChecking || len(mine(s)) != 0 {
		t.Fatalf("open operation: %+v, incomplete %v", ms, mine(s))
	}

	// With one open and nothing settled, the value is unknown, and the
	// reason given is not that the market is unread.
	store(point(30, "100000000000000000000"), nil)
	if s, ms = summary(); ms.Value.Status != RheaAmountUnknown || len(mine(s)) != 1 ||
		strings.Contains(mine(s)[0], "has not been read") {
		t.Fatalf("open operation, nothing settled: %+v, incomplete %v", ms, mine(s))
	}

	// No reading at all: unread.
	wd.Dismissal = &db.RheaDismissal{}
	if err := r.db.StoreRheaOp(wd); err != nil {
		t.Fatal(err)
	}
	store(nil, nil)
	if s, _ = summary(); len(mine(s)) != 1 || !strings.Contains(mine(s)[0], "has not been read") {
		t.Fatalf("no reading: incomplete %v", mine(s))
	}
}

// TestLendingSideMovements checks that an operation with recorded movements
// takes off only those above the reading: a release from the lent balance,
// its proceeds into the account's own balance, the transfers out of it, and
// never a credit paid back after the release, such as a refund.
func TestLendingSideMovements(t *testing.T) {
	signed := &db.RheaRelayerLeg{Nonce: 1}
	const e18 = "000000000000000000"
	// A $40 withdrawal: $39.50 released into the account and sent on at
	// blocks 29 and 30, the $0.50 fee released to the relayer at 29, and
	// $39.40 refunded into the account at 40.
	wd := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: db.RheaStateStranded,
		GrossInternal: "40" + e18, Relayer: signed, PoolFlowsKnown: true,
		PoolFlows: []db.RheaPoolFlow{poolFlow("rel", 29, false, "39500000"+"000000000000"), poolFlow("fee", 29, false, "500000"+"000000000000")},
		Ledger:    []db.RheaLedgerEvent{credit("in", 29, "39500000"), debit("out", 30, "39500000"), credit("refund", 40, "39400000")}}
	// A $40 withdrawal the pool covered with $30, the other $10 drawn from
	// the account's own balance.
	partial := &RheaOp{ID: "p", Kind: db.RheaOpWithdraw, MCA: "mca", TokenID: "usdc", State: db.RheaStateWithdrawnFromAccount,
		GrossInternal: "40" + e18, Relayer: signed, PoolFlowsKnown: true, DrawnFromAccount: "10000000",
		PoolFlows: []db.RheaPoolFlow{poolFlow("prel", 29, false, "30"+e18)},
		Ledger:    []db.RheaLedgerEvent{credit("pin", 29, "30000000"), debit("pout", 30, "40000000")}}
	// A $25 sweep out at block 30, refunded into the account at 40.
	sweep := &RheaOp{ID: "s", Kind: db.RheaOpSweep, MCA: "mca", TokenID: "usdc", State: db.RheaStateStranded,
		Amount: "25000000", Relayer: signed, Leg: &db.RheaLeg{},
		Ledger: []db.RheaLedgerEvent{debit("sout", 30, "25000000"), credit("srefund", 40, "25000000")}}
	for _, tt := range []struct {
		name        string
		op          *RheaOp
		height      uint64
		lent, plain string
	}{
		{"withdrawal before the release", wd, 28, "40" + e18, "0"},
		{"withdrawal between release and transfer", wd, 29, "0", "39500000"},
		{"withdrawal after the transfer, before the refund", wd, 35, "0", "0"},
		{"withdrawal after the refund", wd, 40, "0", "0"},
		{"partial cover before the release", partial, 28, "30" + e18, "10000000"},
		{"partial cover between release and transfer", partial, 29, "0", "40000000"},
		{"partial cover after", partial, 30, "0", "0"},
		{"sweep before", sweep, 25, "0", "25000000"},
		{"sweep after the transfer, before the refund", sweep, 35, "0", "0"},
	} {
		lent, plain := lendingSideSubtractions([]*RheaOp{tt.op}, "mca", "usdc", readingAt(tt.height, "0", "0", "1", "1"))
		if lent.String() != tt.lent || plain.String() != tt.plain {
			t.Errorf("%s: lent %s, plain %s; want %s, %s", tt.name, lent, plain, tt.lent, tt.plain)
		}
	}
}

// TestRheaSummaryRefundAfterRelease checks the value shown from an
// unsettled reading taken between a withdrawal's transfer out and a refund
// paid back into the account: the withdrawal is in the reading already, and
// nothing is taken off again.
func TestRheaSummaryRefundAfterRelease(t *testing.T) {
	r := newRheaTestRig(t)
	r.eng.tickerRates = func() map[string]float64 {
		rates := make(map[string]float64)
		for _, m := range rhea.Mainnet.Markets {
			rates[m.FiatTicker] = 1
		}
		return rates
	}
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	id := r.ids[0]
	if err := r.db.StoreRheaAccount(&db.RheaAccount{AccountManager: am, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), MCA: "mca"}); err != nil {
		t.Fatal(err)
	}
	point := func(height uint64, bal, plain string) *db.RheaReadingPoint {
		pt := readingAt(height, bal, "100", "1", "1")
		pt.Plain, pt.Time, pt.ReadAt = plain, r.now, r.now
		return pt
	}
	const e18 = "000000000000000000"
	settled := point(20, "100"+e18, "0")
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token,
		Last: point(35, "60"+e18, "0"), LastSettled: settled,
		Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 20, StartTime: r.now, StartBalance: settled.Balance,
			StartShares: settled.Shares, Reason: db.RheaPeriodFound}}}); err != nil {
		t.Fatal(err)
	}
	flow := func(key string, height uint64, internal string) db.RheaPoolFlow {
		f := poolFlow(key, height, false, internal)
		f.Token = token
		return f
	}
	wd := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, Identity: string(id.Identity), MCA: "mca", TokenID: token,
		State: db.RheaStateStranded, GrossInternal: "40" + e18, Relayer: &db.RheaRelayerLeg{Nonce: 1}, PoolFlowsKnown: true,
		PoolFlows: []db.RheaPoolFlow{flow("rel", 29, "40"+e18)},
		Ledger:    []db.RheaLedgerEvent{credit("in", 29, "40000000"), debit("out", 30, "40000000"), credit("refund", 40, "39500000")},
		CreatedAt: r.now}
	if err := r.db.StoreRheaOp(wd); err != nil {
		t.Fatal(err)
	}
	snap, err := r.db.RheaSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, ms := range r.eng.summary(snap, nil).Markets {
		if ms.TokenID != token {
			continue
		}
		if ms.Lent.Amount != "60000000" || ms.Value.Amount != "60000000" || ms.Value.Time == nil || ms.Value.Time.IsZero() {
			t.Fatalf("lent %+v, value %+v; want 60000000 as of block 35", ms.Lent, ms.Value)
		}
		return
	}
	t.Fatalf("no %s market", token)
}

// TestRheaSummaryReleaseDebitHeight checks a withdrawal whose release
// lowered the lent balance at withdraw_started, before withdraw_succeeded:
// a reading at or after the start holds the debit, and nothing is taken off
// again. A release recorded without its start height can't place a reading
// taken before its success, which is then not shown: the last settled
// reading is, with the movements above it, or the figure is unknown.
func TestRheaSummaryReleaseDebitHeight(t *testing.T) {
	r := newRheaTestRig(t)
	r.eng.tickerRates = func() map[string]float64 {
		rates := make(map[string]float64)
		for _, m := range rhea.Mainnet.Markets {
			rates[m.FiatTicker] = 1
		}
		return rates
	}
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	id := r.ids[0]
	if err := r.db.StoreRheaAccount(&db.RheaAccount{AccountManager: am, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), MCA: "mca"}); err != nil {
		t.Fatal(err)
	}
	const e18 = "000000000000000000"
	point := func(height uint64, bal, plain string) *db.RheaReadingPoint {
		pt := readingAt(height, bal, "100", "1", "1")
		pt.Plain, pt.Time, pt.ReadAt = plain, r.now, r.now
		return pt
	}
	settled := point(20, "100"+e18, "0")
	store := func(last, lastSettled *db.RheaReadingPoint) {
		t.Helper()
		rec := &db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: last, LastSettled: lastSettled}
		if lastSettled != nil {
			rec.Periods = []*db.RheaPeriod{{ID: "p", StartHeight: lastSettled.Height, StartTime: r.now,
				StartBalance: lastSettled.Balance, StartShares: lastSettled.Shares, Reason: db.RheaPeriodFound}}
		}
		if err := r.db.StoreRheaReading(rec); err != nil {
			t.Fatal(err)
		}
	}
	// A $40 withdrawal with a $0.50 fee: both releases start at block 28
	// and succeed at 30; $39.50 is paid into the account at 29 and sent on
	// at 31.
	flow := func(key string, internal string, start uint64) db.RheaPoolFlow {
		f := poolFlow(key, 30, false, internal)
		f.Token, f.DebitHeight = token, start
		return f
	}
	op := func(start uint64) *RheaOp {
		return &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, Identity: string(id.Identity), MCA: "mca", TokenID: token,
			State: db.RheaStateWithdrawn, GrossInternal: "40" + e18, Relayer: &db.RheaRelayerLeg{Nonce: 1}, PoolFlowsKnown: true,
			PoolFlows: []db.RheaPoolFlow{flow("rel", "39500000000000000000", start), flow("fee", "500000000000000000", start)},
			Ledger:    []db.RheaLedgerEvent{credit("in", 29, "39500000"), debit("out", 31, "39500000")},
			CreatedAt: r.now}
	}
	summary := func() (*RheaSummary, *RheaMarketSummary) {
		t.Helper()
		snap, err := r.db.RheaSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		s := r.eng.summary(snap, nil)
		for _, ms := range s.Markets {
			if ms.TokenID == token {
				return s, ms
			}
		}
		t.Fatalf("no %s market", token)
		return nil, nil
	}
	if err := r.db.StoreRheaOp(op(28)); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		last  *db.RheaReadingPoint
		plain string
	}{
		{"on the start block", point(28, "60"+e18, "0"), "0"},
		{"between the transfer and the callback", point(29, "60"+e18, "39500000"), "0"},
		{"after delivery", point(35, "60"+e18, "0"), "0"},
	} {
		store(tt.last, settled)
		_, ms := summary()
		if ms.Lent.Amount != "60000000" || ms.Value.Amount != "60000000" || ms.Unlent.Amount != tt.plain {
			t.Errorf("%s: lent %+v, unlent %+v, value %+v; want 60000000", tt.name, ms.Lent, ms.Unlent, ms.Value)
		}
	}

	// A record from before start heights were kept.
	if err := r.db.StoreRheaOp(op(0)); err != nil {
		t.Fatal(err)
	}
	// A reading that may lie between the start and the success isn't
	// shown: the settled one before the exec is, less the release.
	store(point(28, "60"+e18, "0"), settled)
	if _, ms := summary(); ms.Lent.Amount != "60000000" || ms.Value.Amount != "60000000" || ms.Value.Time == nil {
		t.Fatalf("old record, settled before: lent %+v, value %+v", ms.Lent, ms.Value)
	}
	// One at or above the success is shown as read.
	store(point(35, "60"+e18, "0"), settled)
	if _, ms := summary(); ms.Lent.Amount != "60000000" || ms.Value.Amount != "60000000" {
		t.Fatalf("old record, read after: lent %+v, value %+v", ms.Lent, ms.Value)
	}
	// With no settled reading, the figure is unknown and the total partial.
	store(point(28, "60"+e18, "0"), nil)
	s, ms := summary()
	var why []string
	for _, w := range s.Incomplete {
		if strings.Contains(w, ms.Symbol) {
			why = append(why, w)
		}
	}
	if ms.Value.Status != RheaAmountUnknown || len(why) != 1 || why[0] != "the "+ms.Symbol+" lending market has no settled reading covering a withdrawal" {
		t.Fatalf("old record, nothing settled: value %+v, incomplete %v", ms.Value, s.Incomplete)
	}
}

// TestRheaSummaryEndedBeforeEndedAt covers a withdrawal recorded by a build
// that kept neither its pool flows nor when it ended: it ended before any
// reading this build takes, so none is lowered by it.
func TestRheaSummaryEndedBeforeEndedAt(t *testing.T) {
	r := newRheaTestRig(t)
	r.eng.tickerRates = func() map[string]float64 {
		rates := make(map[string]float64)
		for _, m := range rhea.Mainnet.Markets {
			rates[m.FiatTicker] = 1
		}
		return rates
	}
	am, token := rhea.Mainnet.AccountManager, rhea.Mainnet.Markets[0].TokenID
	id := r.ids[0]
	if err := r.db.StoreRheaAccount(&db.RheaAccount{AccountManager: am, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), MCA: "mca"}); err != nil {
		t.Fatal(err)
	}
	const e18 = "000000000000000000"
	pt := readingAt(50, "100"+e18, "100", "1", "1")
	pt.Time, pt.ReadAt, pt.FetchStart = r.now, r.now, r.now
	if err := r.db.StoreRheaReading(&db.RheaReading{AccountManager: am, MCA: "mca", Token: token, Last: pt, LastSettled: pt,
		Periods: []*db.RheaPeriod{{ID: "p", StartHeight: 50, StartTime: r.now, StartBalance: pt.Balance, StartShares: pt.Shares,
			Reason: db.RheaPeriodFound}}}); err != nil {
		t.Fatal(err)
	}
	lent := func() string {
		t.Helper()
		snap, err := r.db.RheaSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		for _, ms := range r.eng.summary(snap, nil).Markets {
			if ms.TokenID == token {
				return ms.Lent.Amount
			}
		}
		t.Fatalf("no %s market", token)
		return ""
	}
	// A $40 withdrawal that ended before this build: no pool flows and no
	// EndedAt.
	op := &RheaOp{ID: "w", Kind: db.RheaOpWithdraw, Identity: string(id.Identity), MCA: "mca", TokenID: token,
		State: db.RheaStateWithdrawn, GrossInternal: "40" + e18, Relayer: &db.RheaRelayerLeg{Nonce: 1}, CreatedAt: r.now.Add(-time.Hour)}
	if err := r.db.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
	if got := lent(); got != "100000000" {
		t.Fatalf("lent %s with an old ended withdrawal, want 100000000", got)
	}
	// One that ended after the reading's fetch began is still taken off.
	after := r.now.Add(time.Second)
	op.EndedAt = &after
	if err := r.db.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
	if got := lent(); got != "60000000" {
		t.Fatalf("lent %s with a withdrawal ended after the reading, want 60000000", got)
	}
}
