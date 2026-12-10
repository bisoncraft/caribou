// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package importall_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/bisoncraft/caribou/util"
	_ "github.com/bisoncraft/caribou/wallet/asset/importall"
	"github.com/bisoncraft/caribou/wallet/core"

	// Networks not in the default importall set are registered here too, so
	// their classes are checked before they ship.
	_ "github.com/bisoncraft/caribou/wallet/asset/base"
	_ "github.com/bisoncraft/caribou/wallet/asset/hyperevm"
	_ "github.com/bisoncraft/caribou/wallet/asset/hyperliquid"
	_ "github.com/bisoncraft/caribou/wallet/asset/near"
)

// supportedAssets is the asset list the front end receives. Core's asset map
// reads only the asset package registry and the wallets map, so a zero Core
// with no wallets yields the full registry.
func supportedAssets() map[uint32]*core.SupportedAsset {
	return new(core.Core).SupportedAssets()
}

// TestAssetClasses checks every registered asset against the classification
// table: native assets are Coins, stablecoins are Cash and gold tokens are
// Gold. A token with no entry here fails the test, so a new token is
// classified on purpose. The Gold set is checked exactly, since the gold view
// lists the Gold assets and would be empty without them.
//
// Build-tagged assets (dcr, xmr) are registered through importall's tagged
// files, so they are checked only when the test runs with their tag.
func TestAssetClasses(t *testing.T) {
	tokenClasses := map[string]util.AssetClass{
		"usdc": util.AssetClassCash,
		"usdt": util.AssetClassCash,
		"paxg": util.AssetClassGold,
		"xaut": util.AssetClassGold,
		"link": util.AssetClassCoins,
	}
	wantGold := []string{"paxg.eth", "xaut.eth"}
	var gold []string
	assets := supportedAssets()
	if len(assets) == 0 {
		t.Fatal("no registered assets")
	}
	for assetID, a := range assets {
		if a.AssetClass == util.AssetClassGold {
			gold = append(gold, a.Symbol)
		}
		if a.Token == nil {
			if a.AssetClass != util.AssetClassCoins {
				t.Errorf("native asset %s (%d) has class %q, want %q", a.Symbol, assetID, a.AssetClass, util.AssetClassCoins)
			}
			continue
		}
		ticker, _, _ := strings.Cut(a.Symbol, ".")
		want, found := tokenClasses[ticker]
		if !found {
			t.Errorf("token %s (%d) has no entry in the classification table", a.Symbol, assetID)
			continue
		}
		if a.AssetClass != want {
			t.Errorf("token %s (%d) has class %q, want %q", a.Symbol, assetID, a.AssetClass, want)
		}
	}
	slices.Sort(gold)
	if !slices.Equal(gold, wantGold) {
		t.Errorf("Gold assets are %v, want %v", gold, wantGold)
	}
}

// TestTickerGroupAssetClass checks that the members of each ticker group
// share one class. The UI shows a ticker group as one asset, which can sit
// in only one class.
func TestTickerGroupAssetClass(t *testing.T) {
	type member struct {
		symbol string
		class  util.AssetClass
	}
	groups := make(map[string]member)
	for _, a := range supportedAssets() {
		if !a.AssetClass.IsValid() {
			t.Errorf("%s has invalid class %q", a.Symbol, a.AssetClass)
			continue
		}
		first, found := groups[a.TickerGroup]
		if !found {
			groups[a.TickerGroup] = member{a.Symbol, a.AssetClass}
			continue
		}
		if first.class != a.AssetClass {
			t.Errorf("ticker group %s: %s is %q but %s is %q",
				a.TickerGroup, first.symbol, first.class, a.Symbol, a.AssetClass)
		}
	}
	if len(groups) == 0 {
		t.Fatal("no registered assets")
	}
}
