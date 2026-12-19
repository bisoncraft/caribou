// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// Readings and counting periods.
//
// A reading is one lending position (account manager, MCA, token) read at
// one final block. It is settled when no operation on the position is open,
// the nonce checkpoint equals the account's nonce, and the block is at or
// above every receipt the wallet has recorded for the account; a settled
// reading below the last settled one is discarded. Only settled readings
// enter the interest record. Every counting period starts at a reading, and
// the share check covers everything after it: there is no unchecked start
// at zero.
//
// Between two settled readings in one period, the change in the position's
// shares must be explained by the recorded pool flows between them, each
// flow converted at the lowest and highest of the two readings' share
// prices. Anything else (activity the wallet did not record, a foreign
// exec, collateral or debt) ends the period at the earlier reading and
// starts a new one at the later.

// opFlowsKnown reports whether every movement an operation made into or out
// of the pool is recorded: its flows were stored with the phase that ended
// them, or it is proven never to have reached the pool.
func opFlowsKnown(op *RheaOp) bool {
	if op.PoolFlowsKnown {
		return true
	}
	switch op.Kind {
	case db.RheaOpSupply:
		return supplyNeverFunded(op)
	case db.RheaOpSweep:
		// A sweep out moves only the account's own balance.
		return op.Leg != nil || op.State == db.RheaStateNotExecuted
	default:
		return op.State == db.RheaStateNotExecuted
	}
}

// supplyNeverFunded reports whether a supply is proven never to have reached
// the account: retired (no longer active), with no ledger event, in a
// terminal state that rests on evidence that the deposit was never
// delivered. An expired quote alone proves nothing, and a FAILED inferred
// from a timeout is still active until the engine retires it.
func supplyNeverFunded(op *RheaOp) bool {
	if op.Active() || len(op.Ledger) > 0 || !op.Terminal() || op.Dismissal != nil {
		return false
	}
	switch op.State {
	case IntentsStateDepositFailed:
		return true
	case intents.StatusRefunded, intents.StatusFailed:
		return op.ReportedEnd != nil || op.Leg == nil || !op.Leg.SawNearHashes
	}
	return false
}

// opOpen reports whether an operation may still change the pool without its
// flows being recorded. A supply is open while it is active and its flows
// are not known. A signed business is open until its exec is attributed,
// EXECUTED included; a withdrawal whose exec is attributed is not open,
// whatever its 1Click leg is doing. A dismissed operation is never open:
// every later update to it is refused, so its flows can't become known, and
// money of its that did reach the pool fails the share check and restarts
// the period.
func opOpen(op *RheaOp) bool {
	if op.Dismissal != nil {
		return false
	}
	if op.Kind == db.RheaOpSupply {
		return op.Active() && !opFlowsKnown(op)
	}
	if op.Relayer == nil {
		return false
	}
	switch op.State {
	case db.RheaStateSigned, db.RheaStateSubmitted, db.RheaStateSubmitUnknown,
		db.RheaStateNonceConsumedUnattributed, db.RheaStateExecuted:
		return true
	}
	return false
}

// opEndedAt is when an operation was recorded as ended: EndedAt, or the
// dismissal's time for a dismissal stored without it. Nil while unknown.
func opEndedAt(op *RheaOp) *time.Time {
	if op.EndedAt != nil {
		return op.EndedAt
	}
	if op.Dismissal != nil {
		at := op.Dismissal.At
		return &at
	}
	return nil
}

// opOnPosition reports whether an operation belongs to a lending position.
// A creation supply has no MCA until its delivery is attributed, so it is
// matched by identity.
func opOnPosition(op *RheaOp, mca, token string, ids map[string]bool) bool {
	if op.TokenID != token {
		return false
	}
	if op.MCA != "" {
		return op.MCA == mca
	}
	return ids[op.Identity]
}

// opOnAccount reports whether an operation belongs to an account, in any
// token.
func opOnAccount(op *RheaOp, mca string, ids map[string]bool) bool {
	if op.MCA != "" {
		return op.MCA == mca
	}
	return ids[op.Identity]
}

// recordedHeight is the highest block height of any receipt the wallet has
// recorded for an account: ledger events and pool flows of every operation.
func recordedHeight(ops []*RheaOp, mca string) uint64 {
	var h uint64
	for _, op := range ops {
		for _, ev := range op.Ledger {
			if ev.Account == mca && ev.Height > h {
				h = ev.Height
			}
		}
		for _, f := range op.PoolFlows {
			if f.Account == mca && f.Height > h {
				h = f.Height
			}
		}
	}
	return h
}

// positionFlows returns the distinct pool flows of a position, each once by
// key, with heights in (above, through].
func positionFlows(ops []*RheaOp, mca, token string, above, through uint64) []db.RheaPoolFlow {
	seen := make(map[string]bool)
	var out []db.RheaPoolFlow
	for _, op := range ops {
		for _, f := range op.PoolFlows {
			if f.Account != mca || f.Token != token || f.Height <= above || f.Height > through || seen[f.Key] {
				continue
			}
			seen[f.Key] = true
			out = append(out, f)
		}
	}
	return out
}

// flowTotals sums deposits and releases.
func flowTotals(flows []db.RheaPoolFlow) (deposits, releases *big.Int, err error) {
	deposits, releases = new(big.Int), new(big.Int)
	for _, f := range flows {
		v, ok := new(big.Int).SetString(f.Internal, 10)
		if !ok || v.Sign() < 0 {
			return nil, nil, fmt.Errorf("bad pool flow amount %q", f.Internal)
		}
		if f.Deposit {
			deposits.Add(deposits, v)
		} else {
			releases.Add(releases, v)
		}
	}
	return deposits, releases, nil
}

func parseInternal(s string) (*big.Int, error) {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return nil, fmt.Errorf("bad amount %q", s)
	}
	return v, nil
}

// periodInterest is the interest in a period of the position (mca, token)
// at a reading at or above its start: balance - start balance + releases -
// deposits over the flows above the start and at or below the reading.
func periodInterest(p *db.RheaPeriod, mca, token string, r *db.RheaReadingPoint, ops []*RheaOp) (*big.Int, error) {
	bal, err := parseInternal(r.Balance)
	if err != nil {
		return nil, err
	}
	start, err := parseInternal(p.StartBalance)
	if err != nil {
		return nil, err
	}
	deps, rels, err := flowTotals(positionFlows(ops, mca, token, p.StartHeight, r.Height))
	if err != nil {
		return nil, err
	}
	v := new(big.Int).Sub(bal, start)
	v.Add(v, rels)
	return v.Sub(v, deps), nil
}

// sharesMatch reports whether the change in a position's shares between two
// settled readings lies within what its recorded flows between them allow.
// Each flow is converted at the lowest (lo) and highest (hi) of the two
// readings' pool share prices, with exact integers:
//
//	deposit D:     floor(D / hi)  to  floor(D / lo)
//	withdrawal W: -ceil(W / lo)   to -ceil(W / hi)
func sharesMatch(prev, cur *db.RheaReadingPoint, flows []db.RheaPoolFlow) (bool, error) {
	ps, err := parseInternal(prev.Shares)
	if err != nil {
		return false, err
	}
	cs, err := parseInternal(cur.Shares)
	if err != nil {
		return false, err
	}
	delta := new(big.Int).Sub(cs, ps)
	if len(flows) == 0 {
		return delta.Sign() == 0, nil
	}
	type price struct{ bal, shares *big.Int }
	var prices []price
	for _, r := range []*db.RheaReadingPoint{prev, cur} {
		b, err := parseInternal(r.PoolBalance)
		if err != nil {
			return false, err
		}
		s, err := parseInternal(r.PoolShares)
		if err != nil {
			return false, err
		}
		if b.Sign() > 0 && s.Sign() > 0 {
			prices = append(prices, price{b, s})
		}
	}
	if len(prices) == 0 {
		return false, errors.New("no share price at either reading")
	}
	// lo and hi by balance/shares, compared as b1*s2 vs b2*s1.
	lo, hi := prices[0], prices[0]
	for _, p := range prices[1:] {
		if new(big.Int).Mul(p.bal, lo.shares).Cmp(new(big.Int).Mul(lo.bal, p.shares)) < 0 {
			lo = p
		}
		if new(big.Int).Mul(p.bal, hi.shares).Cmp(new(big.Int).Mul(hi.bal, p.shares)) > 0 {
			hi = p
		}
	}
	// v / price = v * shares / bal.
	floorDiv := func(v *big.Int, p price) *big.Int {
		return new(big.Int).Quo(new(big.Int).Mul(v, p.shares), p.bal)
	}
	ceilDiv := func(v *big.Int, p price) *big.Int {
		n := new(big.Int).Mul(v, p.shares)
		q, m := new(big.Int).QuoRem(n, p.bal, new(big.Int))
		if m.Sign() > 0 {
			q.Add(q, big.NewInt(1))
		}
		return q
	}
	min, max := new(big.Int), new(big.Int)
	for _, f := range flows {
		v, err := parseInternal(f.Internal)
		if err != nil {
			return false, err
		}
		if f.Deposit {
			min.Add(min, floorDiv(v, hi))
			max.Add(max, floorDiv(v, lo))
		} else {
			min.Sub(min, ceilDiv(v, lo))
			max.Sub(max, ceilDiv(v, hi))
		}
	}
	return delta.Cmp(min) >= 0 && delta.Cmp(max) <= 0, nil
}

// rheaPeriodID names a period by its position and start.
func rheaPeriodID(am, mca, token string, height uint64, reason string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%s/%d/%s", am, mca, token, height, reason)))
	return fmt.Sprintf("%x", h[:16])
}

// foreignNonce is one above the highest foreign exec nonce on record, or
// zero with none.
func foreignNonce(acct *db.RheaAccount) uint64 {
	var n uint64
	for _, f := range acct.ForeignExecs {
		if f.Nonce+1 > n {
			n = f.Nonce + 1
		}
	}
	return n
}

// readPositions reads the allowlisted positions of an account at a final
// block, or only the one in token when it is set. A market whose state
// can't be read is skipped and reported in failed; the account's positions
// and the contract mode are read once.
func (e *rheaEngine) readPositions(ctx context.Context, acct *db.RheaAccount, block RheaBlock, token string) (points map[string]*db.RheaReadingPoint, failed map[string]error, err error) {
	pos, _, err := e.reader.AccountPositions(ctx, acct.MCA, block.Hash)
	if err != nil {
		return nil, nil, err
	}
	if pos == nil {
		pos = &rhea.Positions{AccountID: acct.MCA, Positions: map[string]*rhea.Position{}}
	}
	unlisted := e.unlistedAssets(pos)
	mode, _, modeErr := e.reader.ContractMode(ctx, block.Hash)
	points, failed = make(map[string]*db.RheaReadingPoint), make(map[string]error)
	for _, m := range e.dep.Markets {
		if token != "" && m.TokenID != token {
			continue
		}
		a, _, err := e.reader.Asset(ctx, m.TokenID, block.Hash)
		if err != nil {
			failed[m.TokenID] = err
			continue
		}
		md, _, err := e.reader.FTMetadata(ctx, m.TokenID, block.Hash)
		if err != nil {
			failed[m.TokenID] = err
			continue
		}
		plain, _, err := e.reader.FTBalance(ctx, m.TokenID, acct.MCA, block.Hash)
		if err != nil {
			failed[m.TokenID] = err
			continue
		}
		points[m.TokenID] = &db.RheaReadingPoint{
			Height:        block.Height,
			Hash:          block.Hash,
			Time:          block.Time,
			Balance:       pos.SuppliedBalance(m.TokenID).String(),
			Shares:        pos.SuppliedShares(m.TokenID).String(),
			Collateral:    pos.CollateralBalance(m.TokenID).String(),
			Debt:          pos.BorrowedBalance(m.TokenID).String(),
			Plain:         plain.String(),
			PoolBalance:   a.Supplied.Balance.String(),
			PoolShares:    a.Supplied.Shares.String(),
			ExtraDecimals: a.Config.ExtraDecimals,
			Decimals:      md.Decimals,
			ForeignNonce:  foreignNonce(acct),
			Unlisted:      unlisted,
			FetchStart:    block.FetchStart,
			ReadAt:        e.now(),
		}
		// Deposits are open when the market allows them and the contract
		// is Running at the same block. Without a mode nothing is claimed.
		if modeErr == nil {
			e.noteMarketOpen(m, a.Config.CanDeposit && mode == rhea.ContractRunning, block)
		}
	}
	return points, failed, nil
}

// unlistedAssets lists the assets outside the market allowlist that an
// account supplies, holds as collateral or owes.
func (e *rheaEngine) unlistedAssets(pos *rhea.Positions) []string {
	listed := make(map[string]bool, len(e.dep.Markets))
	for _, m := range e.dep.Markets {
		listed[m.TokenID] = true
	}
	seen := make(map[string]bool)
	var out []string
	add := func(bals []*rhea.AssetBalance) {
		for _, b := range bals {
			if b == nil || listed[b.TokenID] || seen[b.TokenID] {
				continue
			}
			if (b.Balance != nil && b.Balance.Sign() > 0) || (b.Shares != nil && b.Shares.Sign() > 0) {
				seen[b.TokenID] = true
				out = append(out, b.TokenID)
			}
		}
	}
	add(pos.Supplied)
	for _, p := range pos.Positions {
		if p != nil {
			add(p.Collateral)
			add(p.Borrowed)
		}
	}
	sort.Strings(out)
	return out
}

// noteMarketOpen tracks whether each market accepts deposits across
// readings, and notifies when one that did not accepts them again. A block
// that isn't recent, or is below the last one used for the market, is
// skipped: an old answer arriving late can't announce a reopening.
func (e *rheaEngine) noteMarketOpen(m *rhea.Market, open bool, block RheaBlock) {
	skew := e.now().Sub(block.Time)
	if skew < 0 {
		skew = -skew
	}
	if skew > rhea.MaxClockSkew {
		return
	}
	e.marketMtx.Lock()
	if block.Height < e.marketHeight[m.TokenID] {
		e.marketMtx.Unlock()
		return
	}
	was, seen := e.marketOpen[m.TokenID]
	if e.marketOpen == nil {
		e.marketOpen = make(map[string]bool)
		e.marketHeight = make(map[string]uint64)
	}
	e.marketOpen[m.TokenID] = open
	e.marketHeight[m.TokenID] = block.Height
	e.marketMtx.Unlock()
	if seen && !was && open {
		e.log.Infof("Lending market %s accepts deposits again", m.Symbol)
		e.notify(newRheaSummaryNote("Lending market reopened",
			fmt.Sprintf("The %s lending market accepts deposits again.", m.Symbol), db.Data))
	}
}

// takeReadings reads the positions of an account at a final block, every
// one or only token's, and stores the readings, updating the counting
// periods from the settled ones. nonce is the account's nonce at the block.
// It reports whether any position's reading was settled.
func (e *rheaEngine) takeReadings(ctx context.Context, acct *db.RheaAccount, block RheaBlock, nonce uint64, token string) bool {
	points, failed, err := e.readPositions(ctx, acct, block, token)
	if err != nil {
		e.log.Meter("reading:"+acct.MCA, 10*time.Minute).Warnf("Error reading the lending positions of %s: %v", acct.MCA, err)
		e.recordReadingError(acct, err, token)
		e.notifySummary()
		return false
	}
	for token, ferr := range failed {
		e.log.Meter("reading:"+acct.MCA+token, 10*time.Minute).Warnf("Error reading the %s position of %s: %v", token, acct.MCA, ferr)
		e.storeReadingError(acct, token, ferr)
	}
	settledAny := false
	for _, m := range e.dep.Markets {
		if token != "" && m.TokenID != token {
			continue
		}
		pt := points[m.TokenID]
		if pt == nil {
			continue
		}
		settled, err := e.storeReading(acct, m.TokenID, pt, nonce)
		if err != nil {
			e.log.Errorf("Error recording the %s reading of %s: %v", m.Symbol, acct.MCA, err)
			continue
		}
		settledAny = settledAny || settled
	}
	e.notifySummary()
	return settledAny
}

func (e *rheaEngine) recordReadingError(acct *db.RheaAccount, err error, token string) {
	for _, m := range e.dep.Markets {
		if token == "" || m.TokenID == token {
			e.storeReadingError(acct, m.TokenID, err)
		}
	}
}

// storeReadingError keeps the last reading and records why the latest
// attempt failed.
func (e *rheaEngine) storeReadingError(acct *db.RheaAccount, token string, rerr error) {
	e.readingMtx.Lock()
	defer e.readingMtx.Unlock()
	rec, err := e.readingRecord(acct.AccountManager, acct.MCA, token)
	if err != nil {
		e.log.Errorf("Error loading the %s reading of %s: %v", token, acct.MCA, err)
		return
	}
	now := e.now()
	rec.Error, rec.ErrorAt = rhea.ErrorText(rerr.Error()), &now
	if err := e.db.StoreRheaReading(rec); err != nil {
		e.log.Errorf("Error storing the %s reading of %s: %v", token, acct.MCA, err)
	}
}

// readingRecord returns the stored reading record of a position, or a new
// empty one.
func (e *rheaEngine) readingRecord(am, mca, token string) (*db.RheaReading, error) {
	all, err := e.db.RheaReadings()
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if r.AccountManager == am && r.MCA == mca && r.Token == token {
			return r, nil
		}
	}
	return &db.RheaReading{AccountManager: am, MCA: mca, Token: token}, nil
}

// idSet is the logged-in identities as a set.
func (e *rheaEngine) idSet() map[string]bool {
	ids := make(map[string]bool)
	for _, id := range e.identities() {
		ids[string(id.Identity)] = true
	}
	return ids
}

// readingSettled reports whether a reading of a position at its account's
// nonce is settled: the nonce checkpoint equals the nonce, no operation on
// the position is open, and the reading is at or above every receipt
// recorded for the account.
func readingSettled(acct *db.RheaAccount, token string, pt *db.RheaReadingPoint, nonce uint64, ops []*RheaOp, ids map[string]bool) bool {
	if acct.VerifiedBelow != nonce || pt.Height < recordedHeight(ops, acct.MCA) {
		return false
	}
	for _, op := range ops {
		if opOpen(op) && opOnPosition(op, acct.MCA, token, ids) {
			return false
		}
	}
	return true
}

// storeReading stores a position's reading and, when it is settled, the
// counting period change it causes, in one write. It reports whether the
// reading was settled.
func (e *rheaEngine) storeReading(acct *db.RheaAccount, token string, pt *db.RheaReadingPoint, nonce uint64) (bool, error) {
	e.readingMtx.Lock()
	defer e.readingMtx.Unlock()
	ops, err := e.db.RheaOps()
	if err != nil {
		return false, err
	}
	rec, err := e.readingRecord(acct.AccountManager, acct.MCA, token)
	if err != nil {
		return false, err
	}
	if rec.Last == nil || pt.Height >= rec.Last.Height {
		rec.Last = pt
		// A read clears an error recorded before it, never a newer one.
		if rec.ErrorAt == nil || !pt.ReadAt.Before(*rec.ErrorAt) {
			rec.Error, rec.ErrorAt = "", nil
		}
	}
	settled := readingSettled(acct, token, pt, nonce, ops, e.idSet())
	prev := rec.LastSettled
	if settled && prev != nil && pt.Height < prev.Height {
		settled = false // below the last settled reading: discarded
	}
	if settled && (prev == nil || pt.Height > prev.Height) {
		periods, err := e.nextPeriods(acct, token, rec.Periods, prev, pt, ops)
		if err != nil {
			e.log.Errorf("Interest record of %s in %s not advanced at block %d: %v", token, acct.MCA, pt.Height, err)
			settled = false
		} else {
			rec.Periods, rec.LastSettled = periods, pt
		}
	}
	if err := e.db.StoreRheaReading(rec); err != nil {
		return false, err
	}
	return settled, nil
}

// leveraged reports whether a reading shows collateral or debt, or doesn't
// say.
func leveraged(r *db.RheaReadingPoint) bool {
	return r.Collateral != "0" || r.Debt != "0"
}

// startingReading returns the starting reading stored with the supply that
// created the account, for its token, or nil. A creation supply may carry
// no MCA yet, and is then matched by identity.
func startingReading(ops []*RheaOp, mca, token string, ids map[string]bool) *db.RheaReadingPoint {
	for _, op := range ops {
		if op.Kind == db.RheaOpSupply && op.Creation && op.TokenID == token && op.StartReading != nil && opOnAccount(op, mca, ids) {
			return op.StartReading
		}
	}
	return nil
}

// nextPeriods carries a position's counting periods forward to a new settled
// reading cur, after the previous settled reading prev (nil for the first).
// It returns a new list and leaves periods unchanged. Callers hold
// readingMtx.
func (e *rheaEngine) nextPeriods(acct *db.RheaAccount, token string, periods []*db.RheaPeriod, prev, cur *db.RheaReadingPoint, ops []*RheaOp) ([]*db.RheaPeriod, error) {
	out := make([]*db.RheaPeriod, 0, len(periods)+1)
	for _, p := range periods {
		cp := *p
		out = append(out, &cp)
	}
	start := func(reason string, at *db.RheaReadingPoint) {
		e.log.Infof("Interest on %s in %s counted from block %d (%s)", token, acct.MCA, at.Height, reason)
		out = append(out, &db.RheaPeriod{
			ID:           rheaPeriodID(acct.AccountManager, acct.MCA, token, at.Height, reason),
			StartHeight:  at.Height,
			StartTime:    at.Time,
			StartBalance: at.Balance,
			StartShares:  at.Shares,
			Reason:       reason,
			CreatedAt:    e.now(),
		})
	}
	var open *db.RheaPeriod
	if n := len(out); n > 0 && !out[n-1].Ended {
		open = out[n-1]
	}
	if open == nil {
		// Interest isn't counted on a position with collateral or debt: a
		// period starts only once both are gone.
		if leveraged(cur) {
			return out, nil
		}
		if len(out) > 0 {
			start(db.RheaPeriodRestarted, cur)
			return out, nil
		}
		// The first period starts at the creation supply's starting reading
		// when the share check covers everything from there; otherwise at
		// this reading.
		if sr := startingReading(ops, acct.MCA, token, e.idSet()); sr != nil && sr.Height < cur.Height {
			why := assumedBetween(acct, sr, cur)
			if why == "" {
				why = unmatched(sr, cur, ops, acct.MCA, token)
			}
			if why == "" {
				start(db.RheaPeriodFirstDeposit, sr)
				return out, nil
			}
			e.log.Infof("Interest on %s in %s not counted from the account's creation: %s", token, acct.MCA, why)
		}
		start(db.RheaPeriodFound, cur)
		return out, nil
	}
	if prev == nil {
		return nil, errors.New("an open period without a settled reading")
	}
	why := assumedBetween(acct, prev, cur)
	if why == "" {
		why = unmatched(prev, cur, ops, acct.MCA, token)
	}
	if why == "" {
		return out, nil
	}
	if prev.Height < open.StartHeight {
		return nil, fmt.Errorf("the period from block %d can't end at block %d, below its start", open.StartHeight, prev.Height)
	}
	// The period ends at its last settled reading, with the interest it had
	// then, and a new one starts at this reading.
	// A damaged record leaves the final interest unknown (empty), and the
	// next period still starts.
	var finalInterest string
	if final, err := periodInterest(open, acct.MCA, token, prev, ops); err != nil {
		e.log.Errorf("Final interest of the %s period in %s unknown: %v", token, acct.MCA, err)
	} else {
		finalInterest = final.String()
	}
	open.Ended, open.EndHeight, open.FinalInterest, open.EndReason = true, prev.Height, finalInterest, why
	e.log.Warnf("Interest period on %s in %s ended at block %d: %s", token, acct.MCA, prev.Height, why)
	if leveraged(cur) {
		return out, nil
	}
	start(db.RheaPeriodRestarted, cur)
	return out, nil
}

// assumedBetween returns why a gap assumption between two settled readings
// ends the counting period, or "" when there is none. The nonces it took as
// complete may have moved money in any way, matching shares included, so
// interest goes on counting in a new period from the first settled reading
// at or above it. Once that reading is the previous one, the assumption is
// behind both, so it ends a period once.
func assumedBetween(acct *db.RheaAccount, prev, cur *db.RheaReadingPoint) string {
	if h := acct.AssumedHeight; h != 0 && prev.Height < h && h <= cur.Height {
		return fmt.Sprintf("nonces below %d this wallet didn't record were taken as complete at block %d", acct.AssumedBelow, h)
	}
	return ""
}

// unmatched returns why the activity between two settled readings can't be
// matched to the recorded flows, or "" when it can.
func unmatched(prev, cur *db.RheaReadingPoint, ops []*RheaOp, mca, token string) string {
	if leveraged(prev) || leveraged(cur) {
		return "the position holds collateral or debt"
	}
	if cur.ForeignNonce != prev.ForeignNonce {
		return "a business this wallet did not record was executed on the account"
	}
	// A release whose split is unknown can't be divided into interest and
	// the money put in, so the period's interest still in the balance is
	// unknown from there: the period ends before it. A split only waiting
	// to be recorded is not unknown.
	for _, op := range ops {
		if op.Kind != db.RheaOpWithdraw || op.Split == nil || op.Split.Unknown == "" {
			continue
		}
		for _, f := range op.PoolFlows {
			if !f.Deposit && f.Account == mca && f.Token == token && f.Height > prev.Height && f.Height <= cur.Height {
				return "withdrawal " + op.ID + " released money with an unknown split of interest and principal"
			}
		}
	}
	ok, err := sharesMatch(prev, cur, positionFlows(ops, mca, token, prev.Height, cur.Height))
	if err != nil {
		return err.Error()
	}
	if !ok {
		return fmt.Sprintf("the share count changed from %s to %s, which the recorded deposits and withdrawals don't explain",
			prev.Shares, cur.Shares)
	}
	return ""
}

// currentPeriod is the open period of a position that started at or below a
// reading, or nil.
func currentPeriod(periods []*db.RheaPeriod, height uint64) *db.RheaPeriod {
	var cur *db.RheaPeriod
	for _, p := range periods {
		if !p.Ended && p.StartHeight <= height {
			cur = p
		}
	}
	return cur
}

// splitAtSigning is the part of a withdrawal's split known when it is
// signed: the interest earned in the position's current period at its last
// settled reading. A settled reading below the account's last gap
// assumption gives no split: the nonces taken as complete may have taken
// that interest out already. What other withdrawals split out is taken off at
// attribution (recordSplit). A position with no settled reading or no
// current period has an unknown split, which never blocks a withdrawal. A
// stored record that can't be loaded or parsed, or interest that can't be
// worked out, is an error: the withdrawal is not signed, and a later try
// can succeed. A damaged interest record never blocks a withdrawal: its
// split is unknown.
func (e *rheaEngine) splitAtSigning(id rheaIdentity, mca, token string) (*db.RheaInterestSplit, error) {
	am := e.dep.AccountManager
	if e.beforeSplit != nil {
		e.beforeSplit()
	}
	e.readingMtx.Lock()
	defer e.readingMtx.Unlock()
	rec, err := e.readingRecord(am, mca, token)
	if err != nil {
		return nil, fmt.Errorf("error loading the position's reading: %w", err)
	}
	if rec.LastSettled == nil {
		return &db.RheaInterestSplit{Unknown: "no settled reading of the position"}, nil
	}
	acct, err := e.db.RheaAccount(am, uint32(id.Version), string(id.Identity))
	switch {
	case errors.Is(err, db.ErrRheaAccountNotFound):
	case err != nil:
		return nil, fmt.Errorf("error loading the lending account record: %w", err)
	case acct.MCA == mca && rec.LastSettled.Height < acct.AssumedHeight:
		return &db.RheaInterestSplit{Unknown: fmt.Sprintf("no settled reading since nonces below %d were taken as complete at block %d",
			acct.AssumedBelow, acct.AssumedHeight)}, nil
	}
	cur := currentPeriod(rec.Periods, rec.LastSettled.Height)
	if cur == nil {
		return &db.RheaInterestSplit{Unknown: "no counting period at the last settled reading"}, nil
	}
	ops, err := e.db.RheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	earned, err := periodInterest(cur, mca, token, rec.LastSettled, ops)
	if err != nil {
		// Only a stored amount that doesn't parse fails here, and it fails
		// on every try: the split is unknown, and the withdrawal goes on.
		e.log.Errorf("Interest split of a %s withdrawal from %s unknown: %v", token, mca, err)
		return &db.RheaInterestSplit{Unknown: "the interest record can't be read: " + err.Error()}, nil
	}
	return &db.RheaInterestSplit{PeriodID: cur.ID, ReadingHeight: rec.LastSettled.Height, Earned: earned.String()}, nil
}

// splitOut totals the interest recorded withdrawals split out of a period.
func splitOut(ops []*RheaOp, periodID string) *big.Int {
	v := new(big.Int)
	for _, op := range ops {
		if op.Split.Recorded() && op.Split.PeriodID == periodID {
			if i, err := parseInternal(op.Split.Interest); err == nil {
				v.Add(v, i)
			}
		}
	}
	return v
}

// recordSplit records a withdrawal's split from its released amount, once:
// interest first, up to what the period had earned at signing less the
// interest other withdrawals of the period have recorded by now. A split
// that was unknown at signing stays unknown. When the other withdrawals
// can't be read, nothing is recorded and a later pass tries again
// (recordPendingSplits). It reports whether it recorded the split. Callers
// hold opMtx, inside the update that stores the operation, so two
// withdrawals of a period are never split at once.
func (e *rheaEngine) recordSplit(o *RheaOp) bool {
	s := o.Split
	if s == nil || s.Recorded() || s.Unknown != "" {
		return false
	}
	released := new(big.Int)
	for _, f := range o.PoolFlows {
		if f.Deposit {
			continue
		}
		v, err := parseInternal(f.Internal)
		if err != nil {
			return false
		}
		released.Add(released, v)
	}
	earned, ok := new(big.Int).SetString(s.Earned, 10)
	if !ok {
		return false
	}
	ops, err := e.db.RheaOps()
	if err != nil {
		e.log.Warnf("Split of withdrawal %s not recorded yet: %v", o.ID, err)
		return false
	}
	avail := new(big.Int).Set(earned)
	for _, other := range ops {
		if other.ID == o.ID || !other.Split.Recorded() || other.Split.PeriodID != s.PeriodID {
			continue
		}
		v, err := parseInternal(other.Split.Interest)
		if err != nil {
			e.log.Warnf("Split of withdrawal %s not recorded: withdrawal %s has a bad interest amount", o.ID, other.ID)
			return false
		}
		avail.Sub(avail, v)
	}
	if avail.Sign() < 0 {
		avail.SetInt64(0)
	}
	interest := new(big.Int).Set(released)
	if avail.Cmp(interest) < 0 {
		interest.Set(avail)
	}
	now := e.now()
	s.Released, s.Interest = released.String(), interest.String()
	s.Principal = new(big.Int).Sub(released, interest).String()
	s.SplitAt = &now
	return true
}

// recordPendingSplits records the splits of withdrawals whose release is
// attributed but whose split was left for a later pass.
func (e *rheaEngine) recordPendingSplits() {
	ops, err := e.db.RheaOps()
	if err != nil {
		return
	}
	for _, op := range ops {
		if op.Kind != db.RheaOpWithdraw || !op.PoolFlowsKnown || op.Split == nil || op.Split.Recorded() || op.Split.Unknown != "" {
			continue
		}
		if _, err := e.updateOp(op.ID, func(o *RheaOp) bool { return o.PoolFlowsKnown && e.recordSplit(o) }); err != nil {
			e.log.Errorf("Error recording the split of withdrawal %s: %v", op.ID, err)
		}
	}
}
