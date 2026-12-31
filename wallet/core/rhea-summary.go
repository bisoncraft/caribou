// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"errors"
	"math/big"
	"sort"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// The lending summary is worked out from stored records only, without a
// network request, each time it is served: one snapshot of the readings
// with their counting periods, the account records, every stored operation
// and the lookup flag. It is never saved. Its revision is
// the database's lending revision, which every lending store advances, so a
// front end can drop a summary older than one it has.

const (
	// NoteTypeRheaSummary identifies lending summary notifications.
	NoteTypeRheaSummary = "rheasummary"
	// TopicRheaSummaryUpdate is emitted when the lending summary may have
	// changed: a reading, an operation, a period or the lookup flag was
	// stored. The note carries the new revision; the summary is read with
	// the wallet balances through RheaPortfolio.
	TopicRheaSummaryUpdate Topic = "rheasummaryupdate"

	// rheaReadingOld is the age after which a reading's amounts are old.
	rheaReadingOld = 15 * time.Minute
)

// Lending amount statuses (RheaAmount.Status).
const (
	// RheaAmountCurrent: from a settled reading younger than rheaReadingOld.
	RheaAmountCurrent = "current"
	// RheaAmountOld: from a settled reading older than rheaReadingOld, or
	// one the latest read failed to refresh.
	RheaAmountOld = "old"
	// RheaAmountChecking: an operation on the position is open, so the
	// amount is the last settled one and may be about to change.
	RheaAmountChecking = "checking"
	// RheaAmountUnknown: no settled reading of the position exists.
	RheaAmountUnknown = "unknown"
)

// RheaSummaryNote announces a new lending revision.
type RheaSummaryNote struct {
	db.Notification
	Revision uint64 `json:"revision"`
}

func newRheaSummaryNote(subject, details string, severity db.Severity) *RheaSummaryNote {
	return &RheaSummaryNote{Notification: db.NewNotification(NoteTypeRheaSummary, TopicRheaSummaryUpdate, subject, details, severity)}
}

// notifySummary sends a summary note when the lending revision has moved
// past the last one announced.
func (e *rheaEngine) notifySummary() {
	rev, err := e.db.RheaRevision()
	if err != nil {
		return
	}
	for {
		last := e.summaryRev.Load()
		if rev <= last {
			return
		}
		if e.summaryRev.CompareAndSwap(last, rev) {
			break
		}
	}
	n := newRheaSummaryNote("Lending update", "", db.Data)
	n.Revision = rev
	e.notify(n)
}

// RheaAmount is one lending figure in token base units, with the local time
// of the reading it comes from and its status.
type RheaAmount struct {
	Amount string     `json:"amount,omitempty"`
	Time   *time.Time `json:"time,omitempty"`
	Status string     `json:"status"`
}

// RheaTransit is money on its way between a wallet and the lending account.
// It is shown on its own row and left out of the total.
type RheaTransit struct {
	OpID string `json:"opID"`
	Kind string `json:"kind"`
	// AssetID is the wallet asset the money left (a supply) or is going to
	// (a withdrawal or sweep).
	AssetID uint32 `json:"assetID"`
	// Amount is a supply's amount in its wallet asset's atoms (Unit
	// "wallet"), or a withdrawal's or sweep's in whole coins of the market
	// token, converted with the operation's own token decimals (Unit
	// "coins"). An operation stored without the decimals that scale it has
	// no amount (""): a scale is never guessed, and never taken from a
	// reading that may be missing.
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
	// Checking is set for a supply with no stored send, as a restart can
	// leave one.
	Checking  bool      `json:"checking,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// RheaMarketSummary is the lending standing in one market.
type RheaMarketSummary struct {
	Symbol     string `json:"symbol"`
	TokenID    string `json:"tokenID"`
	FiatTicker string `json:"fiatTicker"`
	Decimals   uint8  `json:"decimals"`
	// Lent is the supplied balance less what withdrawals not yet covered by
	// a settled reading take out; Unlent the account's own token balance
	// less what sweeps out take, each shown no lower than zero. Value is
	// the supplied balance plus the account's own balance less both
	// deductions, clamped at zero only at the end: what the position adds
	// to the portfolio total. It is unknown while the account holds
	// collateral, debt or an asset outside the allowlist, and the parts are
	// shown instead. Totals use Value, never the sum of Lent and Unlent,
	// because those two are clamped separately. Each amount's time is its
	// reading's block time.
	Lent       RheaAmount `json:"lent"`
	Unlent     RheaAmount `json:"unlent"`
	Collateral RheaAmount `json:"collateral"`
	Debt       RheaAmount `json:"debt"`
	Value      RheaAmount `json:"value"`
	// InterestAllPeriods is the interest of every counting period: the
	// final interest of the ended ones and the current one's at the last
	// settled reading. InterestThisPeriod is the current period's alone,
	// earned since InterestSince. InterestInBalance is the current period's
	// less what withdrawals split out of it.
	InterestAllPeriods RheaAmount `json:"interestAllPeriods"`
	InterestThisPeriod RheaAmount `json:"interestThisPeriod"`
	InterestInBalance  RheaAmount `json:"interestInBalance"`
	// Started is when the first counting period began; InterestSince is
	// when the current one began.
	Started       *time.Time `json:"started,omitempty"`
	InterestSince *time.Time `json:"interestSince,omitempty"`
	// Found is set when the position's first counting period started at a
	// reading that found money already in it, and no supply recorded in
	// this wallet created the account: after a seed restore, or for an
	// account opened elsewhere with the same key. Interest from before the
	// first period isn't known.
	Found bool `json:"found,omitempty"`
	// StartedUnlent is set when the first counting period began at a
	// reading that found nothing lent, as for an account holding only
	// unlent money then. Started is then when the position was first
	// tracked, and when it began earning isn't known.
	StartedUnlent bool           `json:"startedUnlent,omitempty"`
	Transit       []*RheaTransit `json:"transit,omitempty"`
	// SourceUnread is set while a supply into the market has ended and its
	// source wallet's balance, which the pair counts, has not been read
	// since: the money may be counted both there and here. The summary is
	// then Checking.
	SourceUnread bool `json:"sourceUnread,omitempty"`
	// Error is why the latest read of the position failed, if it did.
	Error string `json:"error,omitempty"`
}

// RheaSummary is the stored lending state, as of Revision.
type RheaSummary struct {
	Revision uint64 `json:"revision"`
	MCA      string `json:"mca,omitempty"`
	// Lookup is the restore lookup flag while a lookup is pending.
	Lookup  *db.RheaLookup       `json:"lookup,omitempty"`
	Markets []*RheaMarketSummary `json:"markets"`
	// Unlisted names the assets outside the allowlist the account holds at
	// its last settled readings.
	Unlisted []string `json:"unlisted,omitempty"`
	// Incomplete lists why the lending part of the total is incomplete.
	Incomplete []string `json:"incomplete,omitempty"`
	// Checking is set when the order of a transfer and a balance read can't
	// be established: the total is then withheld as being checked, and the
	// parts are still shown.
	Checking bool `json:"checking,omitempty"`
}

// RheaPortfolio pairs every wallet's balance with the lending summary, read
// together from local records: one snapshot of the lending records first,
// then the balances. The engine marks a supply's source balance read only
// after the new balance is in place, so a balance copied after the snapshot
// is at least as new as any mark in it. The totals are worked out from such
// a pair only.
// Balances is keyed by asset ID and is a copy, apart from the live wallet
// objects.
type RheaPortfolio struct {
	Balances map[uint32]*db.Balance `json:"balances"`
	Lending  *RheaSummary           `json:"lending"`
	// LendingError is set when the lending records could not be read: the
	// lending part is then unknown, not unused.
	LendingError string `json:"lendingError,omitempty"`
}

// RheaPortfolio returns the paired wallet balances and lending summary, or
// a nil Lending when lending has never been used. Reading it makes no
// network request and does not count as opening the lending view.
func (c *Core) RheaPortfolio() (*RheaPortfolio, error) {
	pf := &RheaPortfolio{}
	var snap *db.RheaSnapshot
	e, err := c.rheaEngine()
	if err == nil {
		snap, pf.LendingError = e.portfolioSnapshot()
		if e.afterSnapshot != nil {
			e.afterSnapshot()
		}
	}
	pf.Balances = c.balanceCopies()
	if snap == nil {
		return pf, nil
	}
	pf.Lending = e.summary(snap, pf.Balances)
	return pf, nil
}

// balanceCopies copies every wallet's balance, apart from the live wallet
// objects.
func (c *Core) balanceCopies() map[uint32]*db.Balance {
	out := make(map[uint32]*db.Balance)
	for id, a := range c.assetMap() {
		if a.Wallet != nil && a.Wallet.Balance != nil && a.Wallet.Balance.Balance != nil {
			b := *a.Wallet.Balance.Balance
			out[id] = &b
		}
	}
	return out
}

// portfolioSnapshot returns the lending snapshot for a portfolio, nil when
// lending has never been used, or why the records could not be read.
func (e *rheaEngine) portfolioSnapshot() (*db.RheaSnapshot, string) {
	ids := e.identities()
	if len(ids) == 0 {
		return nil, ""
	}
	engaged, err := e.engaged(ids)
	if err != nil {
		return nil, err.Error()
	}
	if !engaged {
		return nil, ""
	}
	snap, err := e.db.RheaSnapshot()
	if err != nil {
		return nil, err.Error()
	}
	return snap, ""
}

// summaryMCA is the account the summary describes: the one the account
// records, readings and operations name. More than one is reported.
func (e *rheaEngine) summaryMCA(snap *db.RheaSnapshot, ids map[string]bool) (string, bool) {
	mcas := make(map[string]bool)
	for _, a := range snap.Accounts {
		if a.AccountManager == e.dep.AccountManager && ids[a.Identity] && a.MCA != "" {
			mcas[a.MCA] = true
		}
	}
	for _, r := range snap.Readings {
		if r.AccountManager == e.dep.AccountManager {
			mcas[r.MCA] = true
		}
	}
	for _, op := range snap.Ops {
		if op.MCA != "" && ids[op.Identity] {
			mcas[op.MCA] = true
		}
	}
	var mca string
	for m := range mcas {
		if mca == "" || m < mca {
			mca = m
		}
	}
	return mca, len(mcas) > 1
}

// summary works the lending summary out from one snapshot of the stored
// records, paired with the wallet balances copied after it.
func (e *rheaEngine) summary(snap *db.RheaSnapshot, balances map[uint32]*db.Balance) *RheaSummary {
	ops := snap.Ops
	s := &RheaSummary{Revision: snap.Revision, Lookup: snap.Lookup}
	if snap.Lookup != nil && snap.Lookup.Status == db.RheaLookupMultiple {
		s.Incomplete = append(s.Incomplete, "more than one lending account is bound to this wallet")
	}
	ids := e.idSet()
	var many bool
	s.MCA, many = e.summaryMCA(snap, ids)
	if many {
		s.Incomplete = append(s.Incomplete, "records name more than one lending account")
	}
	unlisted := make(map[string]bool)
	now := e.now()
	for _, m := range e.dep.Markets {
		ms := &RheaMarketSummary{Symbol: m.Symbol, TokenID: m.TokenID, FiatTicker: m.FiatTicker}
		var rec *db.RheaReading
		for _, r := range snap.Readings {
			if r.AccountManager == e.dep.AccountManager && r.MCA == s.MCA && r.Token == m.TokenID {
				rec = r
			}
		}
		open := false
		for _, op := range ops {
			if opOpen(op) && (s.MCA == "" && ids[op.Identity] && op.TokenID == m.TokenID || opOnPosition(op, s.MCA, m.TokenID, ids)) {
				open = true
			}
		}
		pt, settled := shownReading(rec, open)
		undated := !settled && pt != nil && releaseUndated(ops, s.MCA, m.TokenID, pt.Height)
		if undated {
			// The reading may fall between a release's start and its
			// success: the last settled reading is shown instead, with the
			// movements above it.
			pt, settled = rec.LastSettled, rec.LastSettled != nil
		}
		var shownHeight uint64
		if pt != nil {
			shownHeight = pt.Height
		}
		ms.Transit = transitRows(ops, s.MCA, m.TokenID, ids, shownHeight)
		ms.SourceUnread = supplyBalancesUnchecked(ops, ids, balances, m.TokenID)
		s.Checking = s.Checking || ms.SourceUnread
		unknown := RheaAmount{Status: RheaAmountUnknown}
		ms.Lent, ms.Unlent, ms.Collateral, ms.Debt, ms.Value = unknown, unknown, unknown, unknown, unknown
		ms.InterestAllPeriods, ms.InterestThisPeriod, ms.InterestInBalance = unknown, unknown, unknown
		if rec != nil {
			ms.Error = rec.Error
			// When interest began counting is the periods', whether or not
			// the figures can be given.
			if len(rec.Periods) > 0 {
				first := rec.Periods[0].StartTime
				ms.Started = &first
			}
		}
		if pt == nil {
			if s.MCA != "" || open || len(ms.Transit) > 0 {
				switch {
				case rec == nil || rec.Last == nil:
					s.Incomplete = append(s.Incomplete, "the "+m.Symbol+" lending market has not been read")
				case undated && !open:
					s.Incomplete = append(s.Incomplete, "the "+m.Symbol+" lending market has no settled reading covering a withdrawal")
				default:
					s.Incomplete = append(s.Incomplete, "the "+m.Symbol+" lending market has no settled reading while a transfer is under way")
				}
			}
			s.Markets = append(s.Markets, ms)
			continue
		}
		ms.Decimals = pt.Decimals
		for _, u := range pt.Unlisted {
			unlisted[u] = true
		}
		// A reading's age and time are its block's, not when it was
		// fetched: an old block read now is old.
		status := RheaAmountCurrent
		switch {
		case open:
			status = RheaAmountChecking
		case now.Sub(pt.Time) >= rheaReadingOld || pt.Time.Sub(now) > rhea.MaxClockSkew ||
			rec.ErrorAt != nil && rec.ErrorAt.After(pt.ReadAt):
			// Too old, too far in the future to trust, or failed to refresh.
			status = RheaAmountOld
		}
		at := pt.Time
		amt := func(v *big.Int) RheaAmount {
			return RheaAmount{Amount: v.String(), Time: &at, Status: status}
		}
		// A stored amount that doesn't parse is unknown, never zero.
		toToken := func(s string) *big.Int {
			v, err := parseInternal(s)
			if err != nil {
				return nil
			}
			return rhea.FromInternal(v, pt.ExtraDecimals)
		}
		lent, collateral, debt := toToken(pt.Balance), toToken(pt.Collateral), toToken(pt.Debt)
		plain, err := parseInternal(pt.Plain)
		if err != nil {
			plain = nil
		}
		// Collateral and debt are judged before scaling, so an amount below
		// one token unit still counts.
		leveraged := false
		for _, v := range []string{pt.Collateral, pt.Debt} {
			if x, err := parseInternal(v); err == nil && x.Sign() != 0 {
				leveraged = true
			}
		}
		// Money that left is subtracted from a balance read before it left.
		// The value takes both deductions together and is clamped only at
		// the end, so a deduction larger than its own part still counts in
		// full; the parts shown are clamped on their own.
		outLent, outPlain := lendingSideSubtractions(ops, s.MCA, m.TokenID, pt)
		outLentToken := rhea.FromInternal(outLent, pt.ExtraDecimals)
		var value *big.Int
		if lent != nil && plain != nil {
			value = new(big.Int).Add(lent, plain)
			value.Sub(value, outLentToken)
			value.Sub(value, outPlain)
			if value.Sign() < 0 {
				value.SetInt64(0)
			}
		}
		for _, x := range []struct {
			v   *big.Int
			out *big.Int
		}{{lent, outLentToken}, {plain, outPlain}} {
			if x.v == nil {
				continue
			}
			x.v.Sub(x.v, x.out)
			if x.v.Sign() < 0 {
				x.v.SetInt64(0)
			}
		}
		set := func(dst *RheaAmount, v *big.Int) {
			if v != nil {
				*dst = amt(v)
			}
		}
		set(&ms.Lent, lent)
		set(&ms.Unlent, plain)
		set(&ms.Collateral, collateral)
		set(&ms.Debt, debt)
		switch {
		case lent == nil || plain == nil || collateral == nil || debt == nil:
			s.Incomplete = append(s.Incomplete, "the "+m.Symbol+" lending reading has an amount that can't be read")
		case leveraged:
			s.Incomplete = append(s.Incomplete, "the "+m.Symbol+" lending position holds collateral or debt")
		case len(pt.Unlisted) > 0:
			// Reported once for the account, below.
		default:
			ms.Value = amt(value)
			if _, err := e.marketUSDRate(m); err != nil && value.Sign() > 0 {
				s.Incomplete = append(s.Incomplete, "no current price for "+m.Symbol)
			}
		}
		ms.Found = foundWithFunds(rec.Periods) && !createdHere(ops, s.MCA, ids)
		ms.StartedUnlent = foundUnlent(rec.Periods)
		// Interest is counted on settled readings only: amounts shown from
		// one that isn't settled leave it unknown.
		if settled {
			if err := interestFigures(ms, s.MCA, m.TokenID, rec.Periods, pt, ops, amt); err != nil {
				e.log.Meter("summary-interest:"+m.TokenID, 10*time.Minute).Warnf("Interest on %s unavailable: %v", m.Symbol, err)
			}
		}
		s.Markets = append(s.Markets, ms)
	}
	for u := range unlisted {
		s.Unlisted = append(s.Unlisted, u)
	}
	if len(s.Unlisted) > 0 {
		sort.Strings(s.Unlisted)
		s.Incomplete = append(s.Incomplete, "the lending account holds assets this wallet doesn't list")
	}
	return s
}

// shownReading is the reading a market's amounts are shown from, and
// whether it is settled. With no operation of this wallet open on the
// position, it is the newest reading, settled or not: a reading's block
// state is the balance whatever the nonce checkpoint says, so unverified
// nonces never withhold it. With one open, it is the last settled reading,
// against which the money on its way is listed apart, so that nothing is
// counted twice. Nil when there is none.
func shownReading(rec *db.RheaReading, open bool) (*db.RheaReadingPoint, bool) {
	if rec == nil {
		return nil, false
	}
	if !open && rec.Last != nil && (rec.LastSettled == nil || rec.Last.Height > rec.LastSettled.Height) {
		return rec.Last, false
	}
	return rec.LastSettled, rec.LastSettled != nil
}

// supplyBalancesUnchecked reports whether a source wallet balance in the
// pair may still hold money an ended supply into the market token sent:
// the supply's source balance has not been read since it ended. A source
// wallet with no balance in the pair has nothing to count twice and is
// skipped.
func supplyBalancesUnchecked(ops []*RheaOp, ids map[string]bool, balances map[uint32]*db.Balance, token string) bool {
	for _, op := range ops {
		if op.Kind != db.RheaOpSupply || op.TokenID != token || !ids[op.Identity] || opOpen(op) {
			continue
		}
		if balances[op.WalletAssetID] != nil && !op.SourceBalanceRead {
			return true
		}
	}
	return false
}

// createdHere reports whether a supply recorded in this wallet created the
// account: a creation supply on it that didn't fail.
func createdHere(ops []*RheaOp, mca string, ids map[string]bool) bool {
	for _, op := range ops {
		if op.Kind != db.RheaOpSupply || !op.Creation {
			continue
		}
		switch outcome := op.DisplayOutcome(); {
		case op.MCA != "":
			// A creation names its account once it is known: it counts for
			// that account only, and only if it didn't fail.
			if op.MCA == mca && outcome != db.RheaOutcomeFailed {
				return true
			}
		case outcome == db.RheaOutcomeActive && ids[op.Identity]:
			// A creation still under way without an account yet may be
			// creating this one. A dismissed or ended one without an
			// account created none.
			return true
		}
	}
	return false
}

// foundWithFunds reports whether a position's first counting period began
// when its account was found, with money in it.
func foundWithFunds(periods []*db.RheaPeriod) bool {
	if len(periods) == 0 || periods[0].Reason != db.RheaPeriodFound {
		return false
	}
	b, err := parseInternal(periods[0].StartBalance)
	return err == nil && b.Sign() > 0
}

// foundUnlent reports whether a position's first counting period began
// when its account was found with nothing lent. A first deposit's period
// also starts empty, but at the reading before the deposit, which dates
// the earning.
func foundUnlent(periods []*db.RheaPeriod) bool {
	if len(periods) == 0 || periods[0].Reason != db.RheaPeriodFound {
		return false
	}
	b, err := parseInternal(periods[0].StartBalance)
	return err == nil && b.Sign() == 0
}

// interestFigures fills a market's interest figures from its counting
// periods at the last settled reading.
func interestFigures(ms *RheaMarketSummary, mca, token string, periods []*db.RheaPeriod, pt *db.RheaReadingPoint, ops []*RheaOp, amt func(*big.Int) RheaAmount) error {
	if len(periods) == 0 {
		return nil
	}
	// An ended period whose final interest is unknown leaves the
	// all-periods figure unknown, never counted as zero.
	total, totalKnown := new(big.Int), true
	for _, p := range periods {
		if !p.Ended {
			continue
		}
		v, ok := new(big.Int).SetString(p.FinalInterest, 10)
		if !ok {
			totalKnown = false
			continue
		}
		total.Add(total, v)
	}
	cur := currentPeriod(periods, pt.Height)
	if cur == nil {
		if totalKnown {
			ms.InterestAllPeriods = amt(signedFromInternal(total, pt.ExtraDecimals))
		}
		return nil
	}
	earned, err := periodInterest(cur, mca, token, pt, ops)
	if err != nil {
		return err
	}
	since := cur.StartTime
	ms.InterestSince = &since
	total.Add(total, earned)
	inBal := new(big.Int).Sub(earned, splitOut(ops, cur.ID))
	if totalKnown {
		ms.InterestAllPeriods = amt(signedFromInternal(total, pt.ExtraDecimals))
	}
	ms.InterestThisPeriod = amt(signedFromInternal(earned, pt.ExtraDecimals))
	ms.InterestInBalance = amt(signedFromInternal(inBal, pt.ExtraDecimals))
	return nil
}

// signedFromInternal scales a signed internal amount to token base units,
// rounding toward zero: interest can be negative when the share price fell.
func signedFromInternal(v *big.Int, extra uint8) *big.Int {
	if v.Sign() >= 0 {
		return rhea.FromInternal(v, extra)
	}
	return new(big.Int).Neg(rhea.FromInternal(new(big.Int).Neg(v), extra))
}

// opTopHeight is the highest block height of an operation's recorded
// movements: ledger events and pool flows. Zero when none is recorded.
func opTopHeight(op *RheaOp) uint64 {
	var top uint64
	for _, ev := range op.Ledger {
		if ev.Height > top {
			top = ev.Height
		}
	}
	for _, f := range op.PoolFlows {
		if f.Height > top {
			top = f.Height
		}
	}
	return top
}

// movementsKnown reports whether an ended withdrawal's or sweep's movements
// are recorded. One dismissed before its exec was attributed has none.
func movementsKnown(op *RheaOp) bool {
	if op.Kind == db.RheaOpWithdraw {
		return op.PoolFlowsKnown
	}
	return len(op.Ledger) > 0
}

// lendingSideSubtractions is what withdrawals and sweeps out took from the
// position after the reading pt, as amounts to take off its lent balance
// (internal units) and its own balance (token base units, negative when a
// release added to it). An operation whose movements are recorded counts
// only the movements above the reading (movementsAbove). One without them
// counts in full: a withdrawal's signed maximum with its fee
// (GrossInternal) from the lent balance, a sweep out's signed amount from
// the account's own balance. It counts while it is open, and after it ended
// with its movements unknown, as a dismissed one can, until a reading whose
// block was requested after it ended. One that ended with no recorded end,
// stored by a build that kept none, counts as ended before any reading.
func lendingSideSubtractions(ops []*RheaOp, mca, token string, pt *db.RheaReadingPoint) (lent, plain *big.Int) {
	lent, plain = new(big.Int), new(big.Int)
	for _, op := range ops {
		if op.MCA != mca || op.TokenID != token || op.Relayer == nil || op.State == db.RheaStateNotExecuted {
			continue
		}
		if op.Kind != db.RheaOpWithdraw && !(op.Kind == db.RheaOpSweep && op.Leg != nil) {
			continue
		}
		if movementsKnown(op) {
			l, p := movementsAbove(op, pt.Height)
			lent.Add(lent, l)
			plain.Add(plain, p)
			continue
		}
		if !opOpen(op) {
			// Every store stamps an operation that is no longer open with
			// EndedAt (storeOp), so one that has none ended before this
			// build kept the stamp, and before any reading it takes.
			ended := opEndedAt(op)
			if ended == nil || !pt.FetchStart.IsZero() && pt.FetchStart.After(*ended) {
				continue
			}
		}
		amount := op.Amount
		if op.Kind == db.RheaOpWithdraw {
			amount = op.GrossInternal
		}
		v, err := parseInternal(amount)
		if err != nil {
			continue
		}
		if op.Kind == db.RheaOpWithdraw {
			lent.Add(lent, v)
		} else {
			plain.Add(plain, v)
		}
	}
	return lent, plain
}

// releaseDebit is the height a release lowered the supplied balance at: its
// start when known, else its success.
func releaseDebit(f db.RheaPoolFlow) uint64 {
	if f.DebitHeight != 0 {
		return f.DebitHeight
	}
	return f.Height
}

// releaseUndated reports whether a release on the position without a known
// start succeeded above height: a reading there may already hold its debit
// or not, so its movements can't be placed against it. A settled reading
// never falls inside an exec, since none settles while the operation is
// open or below its recorded receipts.
func releaseUndated(ops []*RheaOp, mca, token string, height uint64) bool {
	for _, op := range ops {
		if op.MCA != mca || op.TokenID != token || op.Kind != db.RheaOpWithdraw {
			continue
		}
		for _, f := range op.PoolFlows {
			if !f.Deposit && f.DebitHeight == 0 && f.Height > height {
				return true
			}
		}
	}
	return false
}

// movementsAbove is what an operation's recorded movements above height
// take from the position: its pool releases from the lent balance (internal
// units), and from the account's own balance its transfers out less the
// releases' proceeds paid into it (token base units). A credit at or below
// the operation's last pool flow is a release's proceeds; a later one, as a
// refund paid back into the account, is left for a reading to show, so that
// only money that left is taken off. A release's proceeds counted at or
// below height are in the reading already, and its transfers out above
// height still come off.
func movementsAbove(op *RheaOp, height uint64) (lent, plain *big.Int) {
	lent, plain = new(big.Int), new(big.Int)
	var lastFlow uint64
	for _, f := range op.PoolFlows {
		if f.Height > lastFlow {
			lastFlow = f.Height
		}
		if f.Deposit || releaseDebit(f) <= height {
			continue
		}
		if v, err := parseInternal(f.Internal); err == nil {
			lent.Add(lent, v)
		}
	}
	for _, ev := range op.Ledger {
		if ev.Height <= height {
			continue
		}
		v, err := parseInternal(ev.Amount)
		if err != nil {
			continue
		}
		switch {
		case !ev.Credit:
			plain.Add(plain, v)
		case ev.Height <= lastFlow:
			plain.Sub(plain, v)
		}
	}
	return lent, plain
}

// supplyUnfinished reports whether a supply's money may still be on its way:
// while it is open, and after its flows are known until a settled reading
// covers them. A supply that ended without known flows (retired, expired
// or dismissed) has no row: money of its that did reach the pool fails the
// share check and restarts the period.
func supplyUnfinished(op *RheaOp, settledHeight uint64) bool {
	if op.Kind != db.RheaOpSupply || op.Dismissal != nil || supplyNeverFunded(op) {
		return false
	}
	if op.State == intents.StatusRefunded && op.Terminal() {
		return false
	}
	if !opFlowsKnown(op) {
		return op.Active()
	}
	return recordedHeight([]*RheaOp{op}, op.MCA) > settledHeight
}

// transitRows lists the money on its way for a market: unfinished supplies,
// and withdrawals and sweeps out from signing until their leg ends. A
// supply is unfinished until the reading at shown, the one the amounts are
// shown from, covers it.
func transitRows(ops []*RheaOp, mca, token string, ids map[string]bool, shown uint64) []*RheaTransit {
	settled := shown
	var rows []*RheaTransit
	for _, op := range ops {
		if op.TokenID != token || !(opOnPosition(op, mca, token, ids) || mca == "" && ids[op.Identity]) {
			continue
		}
		switch op.Kind {
		case db.RheaOpSupply:
			if !supplyUnfinished(op, settled) || op.Leg == nil {
				continue
			}
			rows = append(rows, &RheaTransit{OpID: op.ID, Kind: op.Kind, AssetID: op.WalletAssetID, Amount: rheaWalletAtoms(op),
				Unit: "wallet", Checking: op.Leg.DepositTxID == "", CreatedAt: op.CreatedAt})
		default:
			if op.Leg == nil || !op.Active() || op.State == db.RheaStateNotExecuted {
				continue
			}
			rows = append(rows, &RheaTransit{OpID: op.ID, Kind: op.Kind, AssetID: op.WalletAssetID, Amount: tokenCoins(op.Amount, op.TokenDecimals),
				Unit: "coins", CreatedAt: op.CreatedAt})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt.Before(rows[j].CreatedAt) })
	return rows
}

// markSourceBalances reads the source wallet balance of every ended supply
// not yet marked, and marks it once a read succeeded with the wallet
// reporting it was synced before and after, and the new balance is in
// place. The operations are loaded before the reads, so each read starts
// after its supply ended. A supply not marked is tried again on the next
// refresh.
func (e *rheaEngine) markSourceBalances() {
	if e.c == nil {
		return
	}
	ops, err := e.db.RheaOps()
	if err != nil {
		e.log.Errorf("Error loading lending operations: %v", err)
		return
	}
	ids := e.idSet()
	read := make(map[uint32]bool) // asset ID -> read in this pass
	for _, op := range ops {
		if op.Kind != db.RheaOpSupply || !ids[op.Identity] || opOpen(op) || op.SourceBalanceRead {
			continue
		}
		ok, tried := read[op.WalletAssetID]
		if !tried {
			ok = e.readSourceBalance(op.WalletAssetID)
			read[op.WalletAssetID] = ok
		}
		if !ok {
			continue
		}
		if err := e.markSourceBalanceRead(op.ID); err != nil {
			e.log.Errorf("Error marking the source balance of supply %s: %v", op.ID, err)
		}
	}
}

// readSourceBalance reads a wallet's balance, storing and announcing it,
// and reports whether the read succeeded with the wallet reporting it was
// synced before and after.
func (e *rheaEngine) readSourceBalance(assetID uint32) bool {
	w, found := e.c.wallet(assetID)
	if !found || !w.synced() {
		return false
	}
	if _, err := e.c.updateWalletBalance(w); err != nil {
		e.log.Meter("supply-balance:"+unbip(assetID), 10*time.Minute).Warnf("Error reading the %s balance after a supply: %v", unbip(assetID), err)
		return false
	}
	return w.synced()
}

// markSourceBalanceRead stores an ended supply's mark once. A dismissed
// supply is marked too, so it can't go through updateOp.
func (e *rheaEngine) markSourceBalanceRead(id string) error {
	e.opMtx.Lock()
	defer e.opMtx.Unlock()
	op, err := e.db.RheaOp(id)
	if err != nil {
		return err
	}
	if op.SourceBalanceRead || opOpen(op) {
		return nil
	}
	op.SourceBalanceRead = true
	return e.storeOp(op)
}

// RheaWithdrawResult is what a withdrawal took from the lending account, in
// token base units, once its exec is attributed from final receipts.
type RheaWithdrawResult struct {
	OpID string `json:"opID"`
	// Known is set once the exec's pool flows are attributed; the amounts
	// below are empty until then.
	Known bool `json:"known"`
	// Released is what left the pool: the withdrawal and the relayer fee's
	// own withdrawal. Fee is the relayer fee proved from receipts, empty
	// until it is.
	Released string `json:"released,omitempty"`
	Fee      string `json:"fee,omitempty"`
	// DrawnFromUnlent is the part of the transfer out that came from the
	// account's own balance, when the pool released less than was sent.
	DrawnFromUnlent string `json:"drawnFromUnlent,omitempty"`
	// Remaining is the latest settled lent balance, once a settled reading
	// covers the withdrawal: what the position holds as of RemainingAt, the
	// reading's block time, not what was left right after the withdrawal.
	// Later deposits and withdrawals change it. Empty until such a reading
	// exists.
	Remaining   string     `json:"remaining,omitempty"`
	RemainingAt *time.Time `json:"remainingAt,omitempty"`
}

// RheaWithdrawResult reports what a withdrawal took from the lending
// account, from stored records.
func (c *Core) RheaWithdrawResult(id string) (*RheaWithdrawResult, error) {
	e, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	op, err := e.db.RheaOp(id)
	if err != nil {
		return nil, err
	}
	if op.Kind != db.RheaOpWithdraw {
		return nil, errors.New("not a withdrawal")
	}
	res := &RheaWithdrawResult{OpID: op.ID}
	if !op.PoolFlowsKnown || op.State == db.RheaStateNotExecuted {
		return res, nil
	}
	readings, err := e.db.RheaReadings()
	if err != nil {
		return nil, err
	}
	// pt is the last settled reading of the withdrawal's position.
	var pt *db.RheaReadingPoint
	for _, r := range readings {
		if r.AccountManager == op.AccountManager && r.MCA == op.MCA && r.Token == op.TokenID {
			pt = r.LastSettled
		}
	}
	extra, ok := opExtraDecimals(op, pt)
	if !ok {
		return res, nil
	}
	released := new(big.Int)
	for _, f := range op.PoolFlows {
		if f.Deposit {
			continue
		}
		v, err := parseInternal(f.Internal)
		if err != nil {
			return nil, err
		}
		released.Add(released, v)
	}
	res.Known = true
	res.Released = rhea.FromInternal(released, extra).String()
	// The fee is the one proved from receipts, unknown until then.
	res.Fee = op.Fees
	res.DrawnFromUnlent = op.DrawnFromAccount
	// The remaining balance comes only from a settled reading that covers
	// the exec's recorded movements.
	if top := opTopHeight(op); top > 0 && pt != nil && pt.Height >= top {
		if v, err := parseInternal(pt.Balance); err == nil {
			res.Remaining = rhea.FromInternal(v, extra).String()
			at := pt.Time
			res.RemainingAt = &at
		}
	}
	return res, nil
}

// opExtraDecimals is the market's extra decimals for scaling an operation's
// internal amounts: from the reading when there is one, else from the
// signed request.
func opExtraDecimals(op *RheaOp, pt *db.RheaReadingPoint) (uint8, bool) {
	if pt != nil {
		return pt.ExtraDecimals, true
	}
	if op.ExtraDecimals != nil {
		return *op.ExtraDecimals, true
	}
	return 0, false
}
