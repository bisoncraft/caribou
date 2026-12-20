// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA rate history storage: one row a day per market, as RHEA's data
// service reported the supply pool. Display data only: nothing here enters
// balances, the interest record or admission.

package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bisoncraft/caribou/util/kvstore"
)

const rheaPoolDaysTable = "rheaPoolDays"

// RheaPoolDay is a market's supply pool at one time of a UTC day, in
// Burrow's internal units, as RHEA's data service reported it.
type RheaPoolDay struct {
	Time    time.Time `json:"time"`
	Balance string    `json:"balance"`
	Shares  string    `json:"shares"`
}

func (p *RheaPoolDay) MarshalBinary() ([]byte, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("error encoding rhea pool day: %w", err)
	}
	return append([]byte{rheaRecordVersion}, b...), nil
}

func rheaPoolDayPrefix(token string) []byte {
	return []byte(token + "/")
}

func rheaPoolDayKey(token string, t time.Time) []byte {
	return append(rheaPoolDayPrefix(token), t.UTC().Format(time.DateOnly)...)
}

// StoreRheaPoolDays stores pool rows of a market token.
func (d *kvDB) StoreRheaPoolDays(token string, days []*RheaPoolDay) error {
	if token == "" {
		return errors.New("pool rows lack a token")
	}
	for _, p := range days {
		if err := d.rheaPoolDays.Set(rheaPoolDayKey(token, p.Time), p, kvstore.WithReplace()); err != nil {
			return err
		}
	}
	return nil
}

// RheaPoolDays returns the stored pool rows of a market token, oldest
// first. A row that doesn't decode is logged and skipped, as a missing day.
func (d *kvDB) RheaPoolDays(token string) ([]*RheaPoolDay, error) {
	var out []*RheaPoolDay
	err := d.rheaPoolDays.Iterate(rheaPoolDayPrefix(token), func(it kvstore.StoreIter) error {
		return it.V(func(v []byte) error {
			p := new(RheaPoolDay)
			if err := decodeRheaRecord(v, p); err != nil {
				k, kerr := it.K()
				if kerr != nil {
					return kerr
				}
				d.log.Errorf("Skipping the unreadable pool row %q: %v", k, err)
				return nil
			}
			out = append(out, p)
			return nil
		})
	})
	return out, err
}
