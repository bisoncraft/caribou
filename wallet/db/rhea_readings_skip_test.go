// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package db

import (
	"path/filepath"
	"testing"

	"github.com/bisoncraft/caribou/util"
)

// TestRheaReadingsSkipUnreadable checks that a reading record that can't be
// decoded, or holds a null period, is skipped without failing the read.
func TestRheaReadingsSkipUnreadable(t *testing.T) {
	dbi, err := New(filepath.Join(t.TempDir(), "coredb"), util.StdOutLogger("db_TEST", util.LevelInfo))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbi.Close() })
	d := dbi.(*kvDB)
	good := &RheaReading{AccountManager: "am", MCA: "m", Token: "usdc",
		Periods: []*RheaPeriod{{ID: "p", StartHeight: 1, StartBalance: "0", StartShares: "0"}}}
	if err := d.StoreRheaReading(good); err != nil {
		t.Fatal(err)
	}
	raw := map[string]string{
		// A wrong field type.
		"am/m/usdt": `{"accountManager":"am","mca":"m","token":"usdt","last":"not an object"}`,
		// A null period.
		"am/m/wrap.near": `{"accountManager":"am","mca":"m","token":"wrap.near","periods":[null]}`,
	}
	for k, v := range raw {
		if err := d.rheaReadings.Set([]byte(k), append([]byte{rheaRecordVersion}, v...)); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := d.RheaReadings()
	if err != nil || len(rs) != 1 || rs[0].Token != "usdc" || len(rs[0].Periods) != 1 {
		t.Fatalf("readings %+v, %v", rs, err)
	}
	snap, err := d.RheaSnapshot()
	if err != nil || len(snap.Readings) != 1 {
		t.Fatalf("snapshot %+v, %v", snap, err)
	}
	// A fresh record replaces the damaged one under the same key.
	if err := d.StoreRheaReading(&RheaReading{AccountManager: "am", MCA: "m", Token: "usdt"}); err != nil {
		t.Fatal(err)
	}
	if rs, err = d.RheaReadings(); err != nil || len(rs) != 2 {
		t.Fatalf("after a fresh record: %+v, %v", rs, err)
	}
}
