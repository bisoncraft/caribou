// Copyright 2026 The Caribou Developers.
// Use of this source code is governed by an ISC license that can be found in
// the LICENSE file.

package dash

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/wire"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/asset/dash/masternode"
	"github.com/bisoncraft/caribou/wallet/utxowallet/electrum"
)

// infoChain answers protx.info with a fixed reply, at a tip that matches it.
type infoChain struct {
	chainStub
	tip   int32
	info  *electrum.ProTxInfo
	err   error
	calls int
}

func (c *infoChain) Tip() int32 { return c.tip }
func (c *infoChain) ProTxInfo(context.Context, chainhash.Hash) (*electrum.ProTxInfo, error) {
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	cp := *c.info
	return &cp, nil
}
func (c *infoChain) HeaderByHeight(int32) *wire.BlockHeader { return nil }

func loadProTxInfo(t *testing.T, name string) *electrum.ProTxInfo {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("masternode", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var info electrum.ProTxInfo
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	return &info
}

// ownerWallet is a wallet whose Manager holds the registration vector, with the
// chain answering for it.
func ownerWallet(t *testing.T, chain *infoChain) (*dashWallet, string, int64) {
	t.Helper()
	dw := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	mgr, amount := stakedManager(t, chain, seqKeys{})
	dw.mn.Store(mgr)
	return dw, chain.info.ProTxHash, amount
}

func newInfoChain(t *testing.T, name string) *infoChain {
	return &infoChain{tip: 910, info: loadProTxInfo(t, name)}
}

// Server data never becomes known keys: the known keys are the registration's
// whatever the server says, and the reported keys are marked as known only when
// both the operator key and the voting address match.
func TestMasternodeStatusKeys(t *testing.T) {
	const otherAddr = "ySkrz68ugbp6ny9JmMToJE9E2AeqnV4xnd"
	tests := []struct {
		name      string
		mutate    func(*electrum.ProTxInfo)
		wantKnown bool
		wantState string
	}{
		{"unchanged", func(*electrum.ProTxInfo) {}, true, "active"},
		{"voting address changed", func(i *electrum.ProTxInfo) { i.State.VotingAddress = otherAddr }, false, "active"},
		{"operator key changed", func(i *electrum.ProTxInfo) { i.State.PubKeyOperator = "00" + i.State.PubKeyOperator[2:] }, false, "active"},
		{"banned", func(i *electrum.ProTxInfo) { i.State.PoSeBanHeight = 900 }, true, "banned"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chain := newInfoChain(t, "protx_info_shared.json")
			dw, hash, _ := ownerWallet(t, chain)
			registered, err := dw.MasternodeStatus(t.Context(), hash)
			if err != nil {
				t.Fatal(err)
			}
			tt.mutate(chain.info)
			st, err := dw.MasternodeStatus(t.Context(), hash)
			if err != nil {
				t.Fatal(err)
			}
			if st.State != tt.wantState {
				t.Fatalf("state %q", st.State)
			}
			if st.ReportedKeysKnown != tt.wantKnown {
				t.Fatalf("reported keys known: %v", st.ReportedKeysKnown)
			}
			if len(st.KnownKeys) != 1 || *st.KnownKeys[0] != *registered.KnownKeys[0] {
				t.Fatalf("known keys followed the server: %+v", st.KnownKeys)
			}
			if st.ReportedKeys == nil || st.ReportedKeys.VotingAddress != chain.info.State.VotingAddress ||
				st.ReportedKeys.OperatorPubKey != chain.info.State.PubKeyOperator {
				t.Fatalf("reported keys %+v", st.ReportedKeys)
			}
			if st.LastPaidHeight != chain.info.State.LastPaidHeight {
				t.Fatalf("last paid %d", st.LastPaidHeight)
			}
		})
	}
}

// A server that cannot answer leaves the state unknown, never dissolved, and
// the registered data is still returned. A cancelled request is an error.
func TestMasternodeStatusServerFailure(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		tip  int32
		want string
	}{
		"unsupported": {err: electrum.ErrProTxUnsupported, tip: 910},
		"not found":   {err: electrum.ErrProTxNotFound, tip: 910},
		"stale":       {tip: 911},
	} {
		t.Run(name, func(t *testing.T) {
			chain := newInfoChain(t, "protx_info_shared.json")
			chain.err, chain.tip = tt.err, tt.tip
			dw, hash, amount := ownerWallet(t, chain)
			st, err := dw.MasternodeStatus(t.Context(), hash)
			if err != nil {
				t.Fatal(err)
			}
			if st.State != "unknown" || st.ReportError == "" || st.ReportedKeys != nil || st.ReportedKeysKnown {
				t.Fatalf("%+v", st)
			}
			if st.LastPaidHeight != -1 || len(st.KnownKeys) != 1 || int64(st.Staked) != amount {
				t.Fatalf("registered data missing: %+v", st)
			}
		})
	}
	// A reply that contradicts the registration is not taken, and not read as a
	// dissolution.
	chain := newInfoChain(t, "protx_info_shared.json")
	chain.info.CollateralIndex++
	dw, hash, _ := ownerWallet(t, chain)
	if st, err := dw.MasternodeStatus(t.Context(), hash); err != nil || st.State != "unknown" ||
		st.ReportError == "" || st.ReportedKeys != nil {
		t.Fatalf("%+v %v", st, err)
	}

	chain = newInfoChain(t, "protx_info_shared.json")
	dw, hash, _ = ownerWallet(t, chain)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	chain.err = ctx.Err()
	if _, err := dw.MasternodeStatus(ctx, hash); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled request returned %v", err)
	}
}

func TestMasternodeStatusInput(t *testing.T) {
	chain := newInfoChain(t, "protx_info_shared.json")
	dw, _, _ := ownerWallet(t, chain)
	if _, err := dw.MasternodeStatus(t.Context(), "zz"); err == nil {
		t.Fatal("a malformed hash")
	}
	if _, err := dw.MasternodeStatus(t.Context(), chainhash.Hash{1}.String()); !errors.Is(err, masternode.ErrUnknownMN) {
		t.Fatalf("an unknown masternode: %v", err)
	}
	if chain.calls != 0 {
		t.Fatalf("%d server calls for input that was refused", chain.calls)
	}
	// Without a Manager the methods return why.
	bare := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	why := errors.New("no protx")
	bare.mnErr.Store(&why)
	if _, err := bare.Masternodes(t.Context()); !errors.Is(err, why) {
		t.Fatalf("%v", err)
	}
	if _, err := bare.MasternodeStatus(t.Context(), chainhash.Hash{}.String()); !errors.Is(err, why) {
		t.Fatalf("%v", err)
	}
}

// Masternodes is the registered data and costs no server call.
func TestMasternodes(t *testing.T) {
	chain := newInfoChain(t, "protx_info_shared.json")
	dw, hash, amount := ownerWallet(t, chain)
	mns, err := dw.Masternodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(mns) != 1 || mns[0].ProTxHash != hash {
		t.Fatalf("%+v", mns)
	}
	mn := mns[0]
	if mn.Staked != uint64(amount) || mn.RegisteredHeight != 798 || mn.DissolvedHeight != 0 || len(mn.Shares) != 2 {
		t.Fatalf("%+v", mn)
	}
	if !mn.Shares[0].Own || mn.Shares[1].Own || mn.Shares[0].RefundScript == "" {
		t.Fatalf("shares %+v %+v", mn.Shares[0], mn.Shares[1])
	}
	if chain.calls != 0 {
		t.Fatalf("%d server calls", chain.calls)
	}
}

func TestMasternodeOwnerTrait(t *testing.T) {
	dw := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	if !asset.DetermineWalletTraits(dw).IsMasternodeOwner() {
		t.Fatal("the shared wallet is not a masternode owner")
	}
}

// A dissolved masternode is reported from the chain, without asking the server.
func TestMasternodeStatusDissolved(t *testing.T) {
	chain := newInfoChain(t, "protx_info_shared.json")
	dw := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	mgr, _ := stakedManagerWith(t, chain, seqKeys{}, &masternode.Spend{Height: 850})
	dw.mn.Store(mgr)
	st, err := dw.MasternodeStatus(t.Context(), chain.info.ProTxHash)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "dissolved" || st.DissolvedHeight != 850 || st.ReportedKeys != nil || chain.calls != 0 {
		t.Fatalf("%+v, %d server calls", st, chain.calls)
	}
}

// A dissolved masternode's shares are not staked: the list must add up to the
// balance, which leaves them out.
func TestMasternodesDissolvedIsNotStaked(t *testing.T) {
	chain := newInfoChain(t, "protx_info_shared.json")
	dw := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	mgr, _ := stakedManagerWith(t, chain, seqKeys{}, &masternode.Spend{Height: 850})
	dw.mn.Store(mgr)
	mns, err := dw.Masternodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(mns) != 1 || mns[0].DissolvedHeight != 850 || mns[0].Staked != 0 {
		t.Fatalf("%+v", mns)
	}
	if mgr.StakedAmount() != 0 {
		t.Fatal("the balance still counts it")
	}
}

// Owned is List for one masternode.
func TestManagerOwned(t *testing.T) {
	chain := newInfoChain(t, "protx_info_shared.json")
	dw, hash, _ := ownerWallet(t, chain)
	mgr := dw.mn.Load()
	h, err := chainhash.NewHashFromStr(hash)
	if err != nil {
		t.Fatal(err)
	}
	o, ok := mgr.Owned(*h)
	if !ok || o.MN.ProTxHash != *h || len(o.Shares) != 1 {
		t.Fatalf("%+v %v", o, ok)
	}
	if l := mgr.List(); len(l) != 1 || !reflect.DeepEqual(l[0], o) {
		t.Fatalf("list %+v, owned %+v", l, o)
	}
	// It is a copy.
	o.MN.Shares[0].Amount++
	if o2, _ := mgr.Owned(*h); o2.MN.Shares[0].Amount == o.MN.Shares[0].Amount {
		t.Fatal("Owned returned the stored masternode")
	}
	if _, ok := mgr.Owned(chainhash.Hash{1}); ok {
		t.Fatal("an unknown masternode was found")
	}
}

// Owned carries the dissolution, as a copy: changing it changes nothing stored.
func TestManagerOwnedDissolution(t *testing.T) {
	chain := newInfoChain(t, "protx_info_shared.json")
	dw := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	mgr, _ := stakedManagerWith(t, chain, seqKeys{}, &masternode.Spend{Height: 850})
	dw.mn.Store(mgr)
	h, err := chainhash.NewHashFromStr(chain.info.ProTxHash)
	if err != nil {
		t.Fatal(err)
	}
	o, ok := mgr.Owned(*h)
	if !ok || o.Dissolution == nil || o.Dissolution.Height != 850 {
		t.Fatalf("%+v %v", o, ok)
	}
	o.Dissolution.Height = 1
	if o2, _ := mgr.Owned(*h); o2.Dissolution == nil || o2.Dissolution.Height != 850 {
		t.Fatal("Owned returned the stored dissolution")
	}
}

// refusingChain refuses every history for its size and does not know the
// masternode. Its headers start above the registration, which is then final.
type refusingChain struct{ infoChain }

func (c *refusingChain) StartHeight() int32 { return 900 }
func (c *refusingChain) HeaderByHeight(int32) *wire.BlockHeader {
	return &wire.BlockHeader{}
}
func (c *refusingChain) GetHistory(context.Context, string) ([]electrum.HistoryEntry, error) {
	return nil, errors.New("history too large")
}

// A masternode the Manager marks as maybe dissolved is listed and reported as
// such, and stays staked.
func TestMasternodesMaybeDissolved(t *testing.T) {
	chain := &refusingChain{infoChain: *newInfoChain(t, "protx_info_shared.json")}
	chain.err = electrum.ErrProTxNotFound
	dw := openDashSharedWallet(&asset.WalletConfig{DataDir: t.TempDir()}, RegressionNetParams, util.Disabled)
	mgr, amount := stakedManager(t, chain, seqKeys{})
	dw.mn.Store(mgr)
	list := func() *asset.Masternode {
		t.Helper()
		mns, err := dw.Masternodes(t.Context())
		if err != nil || len(mns) != 1 {
			t.Fatalf("%v, %+v", err, mns)
		}
		return mns[0]
	}
	if list().MaybeDissolved {
		t.Fatal("marked before a refresh")
	}
	if err := mgr.Refresh(t.Context()); err == nil {
		t.Fatal("the refusal is hidden")
	}
	if mn := list(); !mn.MaybeDissolved || mn.Staked != uint64(amount) || mn.DissolvedHeight != 0 {
		t.Fatalf("%+v", mn)
	}
	st, err := dw.MasternodeStatus(t.Context(), chain.info.ProTxHash)
	if err != nil {
		t.Fatal(err)
	}
	if !st.MaybeDissolved || st.State != "unknown" {
		t.Fatalf("%+v", st)
	}
}
