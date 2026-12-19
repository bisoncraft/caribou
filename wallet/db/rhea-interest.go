// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA interest record storage: the pool flows and interest split carried
// on operation records, the counting periods interest is measured over, the
// latest readings of each lending position, the restore lookup flag, and the
// revision counter every lending store advances.

package db

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bisoncraft/caribou/util/kvstore"
)

const (
	rheaReadingsTable = "rheaReadings"
)

// app table keys for lending.
var (
	rheaLookupKey   = []byte("rheaLookup")
	rheaRevisionKey = []byte("rheaRevision")
)

// RheaPoolFlow is one Burrow deposit or withdraw_succeeded event of a
// recorded operation, for the operation's MCA and token, in Burrow internal
// units, at the height of the block holding the receipt that logged it. Key
// identifies the event (see RheaPoolFlowKey), so evidence seen twice counts
// once. A release's DebitHeight is the height of its withdraw_started, where
// Burrow lowered the supplied balance, a block or more below the success:
// zero when no single start height matches it, and on records from before it
// was kept. Height stays the evidence for the share check and interest.
type RheaPoolFlow struct {
	Key       string `json:"key"`
	ReceiptID string `json:"receiptID"`
	Token     string `json:"token"`
	Account   string `json:"account"`
	// Deposit is set for a deposit into the pool; otherwise the flow is a
	// release out of it.
	Deposit   bool   `json:"deposit"`
	Internal  string `json:"internal"`
	BlockHash string `json:"blockHash"`
	Height    uint64 `json:"height"`
	// DebitHeight is a release's start height, or zero.
	DebitHeight uint64 `json:"debitHeight,omitempty"`
}

// RheaPoolFlowKey is a pool flow's identity: the receipt that logged the
// event, the log's position in it, the item's position in the event's data,
// the token, and the account.
func RheaPoolFlowKey(receiptID string, logIndex, itemIndex int, token, account string) string {
	return fmt.Sprintf("pool/%s/%d/%d/%s/%s", receiptID, logIndex, itemIndex, token, account)
}

// RheaInterestSplit divides a withdrawal into interest and the money put
// in, interest first. It is an allocation based on what had been earned
// just before the withdrawal, not a measurement of the withdrawn units.
//
// The fields up to Earned are stored when the withdrawal is signed, from
// the last settled reading before it; the rest when its release is
// attributed. Unknown is set, with the reason, when no usable reading or
// period existed at signing; the split is then unknown, not zero.
type RheaInterestSplit struct {
	PeriodID      string `json:"periodID,omitempty"`
	ReadingHeight uint64 `json:"readingHeight,omitempty"`
	// Earned is the interest earned in the period at the reading, in
	// internal units, before anything was split out. It can be negative.
	Earned  string `json:"earned,omitempty"`
	Unknown string `json:"unknown,omitempty"`
	// Released is everything the withdrawal released from the pool, the
	// relayer fee included; Interest is min(Released, max(0, Earned - the
	// interest other withdrawals of the period had recorded))
	// and Principal the rest. All internal units, set once, at attribution,
	// so the withdrawals of a period never split out more than it earned,
	// in whatever order they are attributed.
	Released  string     `json:"released,omitempty"`
	Interest  string     `json:"interest,omitempty"`
	Principal string     `json:"principal,omitempty"`
	SplitAt   *time.Time `json:"splitAt,omitempty"`
}

// Recorded reports whether the split was recorded at attribution.
func (s *RheaInterestSplit) Recorded() bool {
	return s != nil && s.SplitAt != nil
}

// Counting period start reasons (RheaPeriod.Reason).
const (
	// RheaPeriodFirstDeposit: the MCA was created by a recorded supply; the
	// period starts at zero, before that deposit.
	RheaPeriodFirstDeposit = "first_deposit"
	// RheaPeriodFound: the position was first read with money already in
	// it, as after a seed restore.
	RheaPeriodFound = "found"
	// RheaPeriodRestarted: activity the wallet could not match ended the
	// previous period.
	RheaPeriodRestarted = "restarted"
)

// RheaPeriod is a span over which interest on one lending position (account
// manager, MCA and token) is measured. Interest in a period at a settled
// reading is
//
//	balance at the reading - StartBalance + releases - deposits
//
// over the pool flows above StartHeight and at or below the reading's. An
// ended period keeps its final interest and is never recomputed from newer
// readings. Amounts are Burrow internal units.
//
// Periods are kept inside the position's reading record (RheaReading), so a
// reading and the period change it causes are stored in one write.
type RheaPeriod struct {
	ID           string    `json:"id"`
	StartHeight  uint64    `json:"startHeight"`
	StartTime    time.Time `json:"startTime"`
	StartBalance string    `json:"startBalance"`
	StartShares  string    `json:"startShares"`
	Reason       string    `json:"reason"`
	// EndHeight and FinalInterest are set when the period ends: the height
	// of its last settled reading, and the interest at that reading. An
	// ended period with an empty FinalInterest has unknown interest, as a
	// damaged record leaves it.
	EndHeight     uint64    `json:"endHeight,omitempty"`
	FinalInterest string    `json:"finalInterest,omitempty"`
	Ended         bool      `json:"ended,omitempty"`
	EndReason     string    `json:"endReason,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// RheaReadingPoint is one read of a lending position at one final block.
// Amounts are Burrow internal units except Plain, the MCA's own token
// balance in token base units. Every field comes from the same block.
type RheaReadingPoint struct {
	Height     uint64    `json:"height"`
	Hash       string    `json:"hash"`
	Time       time.Time `json:"time"`
	Balance    string    `json:"balance"`
	Shares     string    `json:"shares"`
	Collateral string    `json:"collateral"`
	Debt       string    `json:"debt"`
	Plain      string    `json:"plain"`
	// PoolBalance and PoolShares are the market's supplied pool at the
	// block: its share price, used to check share changes against the
	// recorded flows.
	PoolBalance string `json:"poolBalance"`
	PoolShares  string `json:"poolShares"`
	// ExtraDecimals scales internal units to token base units (internal =
	// token × 10^ExtraDecimals); Decimals is the token's own.
	ExtraDecimals uint8 `json:"extraDecimals"`
	Decimals      uint8 `json:"decimals"`
	// ForeignNonce is one above the highest nonce of a foreign exec (one
	// this installation recorded no operation for) known at the read, or
	// zero with none. A change between two readings is activity the wallet
	// can't match.
	ForeignNonce uint64 `json:"foreignNonce,omitempty"`
	// Unlisted names assets outside the market allowlist that the account
	// supplies, holds as collateral or owes at the block. The account's
	// lending value can't be worked out while any is present.
	Unlisted []string `json:"unlisted,omitempty"`
	// FetchStart is the local wall-clock time the request for the block
	// started, when known: an operation that ended earlier is covered by
	// the block if its movements are.
	FetchStart time.Time `json:"fetchStart,omitempty"`
	// ReadAt is the local time of the read.
	ReadAt time.Time `json:"readAt"`
}

// RheaReading is what the wallet has read of one lending position: the
// latest read, and the latest settled read (no operation open, the nonce
// checkpoint at the account's nonce, and at or above the height of every
// receipt recorded for the account). Error is the reason the last attempt
// failed, cleared by a successful read at least as new. Periods are the
// position's counting periods in start order, stored with the reading that
// changed them.
type RheaReading struct {
	AccountManager string            `json:"accountManager"`
	MCA            string            `json:"mca"`
	Token          string            `json:"token"`
	Last           *RheaReadingPoint `json:"last,omitempty"`
	LastSettled    *RheaReadingPoint `json:"lastSettled,omitempty"`
	Periods        []*RheaPeriod     `json:"periods,omitempty"`
	Error          string            `json:"error,omitempty"`
	ErrorAt        *time.Time        `json:"errorAt,omitempty"`
	UpdatedAt      time.Time         `json:"updatedAt"`
}

// MarshalBinary encodes the stored record: version(1) || JSON.
func (r *RheaReading) MarshalBinary() ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("error encoding rhea reading: %w", err)
	}
	return append([]byte{rheaRecordVersion}, b...), nil
}

// Restore lookup statuses (RheaLookup.Status).
const (
	RheaLookupPending     = "pending"
	RheaLookupMultiple    = "multiple"
	RheaLookupUnavailable = "unavailable"
)

// RheaLookup is the restore lookup flag. Pending is set when the wallet was
// initialized from a restored seed and cleared once the lookup has found the
// account, or established that there is none. A missing record means no
// lookup.
type RheaLookup struct {
	Pending bool `json:"pending"`
	// Status is the last outcome while pending: RheaLookupPending before
	// the first attempt, RheaLookupMultiple when more than one account was
	// found, RheaLookupUnavailable when the attempt could not finish.
	Status    string    `json:"status,omitempty"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func rheaPositionKey(am, mca, token string) []byte {
	return []byte(am + "/" + mca + "/" + token)
}

// bumpRheaRevision advances the lending revision. Callers hold d.rheaMtx.
func (d *kvDB) bumpRheaRevision() error {
	rev, err := d.rheaRevision()
	if err != nil {
		return err
	}
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, rev+1)
	return d.app.Set(rheaRevisionKey, b, kvstore.WithReplace())
}

func (d *kvDB) rheaRevision() (uint64, error) {
	b, err := d.app.Get(rheaRevisionKey)
	if err != nil {
		if errors.Is(err, kvstore.ErrKeyNotFound) {
			return 0, nil
		}
		return 0, err
	}
	if len(b) != 8 {
		return 0, fmt.Errorf("stored lending revision is %d bytes, not 8", len(b))
	}
	return binary.BigEndian.Uint64(b), nil
}

// RheaRevision returns the lending revision: a counter every store of a
// lending operation, account record, reading or lookup flag advances
// before it writes, so a reader can tell a newer lending state from an
// older one.
func (d *kvDB) RheaRevision() (uint64, error) {
	d.rheaMtx.Lock()
	defer d.rheaMtx.Unlock()
	return d.rheaRevision()
}

// StoreRheaReading stores the reading record of a lending position,
// replacing any existing one.
func (d *kvDB) StoreRheaReading(r *RheaReading) error {
	if r.MCA == "" || r.Token == "" {
		return errors.New("reading lacks an MCA or token")
	}
	r.UpdatedAt = time.Now()
	d.rheaMtx.Lock()
	defer d.rheaMtx.Unlock()
	if err := d.bumpRheaRevision(); err != nil {
		return err
	}
	return d.rheaReadings.Set(rheaPositionKey(r.AccountManager, r.MCA, r.Token), r, kvstore.WithReplace())
}

// RheaReadings returns every stored reading record.
func (d *kvDB) RheaReadings() ([]*RheaReading, error) {
	return d.rheaReadingsAll()
}

// rheaReadingsAll returns every reading record that decodes. A record that
// doesn't decode, or holds a null period, is logged and skipped: its
// position counts as not read yet, and the next reading stores a fresh
// record under the same key. Errors from the iteration itself are returned,
// since a later try can work.
func (d *kvDB) rheaReadingsAll() ([]*RheaReading, error) {
	var out []*RheaReading
	err := d.rheaReadings.Iterate(nil, func(it kvstore.StoreIter) error {
		return it.V(func(v []byte) error {
			r := new(RheaReading)
			bad := decodeRheaRecord(v, r)
			if bad == nil {
				for _, p := range r.Periods {
					if p == nil {
						bad = errors.New("null counting period")
						break
					}
				}
			}
			if bad != nil {
				k, err := it.K()
				if err != nil {
					return err
				}
				d.log.Errorf("Skipping the unreadable lending reading record %q: %v", k, bad)
				return nil
			}
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

// SetRheaLookup stores the restore lookup flag; nil removes it.
func (d *kvDB) SetRheaLookup(l *RheaLookup) error {
	d.rheaMtx.Lock()
	defer d.rheaMtx.Unlock()
	if err := d.bumpRheaRevision(); err != nil {
		return err
	}
	if l == nil {
		return deleteIfExists(d.app, rheaLookupKey)
	}
	l.UpdatedAt = time.Now()
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return d.app.Set(rheaLookupKey, b, kvstore.WithReplace())
}

// RheaSnapshot is every stored lending record, read at one revision.
type RheaSnapshot struct {
	Revision uint64
	// Ops is every operation, newest first.
	Ops      []*RheaOp
	Accounts []*RheaAccount
	Readings []*RheaReading
	Lookup   *RheaLookup
}

// RheaSnapshot reads the lending revision, every operation, account
// record and reading record, and the lookup flag under the lock every
// lending store holds, so they belong to one revision.
func (d *kvDB) RheaSnapshot() (*RheaSnapshot, error) {
	d.rheaMtx.Lock()
	defer d.rheaMtx.Unlock()
	var s RheaSnapshot
	var err error
	if s.Revision, err = d.rheaRevision(); err != nil {
		return nil, err
	}
	if s.Ops, err = d.RheaOps(); err != nil {
		return nil, err
	}
	if s.Accounts, err = d.rheaAccountsAll(); err != nil {
		return nil, err
	}
	if s.Readings, err = d.rheaReadingsAll(); err != nil {
		return nil, err
	}
	if s.Lookup, err = d.RheaLookup(); err != nil {
		return nil, err
	}
	return &s, nil
}

// RheaLookup returns the restore lookup flag, or nil when none is stored.
func (d *kvDB) RheaLookup() (*RheaLookup, error) {
	b, err := d.app.Get(rheaLookupKey)
	if err != nil {
		if errors.Is(err, kvstore.ErrKeyNotFound) {
			return nil, nil
		}
		return nil, err
	}
	l := new(RheaLookup)
	if err := json.Unmarshal(b, l); err != nil {
		return nil, fmt.Errorf("error decoding the lending lookup flag: %w", err)
	}
	return l, nil
}
