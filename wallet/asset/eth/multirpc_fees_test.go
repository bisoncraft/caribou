//go:build !harness && !rpclive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package eth

import (
	"context"
	"math/big"
	"testing"

	"github.com/bisoncraft/caribou/util"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// addFakeProvider adds a provider to s backed by a new fake node that
// suggests tipGwei, and returns the provider.
func (s *testMultiRPC) addFakeProvider(t *testing.T, host string, tipGwei uint64) *provider {
	t.Helper()
	node := newFakeEthNode(s.m.chainID)
	node.tipCap = GweiToWei(tipGwei)
	srv := rpc.NewServer()
	if err := srv.RegisterName("eth", node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	rpcClient := rpc.DialInProc(srv)
	t.Cleanup(rpcClient.Close)
	p := &provider{
		host: host,
		ec:   &combinedRPCClient{Client: ethclient.NewClient(rpcClient), rpc: rpcClient},
		net:  util.Simnet,
		stop: func() {},
	}
	s.m.providers = append(s.m.providers, p)
	return p
}

// TestCurrentFeesTip checks that the tip currentFees returns is the median of
// the providers' suggestions, so no single provider sets it, and that it is
// lowered to maxTipCap.
func TestCurrentFeesTip(t *testing.T) {
	tipGwei := func(s *testMultiRPC) uint64 {
		t.Helper()
		_, tip, err := s.m.currentFees(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return WeiToGwei(tip)
	}

	t.Run("median of three", func(t *testing.T) {
		s := newTestMultiRPC(t) // suggests 3 gwei
		s.addFakeProvider(t, "b", 5)
		s.addFakeProvider(t, "hostile", 1_000_000)
		if got := tipGwei(s); got != 5 {
			t.Fatalf("tip = %d gwei, want the median 5", got)
		}
	})

	t.Run("lower middle of four", func(t *testing.T) {
		s := newTestMultiRPC(t) // suggests 3 gwei
		s.addFakeProvider(t, "b", 5)
		s.addFakeProvider(t, "c", 9)
		s.addFakeProvider(t, "hostile", 1_000_000)
		if got := tipGwei(s); got != 5 {
			t.Fatalf("tip = %d gwei, want the lower middle 5", got)
		}
	})

	t.Run("failed provider has no say", func(t *testing.T) {
		s := newTestMultiRPC(t) // suggests 3 gwei
		s.addFakeProvider(t, "b", 4)
		s.addFakeProvider(t, "hostile", 1_000_000).setFailed()
		if got := tipGwei(s); got != 3 {
			t.Fatalf("tip = %d gwei, want 3, the lower middle of the two healthy providers", got)
		}
	})

	t.Run("lowered to the maximum", func(t *testing.T) {
		s := newTestMultiRPC(t)
		s.node.tipCap = GweiToWei(500)
		s.m.maxTipCap = GweiToWei(100)
		if got := tipGwei(s); got != 100 {
			t.Fatalf("tip = %d gwei, want the maximum 100", got)
		}
	})

	t.Run("below the maximum is kept", func(t *testing.T) {
		s := newTestMultiRPC(t) // suggests 3 gwei
		s.m.maxTipCap = GweiToWei(100)
		if got := tipGwei(s); got != 3 {
			t.Fatalf("tip = %d gwei, want 3", got)
		}
	})
}

// TestTxOptsMaxTxFee checks that txOpts refuses a transaction whose gas limit
// at its max fee rate could pay more than maxTxFee.
func TestTxOptsMaxTxFee(t *testing.T) {
	s := newTestMultiRPC(t)
	s.m.maxTxFee = GweiToWei(21_000 * 100) // 21,000 gas at 100 gwei
	tip := GweiToWei(2)

	if _, err := s.m.txOpts(context.Background(), 0, 21_000, GweiToWei(100), tip, big.NewInt(0)); err != nil {
		t.Fatalf("txOpts at the maximum: %v", err)
	}
	if _, err := s.m.txOpts(context.Background(), 0, 21_000, GweiToWei(101), tip, big.NewInt(0)); err == nil {
		t.Fatal("expected txOpts to refuse a max fee above the maximum")
	}
	if _, err := s.m.txOpts(context.Background(), 0, 21_001, GweiToWei(100), tip, big.NewInt(0)); err == nil {
		t.Fatal("expected txOpts to refuse a gas limit that takes the fee above the maximum")
	}
}
