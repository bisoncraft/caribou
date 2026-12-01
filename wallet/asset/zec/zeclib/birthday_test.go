// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package zeclib

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/zec/zeclib/walletrpc"
)

func TestHeightForTime(t *testing.T) {
	// The fake chain's block at height h has the time 1,700,000,000 + h.
	e := newEnv(t, fakeKind, 1_000, nil)
	margin := MinBirthdayMargin
	at := func(secs int64) time.Time { return time.Unix(secs, 0).Add(margin) }
	tests := []struct {
		name   string
		t      time.Time
		margin time.Duration
		want   uint32
	}{
		{"a block's own time", at(1_700_000_500), margin, 500},
		{"between blocks", at(1_700_000_500).Add(500 * time.Millisecond), margin, 500},
		{"a longer margin", at(1_700_000_500), margin + 100*time.Second, 400},
		{"after the tip", at(1_800_000_000), margin, 1_000},
		{"before every block", at(1_600_000_000), margin, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := e.srv.callCount("GetBlock")
			got, err := e.w.HeightForTime(context.Background(), tt.t, tt.margin)
			if err != nil {
				t.Fatalf("HeightForTime: %v", err)
			}
			if got != tt.want {
				t.Errorf("height %d, want %d", got, tt.want)
			}
			if n := e.srv.callCount("GetBlock") - before; n > 6 {
				t.Errorf("%d blocks fetched", n)
			}
		})
	}
	for _, m := range []time.Duration{-time.Hour, 0, MinBirthdayMargin - time.Second} {
		if _, err := e.w.HeightForTime(context.Background(), at(1_700_000_500), m); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("a margin of %s: %v", m, err)
		}
	}
}

// Block times that are not evenly spaced still lead to the right height,
// with bisection where interpolation makes little progress.
func TestHeightForTimeWithUnevenBlockTimes(t *testing.T) {
	e := newEnv(t, fakeKind, 4_000, nil)
	// The first 3,000 blocks come a second apart, the rest an hour apart.
	e.srv.set(func(s *fakeLwd) {
		for h := 3_001; h < len(s.blocks); h++ {
			s.blocks[h].Time = s.blocks[3_000].Time + uint32(h-3_000)*3_600
		}
	})
	want := uint32(1_234)
	got, err := e.w.HeightForTime(context.Background(), time.Unix(1_700_000_000+int64(want), 0).Add(MinBirthdayMargin), MinBirthdayMargin)
	if err != nil || got != want {
		t.Fatalf("height %d, %v; want %d", got, err, want)
	}
	if n := e.srv.callCount("GetBlock"); n > 40 {
		t.Errorf("%d blocks fetched", n)
	}
	got, err = e.w.HeightForTime(context.Background(), time.Unix(int64(e.srv.blocks[3_500].Time)+10, 0).Add(MinBirthdayMargin), MinBirthdayMargin)
	if err != nil || got != 3_500 {
		t.Fatalf("height %d, %v; want 3500", got, err)
	}
}

// setBlockTimes gives the fake chain's blocks from height from on the
// given times.
func setBlockTimes(e *env, from int, times []uint32) {
	e.srv.set(func(s *fakeLwd) {
		for i, bt := range times {
			s.blocks[from+i].Time = bt
		}
	})
}

// On block times out of height order the search returns a height whose time
// is at most the target, or the floor, so that with the minimum margin no
// block below it is at or after the caller's time.
func TestHeightForTimeOnBlockTimesOutOfOrder(t *testing.T) {
	ctx := context.Background()
	t.Run("examples", func(t *testing.T) {
		for _, tc := range []struct {
			times  []uint32
			target int64
			valid  []uint32
		}{
			{[]uint32{1000, 1500, 1200, 1700, 2000}, 1250, []uint32{100, 102}},
			{[]uint32{1000, 1600, 1400, 1600, 2000}, 1500, []uint32{100, 102}},
		} {
			e := newEnv(t, fakeKind, 104, nil)
			// The floor is 100, and the blocks below it are earlier.
			setBlockTimes(e, 0, make([]uint32, 100))
			setBlockTimes(e, 100, tc.times)
			got, err := heightForTime(ctx, dialFake(t, e.srv), 100, tc.target)
			if err != nil {
				t.Fatalf("heightForTime: %v", err)
			}
			if !slices.Contains(tc.valid, got) {
				t.Errorf("times %v, target %d: height %d, want one of %v", tc.times, tc.target, got, tc.valid)
			}
		}
	})

	t.Run("consensus times", func(t *testing.T) {
		const n = 3_000
		const maxAhead = 90 * 60
		e := newEnv(t, fakeKind, n-1, nil)
		src := dialFake(t, e.srv)
		rng := rand.New(rand.NewPCG(1, 2))
		for round := range 20 {
			// Times that obey consensus: each above the median of the
			// eleven before it and at most 90 minutes above that median,
			// about 75 seconds apart on average.
			times := make([]uint32, n)
			times[0] = 1_700_000_000
			for h := 1; h < n; h++ {
				window := slices.Clone(times[max(0, h-11):h])
				slices.Sort(window)
				median := window[len(window)/2]
				ideal := times[0] + uint32(h)*75
				lo, hi := median+1, median+maxAhead
				bt := ideal + uint32(rng.IntN(2*maxAhead)) - maxAhead
				times[h] = min(max(bt, lo), hi)
			}
			setBlockTimes(e, 0, times)
			for range 10 {
				target := int64(times[0]) + rng.Int64N(int64(times[n-1]-times[0]))
				got, err := heightForTime(ctx, src, 1, target)
				if err != nil {
					t.Fatal(err)
				}
				if got != 1 && int64(times[got]) > target {
					t.Fatalf("round %d, target %d: height %d has the time %d", round, target, got, times[got])
				}
				callerTime := target + int64(MinBirthdayMargin/time.Second)
				for h := 1; h < int(got); h++ {
					if int64(times[h]) >= callerTime {
						t.Fatalf("round %d, target %d: block %d below the result %d has the time %d, at or after %d",
							round, target, h, got, times[h], callerTime)
					}
				}
			}
		}
	})
}

// The servers are tried in turn, and one on another consensus branch is
// passed over, as by CreateAccount.
func TestHeightForTimeChecksItsServer(t *testing.T) {
	e, servers := serverEnv(t, 150, 2)
	servers[0].set(func(s *fakeLwd) { s.branch = otherBranch })
	got, err := e.w.HeightForTime(context.Background(), time.Unix(1_700_000_120, 0).Add(MinBirthdayMargin), MinBirthdayMargin)
	if err != nil || got != 120 {
		t.Fatalf("height %d, %v; want 120", got, err)
	}
	onlyInfo(t, "the server on another branch", servers[0])

	e, servers = serverEnv(t, 150, 1)
	servers[0].set(func(s *fakeLwd) { s.branch = otherBranch })
	if _, err := e.w.HeightForTime(context.Background(), time.Now(), MinBirthdayMargin); !errors.Is(err, ErrConsensusBranch) {
		t.Errorf("one server on another branch: %v", err)
	}
}

// A chain whose tip is below the floor gives the floor.
func TestHeightForTimeBelowTheFloor(t *testing.T) {
	e := newEnv(t, fakeKind, 50, nil)
	got, err := heightForTime(context.Background(), dialFake(t, e.srv), 80, 1_700_000_010)
	if err != nil || got != 80 {
		t.Fatalf("height %d, %v; want 80", got, err)
	}
}

// fixtureAnchors is a fixed mainnet table for the tests of the cap and of
// checkAnchors, kept apart from the compiled table so that appending to that
// breaks no test: the activations of NU6.3 and NU7 as compiled, the first
// interval anchor at exactly its expected time, and the activation of a
// later upgrade 3,500 blocks and a day after it, which is 44 blocks more
// than the day's expected 3,456.
var fixtureAnchors = []birthdayAnchor{
	{height: 3_428_143, time: 1_785_247_643, spacing: 75, upgrade: "NU6.3"},
	{height: 3_543_405, time: 1_793_932_442, spacing: 25, upgrade: "NU7"},
	{height: 3_858_405, time: 1_793_932_442 + 315_000*25, spacing: 25},
	{height: 3_861_905, time: 1_793_932_442 + 315_000*25 + 86_400, spacing: 25, upgrade: "later"},
}

// The cap is the last anchor at or before the target, plus the blocks
// expected from it to the target less the skew, less the allowance.
func TestBirthdayCap(t *testing.T) {
	skew := int64(capSkew / time.Second)
	anchors := fixtureAnchors[:2]
	nu63, nu7 := anchors[0], anchors[1]
	tests := []struct {
		name   string
		target int64
		want   uint32
	}{
		{"before the first anchor", nu63.time - 1, nu63.height},
		{"the earliest time", math.MinInt64, nu63.height},
		{"the first anchor's time", nu63.time, nu63.height},
		{"within the skew", nu63.time + skew, nu63.height},
		{"one block's time past the skew", nu63.time + skew + 75, nu63.height},
		{"1,000 blocks past the skew", nu63.time + skew + 75*1_000, nu63.height + 970},
		{"1,001 blocks past the skew", nu63.time + skew + 75*1_001, nu63.height + 970},
		{"just before the second anchor", nu7.time - 1, 3_540_372},
		{"the second anchor's time", nu7.time, nu7.height},
		{"100,000 blocks past the second anchor", nu7.time + skew + 25*100_000, nu7.height + 97_000},
		{"the latest time", math.MaxInt64, nu7.height + math.MaxUint32 - (math.MaxUint32*capAllowancePercent+99)/100},
	}
	for _, tt := range tests {
		got, ok := birthdayCap(anchors, tt.target)
		if !ok || got != tt.want {
			t.Errorf("%s: %d %t, want %d", tt.name, got, ok, tt.want)
		}
	}
	if _, ok := birthdayCap(testNetwork.birthdayAnchors(), nu7.time); ok {
		t.Error("a regtest chain has a cap")
	}
}

// anchorPolicy is what checkAnchors holds a table to.
type anchorPolicy struct {
	// activation is the height of the first anchor, the activation of
	// NU6.3.
	activation uint32
	// mainnet has interval anchors, and its heights are checked against
	// the times between anchors.
	mainnet bool
	// intervalsFrom is the height of the anchor from which interval
	// anchors are required.
	intervalsFrom uint32
}

var (
	// The interval policy took effect at the activation of NU7. The span
	// from NU6.3 to NU7 predates it and has no interval anchor.
	mainnetAnchorPolicy = anchorPolicy{activation: mainnetIronwoodActivation, mainnet: true, intervalsFrom: 3_543_405}
	testnetAnchorPolicy = anchorPolicy{activation: testnetIronwoodActivation}
	fixtureAnchorPolicy = anchorPolicy{activation: 3_428_143, mainnet: true, intervalsFrom: 3_543_405}
)

// fastAllowance returns how many blocks the count from one mainnet anchor to
// the next may run above the count expected in the time between them, for
// expected blocks at the spacing. More blocks than that make the later
// anchor too high for its time, the unsafe direction. The allowance is set
// under a model and catches a gross error, such as a mistyped time; it proves
// nothing, and the time itself is checked by TestBirthdayAnchorTimes. Its
// three terms:
//
//   - Chance: 4 standard deviations of the count of a Poisson process, the
//     square root of the expected count. That is 2,245 blocks over a full
//     interval of 315,000, and 236 over the 3,456 of a day.
//   - Drift: 0.1%. Zcash retargets every block from an average of the 17
//     before it, so a lasting fast drift needs a hashrate that keeps
//     growing, and comes to about that growth over the adjustment's time
//     constant of under a hundred blocks: some 0.03% for a hashrate that
//     triples within an interval. The drift measured so far was slow, 0.5%
//     before NU7 and 0.04% after, which says nothing about the drift to
//     come.
//   - Block times: capSkew in blocks of the spacing. An anchor's time can
//     be up to 90 minutes ahead of the median before it, which makes the
//     time from it to the next anchor short, and a short span is
//     dominated by this term.
//
// For a full interval at the 25-second spacing the allowance is 2,848
// blocks, and an anchor time 19 hours 41 minutes or more too early is
// rejected. An error smaller than that passes and is left to the live test.
func fastAllowance(expected, spacing int64) int64 {
	return int64(math.Ceil(4*math.Sqrt(float64(expected)))) + expected/1000 + int64(capSkew/time.Second)/spacing
}

// checkAnchors returns what is wrong with an anchor table under the policy:
//
//   - heights and times that do not ascend, or a time or spacing that is not
//     positive;
//   - a first anchor that is not the activation of NU6.3;
//   - on mainnet, an anchor that is neither an activation nor exactly
//     anchorInterval above the anchor before it with the same spacing, and
//     from intervalsFrom on, an activation above an interval anchor that was
//     due before it (an activation that falls on the interval is the one
//     entry);
//   - on testnet, an anchor that is not an activation;
//   - an anchor below the cap from the anchor before it, at its time;
//   - on mainnet, an anchor above the count expected from the anchor before
//     it by more than fastAllowance. Testnet's minimum-difficulty blocks
//     come about three times faster than its target spacing, so its heights
//     cannot be checked that way.
//
// Whether an upgrade activates where an anchor says is checked by
// TestBirthdayAnchorActivations. The spacing after an activation is checked
// against the consensus parameters by the release checklist.
func checkAnchors(anchors []birthdayAnchor, policy anchorPolicy) []error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(anchors) == 0 {
		fail("no anchors")
		return errs
	}
	if a := anchors[0]; a.height != policy.activation || a.upgrade != "NU6.3" {
		fail("the first anchor is %q at %d, not NU6.3 at %d", a.upgrade, a.height, policy.activation)
	}
	for i, a := range anchors {
		if a.time <= 0 || a.spacing <= 0 {
			fail("anchor %d at %d has the time %d and the spacing %d", i, a.height, a.time, a.spacing)
		}
	}
	if len(errs) > 0 {
		return errs
	}
	for i := 1; i < len(anchors); i++ {
		a, prev := anchors[i], anchors[i-1]
		if a.height <= prev.height || a.time <= prev.time {
			fail("anchor %d at %d, time %d, does not follow anchor %d at %d, time %d",
				i, a.height, a.time, i-1, prev.height, prev.time)
			continue
		}
		interval := anchorIntervalBlocks(prev.spacing)
		switch {
		case !policy.mainnet:
			if a.upgrade == "" {
				fail("anchor %d at %d is not an activation", i, a.height)
			}
		case a.upgrade != "":
			if prev.height >= policy.intervalsFrom && a.height-prev.height > interval {
				fail("an interval anchor was due at %d, before the activation of %s at %d",
					prev.height+interval, a.upgrade, a.height)
			}
		case a.height != prev.height+interval || a.spacing != prev.spacing:
			fail("anchor %d at %d with the spacing %d is neither an activation nor %d blocks above anchor %d with its spacing of %d",
				i, a.height, a.spacing, interval, i-1, prev.spacing)
		}
		if limit, _ := birthdayCap(anchors[:i], a.time); limit > a.height {
			fail("the cap %d at the time of anchor %d is above its height %d", limit, i, a.height)
		}
		if !policy.mainnet {
			continue
		}
		expected := (a.time - prev.time) / prev.spacing
		if blocks := int64(a.height - prev.height); blocks > expected+fastAllowance(expected, prev.spacing) {
			fail("anchor %d at %d is %d blocks above anchor %d, more than the %d expected in the time between them allow",
				i, a.height, blocks, i-1, expected)
		}
	}
	return errs
}

// The compiled tables follow the maintenance policy, and each anchor is
// consistent with the one before it.
func TestBirthdayAnchorTables(t *testing.T) {
	if anchorInterval%(25*time.Second) != 0 || anchorIntervalBlocks(25) != 315_000 {
		t.Errorf("the interval is %d blocks at 25 seconds", anchorIntervalBlocks(25))
	}
	for _, err := range checkAnchors(mainnetAnchors, mainnetAnchorPolicy) {
		t.Errorf("mainnet: %v", err)
	}
	for _, err := range checkAnchors(testnetAnchors, testnetAnchorPolicy) {
		t.Errorf("testnet: %v", err)
	}
}

// spacingChange returns the first three fixture anchors followed by an
// activation that changes the spacing to spacing, 3,500 blocks and a day
// after the interval anchor, and the interval anchor after it, interval
// blocks higher at exactly its expected time.
func spacingChange(spacing int64, interval uint32) []birthdayAnchor {
	a := slices.Clone(fixtureAnchors[:3])
	activation := birthdayAnchor{height: a[2].height + 3_500, time: a[2].time + 86_400, spacing: spacing, upgrade: "later"}
	next := birthdayAnchor{height: activation.height + interval, time: activation.time + int64(interval)*spacing, spacing: spacing}
	return append(a, activation, next)
}

// Well-formed tables pass checkAnchors, and a mistyped or misplaced entry
// fails it.
func TestBirthdayAnchorTablesCatchMistypedEntries(t *testing.T) {
	const day = 86_400
	nu7 := fixtureAnchors[1]
	for name, table := range map[string][]birthdayAnchor{
		"the fixture": fixtureAnchors,
		"an activation on the interval": {fixtureAnchors[0], nu7,
			{height: nu7.height + 315_000, time: nu7.time + 315_000*25, spacing: 25, upgrade: "later"}},
		// An activation that changes the spacing sets the interval in
		// blocks of the new spacing for the anchor after it.
		"a slower spacing": spacingChange(75, 105_000),
		"a faster spacing": spacingChange(15, 525_000),
		"an interval anchor's time 19 hours early": func() []birthdayAnchor {
			a := slices.Clone(fixtureAnchors[:3])
			a[2].time -= 19 * 3_600
			return a
		}(),
	} {
		if errs := checkAnchors(table, fixtureAnchorPolicy); len(errs) > 0 {
			t.Errorf("%s: %v", name, errs)
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func([]birthdayAnchor) []birthdayAnchor
		want   string
	}{
		{"an interval anchor a block high", func(a []birthdayAnchor) []birthdayAnchor { a[2].height++; return a }, "neither"},
		{"an interval anchor a block low", func(a []birthdayAnchor) []birthdayAnchor { a[2].height--; return a }, "neither"},
		{"an interval anchor with another spacing", func(a []birthdayAnchor) []birthdayAnchor { a[2].spacing = 75; return a }, "neither"},
		{"an interval anchor's time 20 hours early", func(a []birthdayAnchor) []birthdayAnchor { a[2].time -= 20 * 3_600; return a[:3] }, "expected"},
		{"an interval anchor's time a month late", func(a []birthdayAnchor) []birthdayAnchor { a[2].time += 30 * day; return a }, "the cap"},
		{"an activation's time two days early", func(a []birthdayAnchor) []birthdayAnchor { a[1].time -= 2 * day; return a }, "expected"},
		{"an activation's time a month late", func(a []birthdayAnchor) []birthdayAnchor { a[1].time += 30 * day; return a }, "the cap"},
		{"a short span's time 4 hours early", func(a []birthdayAnchor) []birthdayAnchor { a[3].time -= 4 * 3_600; return a }, "expected"},
		{"an activation's height with a digit dropped", func(a []birthdayAnchor) []birthdayAnchor { a[1].height = 354_340; return a }, "does not follow"},
		{"an activation's height with a digit added", func(a []birthdayAnchor) []birthdayAnchor { a[1].height = 35_434_050; return a }, "expected"},
		{"a time with a digit dropped", func(a []birthdayAnchor) []birthdayAnchor { a[1].time = 179_393_244; return a }, "does not follow"},
		{"the anchors out of order", func(a []birthdayAnchor) []birthdayAnchor { a[1], a[2] = a[2], a[1]; return a }, "does not follow"},
		{"an activation past a due interval anchor", func(a []birthdayAnchor) []birthdayAnchor {
			return []birthdayAnchor{a[0], a[1], {height: nu7.height + 315_001, time: nu7.time + 315_001*25, spacing: 25, upgrade: "later"}}
		}, "was due at 3858405"},
		{"the old spacing's interval after a spacing change", func([]birthdayAnchor) []birthdayAnchor { return spacingChange(75, 315_000) }, "neither"},
		{"no first activation", func(a []birthdayAnchor) []birthdayAnchor { a[0].upgrade = ""; return a }, "not NU6.3"},
		{"no spacing", func(a []birthdayAnchor) []birthdayAnchor { a[1].spacing = 0; return a }, "the spacing 0"},
	} {
		errs := checkAnchors(tc.mutate(slices.Clone(fixtureAnchors)), fixtureAnchorPolicy)
		if !slices.ContainsFunc(errs, func(err error) bool { return strings.Contains(err.Error(), tc.want) }) {
			t.Errorf("%s: %v, want an error with %q", tc.name, errs, tc.want)
		}
	}
	testnet := []birthdayAnchor{
		{height: 4_134_000, time: 1_783_188_510, spacing: 75, upgrade: "NU6.3"},
		{height: 4_465_026, time: 1_791_138_105, spacing: 25, upgrade: "NU7"},
		{height: 4_900_000, time: 1_791_138_105 + 100*day, spacing: 25},
	}
	policy := anchorPolicy{activation: 4_134_000}
	if errs := checkAnchors(testnet[:2], policy); len(errs) > 0 {
		t.Errorf("the testnet activations: %v", errs)
	}
	if errs := checkAnchors(testnet, policy); len(errs) != 1 || !strings.Contains(errs[0].Error(), "not an activation") {
		t.Errorf("an interval anchor on testnet: %v", errs)
	}
}

// A server that reports early block times cannot raise a birthday above the
// cap, through the tip or through the search. A lower answer is kept.
func TestHeightForTimeCapsALyingServer(t *testing.T) {
	e := newEnv(t, fakeKind, 1_000, nil)
	const base = 1_700_000_000
	skew := int64(capSkew / time.Second)
	e.w.anchors = []birthdayAnchor{{height: 100, time: base, spacing: 75}}
	// The seed's time, less the margin, is 400 blocks of 75 seconds past
	// the skew: the cap is 100 + 400 - 12.
	seedTime := time.Unix(base+skew+75*400, 0).Add(MinBirthdayMargin)
	const limit = 488

	// Every block is reported a second after the base: the tip's time is
	// before the target, and the tip would be the answer.
	e.srv.set(func(s *fakeLwd) {
		for _, b := range s.blocks {
			b.Time = base + 1
		}
	})
	got, err := e.w.HeightForTime(context.Background(), seedTime, MinBirthdayMargin)
	if err != nil || got != limit {
		t.Fatalf("early times through the tip: %d, %v; want %d", got, err, limit)
	}

	// Times that put the target at block 900 lead the search there.
	e.srv.set(func(s *fakeLwd) {
		target := uint32(seedTime.Add(-MinBirthdayMargin).Unix())
		for h, b := range s.blocks {
			b.Time = target - 900 + uint32(h)
		}
	})
	got, err = e.w.HeightForTime(context.Background(), seedTime, MinBirthdayMargin)
	if err != nil || got != limit {
		t.Fatalf("early times through the search: %d, %v; want %d", got, err, limit)
	}

	// Times that put the target at block 300 are below the cap and kept.
	e.srv.set(func(s *fakeLwd) {
		target := uint32(seedTime.Add(-MinBirthdayMargin).Unix())
		for h, b := range s.blocks {
			b.Time = target - 300 + uint32(h)
		}
	})
	got, err = e.w.HeightForTime(context.Background(), seedTime, MinBirthdayMargin)
	if err != nil || got != 300 {
		t.Fatalf("an answer below the cap: %d, %v; want 300", got, err)
	}
}

// A block reported for a height other than the one asked for is a failure of
// the server.
func TestHeightForTimeChecksTheBlockHeight(t *testing.T) {
	e := newEnv(t, fakeKind, 1_000, nil)
	e.srv.set(func(s *fakeLwd) {
		s.blocks[1] = &walletrpc.CompactBlock{Height: 2, Time: s.blocks[1].Time}
	})
	_, err := e.w.HeightForTime(context.Background(), time.Unix(1_700_000_500, 0).Add(MinBirthdayMargin), MinBirthdayMargin)
	if !errors.Is(err, ErrServerFailure) || !countsAgainstServer(err) {
		t.Fatalf("a block of another height: %v", err)
	}
}
