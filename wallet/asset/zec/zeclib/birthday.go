// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package zeclib

import (
	"context"
	"fmt"
	"math"
	"time"
)

// MinBirthdayMargin is the smallest margin HeightForTime accepts.
const MinBirthdayMargin = 2 * time.Hour

const (
	// capSkew is how much earlier than the target the cap on a birthday is
	// estimated for. It allows for block times, which can run up to 90
	// minutes ahead of the median of the blocks before them, and for chance
	// soon after an anchor, where a share of the blocks since the anchor is
	// only a few blocks. Within capSkew of an anchor the cap is the anchor
	// itself, which the chain cannot be below. Past that, taken with
	// capAllowancePercent and under a model of blocks arriving as a Poisson
	// process at the target spacing, the cap lies at least 5.7 standard
	// deviations below the expected height at the 25-second spacing, and at
	// least 3.3 at the 75-second spacing, less than 4 from about 1,000 to
	// 10,000 blocks after the anchor. The model is not the chain: a chain
	// slower than its target is covered only as far as capAllowancePercent,
	// and nothing here is a guarantee.
	capSkew = 2 * time.Hour
	// capAllowancePercent is the share of the blocks expected since an
	// anchor that the cap leaves out, for a chain that runs slower than its
	// target spacing. Measured on mainnet, the blocks between the
	// activations of NU6.3 and NU7 came 0.5% slower than the 75-second
	// target, and those after NU7 0.04% slower than the 25-second one.
	capAllowancePercent = 3
)

// birthdayAnchor is a block whose height and time are compiled in, with the
// target spacing of the blocks after it: the activation of a network
// upgrade, or a block a whole anchorInterval after the anchor before it.
type birthdayAnchor struct {
	height  uint32
	time    int64 // Unix seconds
	spacing int64 // seconds
	// upgrade is the network upgrade that activates at height, or empty
	// for an anchor at an interval.
	upgrade string
}

// anchorInterval is the time between mainnet anchors after the latest
// activation: 315,000 blocks at the 25-second spacing, about three months.
// The interval in blocks follows the spacing, so an upgrade that changes the
// spacing sets a new one. Zcash retargets every block, so there is no
// retarget period to align it to.
const anchorInterval = 7_875_000 * time.Second

// anchorIntervalBlocks is anchorInterval in blocks of the spacing.
func anchorIntervalBlocks(spacing int64) uint32 {
	return uint32(int64(anchorInterval/time.Second) / spacing)
}

// The anchor tables are kept up to date by the release checklist
// (docs/release-checklist.md). Mainnet has an anchor at the activation of
// every network upgrade, which a change of the target spacing requires
// anyway, and one every anchorInterval after the latest activation. An
// activation that falls on an interval is the one entry. The policy took
// effect at NU7, so the span from NU6.3 to NU7 has no interval anchor. The
// first interval anchor is due at height 3,858,405, around 2027-02-05.
// Testnet has the activations only.
//
// An anchor bounds the scan that the cap costs. The cap leaves out
// capAllowancePercent of the blocks since the last anchor, and capSkew, so
// the extra scan of a new wallet grows with the anchor's age: about 9,700
// blocks, under three days of the chain, a full interval after it. An anchor
// that is too high for its time is the failure the cap exists to prevent: a
// wallet made soon after it gets a birthday above its first funds, which it
// has no rescan to recover. A spacing that is too small raises the cap too
// fast in the same way. Each entry is therefore checked: against the one
// before it by TestBirthdayAnchorTables, which catches gross errors only;
// its activation against the library by TestBirthdayAnchorActivations; its
// block time against the public servers by TestBirthdayAnchorTimes; and the
// spacing after an activation against the consensus parameters by the
// release checklist.
var (
	// mainnetAnchors are the activations of NU6.3 (2026-07-28T14:07:23Z)
	// and NU7 (2026-11-06T02:34:02Z), in height order.
	mainnetAnchors = []birthdayAnchor{
		{height: mainnetIronwoodActivation, time: 1_785_247_643, spacing: 75, upgrade: "NU6.3"},
		{height: 3_543_405, time: 1_793_932_442, spacing: 25, upgrade: "NU7"},
	}
	// testnetAnchors are the activations of NU6.3 (2026-07-04T18:08:30Z)
	// and NU7 (2026-10-04T18:21:45Z). Testnet's minimum-difficulty blocks
	// come much faster than its target spacing (24 seconds on average
	// between the two, 22.6 after NU7), so the cap there lies far below
	// the real height and costs scanning only. The target spacing is used
	// anyway: a measured rate would make the cap unsafe if testnet slowed
	// down.
	testnetAnchors = []birthdayAnchor{
		{height: testnetIronwoodActivation, time: 1_783_188_510, spacing: 75, upgrade: "NU6.3"},
		{height: 4_465_026, time: 1_791_138_105, spacing: 25, upgrade: "NU7"},
	}
)

// birthdayAnchors returns the anchors of the network. A regtest chain has
// none.
func (n Network) birthdayAnchors() []birthdayAnchor {
	switch n.Type {
	case NetworkMainnet:
		return mainnetAnchors
	case NetworkTestnet:
		return testnetAnchors
	default:
		return nil
	}
}

// birthdayCap returns a height no birthday for target, in Unix seconds, is
// allowed above, worked out without a server: the height of the last anchor
// at or before target, plus the blocks expected from it to target less
// capSkew at the anchor's target spacing, less capAllowancePercent of them.
// It is never below that anchor, whose own time is at most target. Before
// the first anchor it is the first anchor's height, which no account begins
// below. ok is false for a network without anchors.
//
// The cap is an estimate under a stated risk assumption, not a proven bound:
// a chain that has run more than capAllowancePercent slower than its target
// since the anchor (beyond what capSkew absorbs) holds fewer blocks than the
// cap counts, and a lying server could then place a birthday in the gap.
// The only hard floor is the anchor itself. The table goes stale in the safe
// direction when blocks come faster than the spacing it states. An upgrade
// that slows them would make it unsafe, and such an upgrade changes the
// consensus branch, which checkConsensusBranch refuses until the library is
// updated, and with it this table.
func birthdayCap(anchors []birthdayAnchor, target int64) (height uint32, ok bool) {
	if len(anchors) == 0 {
		return 0, false
	}
	a := anchors[0]
	for _, next := range anchors[1:] {
		if next.time > target {
			break
		}
		a = next
	}
	// target is below a.time only before the first anchor. Otherwise the
	// difference cannot overflow, since anchor times are positive.
	if target < a.time {
		return a.height, true
	}
	elapsed := target - a.time - int64(capSkew/time.Second)
	if elapsed <= 0 {
		return a.height, true
	}
	blocks := min(uint64(elapsed/a.spacing), math.MaxUint32)
	blocks -= (blocks*capAllowancePercent + 99) / 100
	return uint32(min(uint64(a.height)+blocks, math.MaxUint32)), true
}

// HeightForTime returns a birthday height for a seed made at t: an
// approximation of the greatest height whose block time is at most t less
// margin, never below the activation of NU6.3, which is where every account
// begins, and never above the cap described below. A t at or after the time
// of the server's chain tip, less margin, gives the tip, or the cap if that
// is lower. A margin below MinBirthdayMargin fails with
// ErrInvalidArgument.
//
// Block times are not in height order, so no search of a few blocks can
// promise the greatest such height. What the result does promise is that no
// block below it has a time at or after t. The search returns a height whose
// own time is at most t less margin, or the activation. Consensus requires a
// block's time to be above the median of the times of the eleven blocks
// before it, and no more than 90 minutes above that median, and the median
// never decreases with height. A block can therefore be later than a block
// above it by less than 90 minutes, and with a margin above that, every
// block below the result is earlier than t.
//
// The margin also covers a device clock that was wrong when the seed was
// made. A birthday too late misses the funds before it, and the wallet has no
// rescan to recover them; a birthday too early costs only a longer scan.
// Whether a seed is new or restored is the caller's decision, not this
// function's.
//
// The result is never above a cap worked out from heights and times compiled
// in (see birthdayCap): the server's answer is taken only where it is lower.
// A server can make a birthday too late by reporting block times that are
// too early, which hides every fund before it; a birthday too early costs
// scanning. The cap therefore errs low: on mainnet it is usually the
// result, a few percent of the blocks since the last anchor earlier than
// needed. A regtest chain has no cap.
//
// The search asks a server for block times: an interpolation from the block
// times it has seen, with a bisection when that makes no progress. Typically
// about half a dozen blocks are fetched, and at most a few dozen. The servers
// are tried in turn as by CreateAccount, and each is first checked to follow
// the wallet's chain and consensus rules. On a regtest chain, whose block
// times start at its genesis time, a recent t gives the tip. The server
// learns roughly when the seed was made, which the tree state requested for
// the birthday tells it anyway.
func (w *Wallet) HeightForTime(ctx context.Context, t time.Time, margin time.Duration) (uint32, error) {
	if margin < MinBirthdayMargin {
		return 0, wrapf(ErrInvalidArgument, "the margin %s is below the minimum of %s", margin, MinBirthdayMargin)
	}
	if w.serversErr != nil {
		return 0, w.serversErr
	}
	target := t.Add(-margin).Unix()
	var err error
	for range w.servers.len() {
		server := w.servers.get()
		var height uint32
		height, err = w.heightForTimeAt(ctx, server, target)
		if err == nil || ctx.Err() != nil || !countsAgainstServer(err) {
			return height, err
		}
		if next := w.servers.rotate(server); next != server {
			w.log.Warnf("lightwalletd server %s failed, moving on to %s: %v", server.address, next.address, err)
		}
	}
	return 0, err
}

// heightForTimeAt is HeightForTime with the chain of one server.
func (w *Wallet) heightForTimeAt(ctx context.Context, server endpoint, target int64) (uint32, error) {
	src, err := w.dial(server)
	if err != nil {
		return 0, err
	}
	defer src.close()
	info, err := checkServerChain(ctx, src, w.cfg.Network)
	if err != nil {
		return 0, err
	}
	if err := checkConsensusBranch(info, w.be); err != nil {
		return 0, err
	}
	height, err := heightForTime(ctx, src, w.cfg.Network.ironwoodActivation(), target)
	if err != nil {
		return 0, err
	}
	if limit, ok := birthdayCap(w.anchors, target); ok && height > limit {
		w.log.Debugf("The birthday height %d from %s is above the cap of %d for the time; the cap is used.",
			height, server.address, limit)
		height = limit
	}
	return height, nil
}

// blockTime returns the time of the block at height, in Unix seconds. A
// reply for another height is a failure of the server.
func blockTime(ctx context.Context, src chainSource, height uint32) (int64, error) {
	b, err := src.block(ctx, height)
	if err != nil {
		return 0, err
	}
	if b.Height != uint64(height) {
		return 0, &serverError{fmt.Sprintf("GetBlock(%d)", height), fmt.Errorf("the reply is block %d", b.Height)}
	}
	return int64(b.Time), nil
}

// heightForTime returns a height in [floor, tip] whose block time is at most
// target, near the greatest such height, or floor if the time of floor is
// above target or the tip is not above floor.
func heightForTime(ctx context.Context, src chainSource, floor uint32, target int64) (uint32, error) {
	tip, err := latestHeight(ctx, src)
	if err != nil {
		return 0, err
	}
	if tip <= floor {
		return floor, nil
	}
	tipTime, err := blockTime(ctx, src, tip)
	if err != nil {
		return 0, err
	}
	if tipTime <= target {
		return tip, nil
	}
	floorTime, err := blockTime(ctx, src, floor)
	if err != nil {
		return 0, err
	}
	if floorTime > target {
		return floor, nil
	}
	// lo's time is at most target and hi's is above it, which every step
	// keeps. Block times are not in height order, so the result is a
	// height near where the times cross target, not always the greatest
	// one at or below it.
	lo, loTime, hi, hiTime := floor, floorTime, tip, tipTime
	interpolate := true
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		if interpolate && hiTime > loTime {
			guess := int64(lo) + (target-loTime)*int64(hi-lo)/(hiTime-loTime)
			mid = uint32(min(max(guess, int64(lo)+1), int64(hi)-1))
		}
		midTime, err := blockTime(ctx, src, mid)
		if err != nil {
			return 0, err
		}
		width := hi - lo
		if midTime <= target {
			lo, loTime = mid, midTime
		} else {
			hi, hiTime = mid, midTime
		}
		// An interpolation that took off less than a quarter of the range
		// gives way to bisection for the next step.
		interpolate = !interpolate || hi-lo < width-width/4
	}
	return lo, nil
}
