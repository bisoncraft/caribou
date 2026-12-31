//go:build live

// Read-only comparison of RHEA's data service with archival chain state.
// Nothing is signed or submitted. Run with:
//
//	go test -tags live ./wallet/rhea -run TestLivePoolHistory -v
//
// One archival block about 25 days back is read, then each market's pool at
// that block. Each pool's balance per share is compared with the service's
// rows on either side of the block's time, interpolated on a log scale. The
// requests are spaced out: public archival endpoints rate-limit.

package rhea

import (
	"context"

	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"math"
	"testing"
	"time"
)

func TestLivePoolHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	pause := func() { time.Sleep(3 * time.Second) }
	hist := NewPoolHistoryClient(Mainnet.HistoryAPI, "")
	days := make(map[string][]*PoolDay)
	for _, m := range Mainnet.Markets {
		d, err := hist.Days(ctx, m.TokenID, 60)
		if err != nil {
			t.Fatalf("%s history: %v", m.Symbol, err)
		}
		days[m.TokenID] = d
		t.Logf("%s: %d rows, %s to %s", m.Symbol, len(d), d[0].Time.Format(time.RFC3339), d[len(d)-1].Time.Format(time.RFC3339))
		pause()
	}
	c := liveClient(t)
	final, err := c.FinalBlock(ctx)
	if err != nil {
		t.Fatalf("final block: %v", err)
	}
	pause()
	// At 0.6 s a block, about 25 days back.
	const back = 25 * 24 * 3600 * 10 / 6
	var past *blockAt
	for h := final.Height - back; h < final.Height-back+3; h++ {
		b, err := c.ArchivalBlockByHeight(ctx, h)
		pause()
		if err != nil {
			t.Logf("archival block %d: %v", h, err)
			continue
		}
		past = &blockAt{hash: b.Hash, height: b.Height, time: b.Timestamp.UTC()}
		break
	}
	if past == nil {
		t.Fatalf("no archival block read")
	}
	t.Logf("final block %d at %s; archival block %d at %s", final.Height, final.Timestamp.UTC().Format(time.RFC3339), past.height, past.time.Format(time.RFC3339))
	r := NewReader(archivalViewer{c}, Mainnet)
	for _, m := range Mainnet.Markets {
		a, at, err := r.Asset(ctx, m.TokenID, past.hash)
		pause()
		if err != nil {
			t.Errorf("%s pool at block %d: %v", m.Symbol, past.height, err)
			continue
		}
		if at.Hash != past.hash {
			t.Errorf("%s read at %s", m.Symbol, at.Hash)
			continue
		}
		chain, _ := PricePerShare(a.Supplied.Balance, a.Supplied.Shares).Float64()
		for _, label := range []struct {
			name  string
			shift time.Duration
		}{{"times read as UTC", 0}, {"times read as +08:00", -8 * time.Hour}} {
			d := days[m.TokenID]
			i := 0
			for i+1 < len(d) && !d[i+1].Time.Add(label.shift).After(past.time) {
				i++
			}
			if i+1 >= len(d) || d[i].Time.Add(label.shift).After(past.time) {
				t.Errorf("%s: no rows around %s", m.Symbol, past.time)
				continue
			}
			p0, _ := PricePerShare(d[i].Balance, d[i].Shares).Float64()
			p1, _ := PricePerShare(d[i+1].Balance, d[i+1].Shares).Float64()
			t0, t1 := d[i].Time.Add(label.shift), d[i+1].Time.Add(label.shift)
			f := past.time.Sub(t0).Seconds() / t1.Sub(t0).Seconds()
			want := math.Exp(math.Log(p0) + f*math.Log(p1/p0))
			t.Logf("%s, %s: chain %.12g, rows %s %.12g and %s %.12g, interpolated %.12g; off by %.3g, the day's growth %.3g",
				m.Symbol, label.name, chain, t0.Format(time.RFC3339), p0, t1.Format(time.RFC3339), p1, want, chain/want-1, p1/p0-1)
		}
	}
}

type blockAt struct {
	hash   string
	height uint64
	time   time.Time
}

type archivalViewer struct{ *nearrpc.ViewClient }

func (v archivalViewer) CallFunction(ctx context.Context, contract, method string, args []byte, blockHash string) (*ViewResult, error) {
	res, err := v.ViewClient.ArchivalCallFunction(ctx, contract, method, args, blockHash)
	if err != nil {
		return nil, err
	}
	return &ViewResult{Result: res.Result, BlockHeight: res.BlockHeight, BlockHash: res.BlockHash}, nil
}
