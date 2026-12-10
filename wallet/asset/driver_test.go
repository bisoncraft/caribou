// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package asset

import (
	"testing"

	"github.com/bisoncraft/caribou/util"
)

type tClassDriver struct {
	Driver
	info *WalletInfo
}

func (d *tClassDriver) Info() *WalletInfo { return d.info }

func requirePanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", name)
		}
	}()
	f()
}

// TestRegisterAssetClass checks that an asset cannot be registered without a
// valid AssetClass.
func TestRegisterAssetClass(t *testing.T) {
	const netID, tokenID = 990001, 990002
	ui := util.UnitInfo{Conventional: util.Denomination{ConversionFactor: 1e8}}
	defer func() {
		driversMtx.Lock()
		delete(drivers, netID)
		delete(tokens, tokenID)
		driversMtx.Unlock()
	}()

	for _, class := range []util.AssetClass{"", "gold", "Coin"} {
		requirePanic(t, "driver class "+string(class), func() {
			Register(netID, &tClassDriver{info: &WalletInfo{UnitInfo: ui, AssetClass: class}}, true)
		})
	}
	Register(netID, &tClassDriver{info: &WalletInfo{UnitInfo: ui, AssetClass: util.AssetClassCoins}}, true)

	for _, class := range []util.AssetClass{"", "cash"} {
		requirePanic(t, "token class "+string(class), func() {
			RegisterToken(tokenID, &util.Token{NetworkID: netID, UnitInfo: ui, AssetClass: class}, &WalletDefinition{}, nil, true)
		})
	}
	RegisterToken(tokenID, &util.Token{NetworkID: netID, UnitInfo: ui, AssetClass: util.AssetClassCash}, &WalletDefinition{}, nil, true)
	if ti := TokenInfo(tokenID); ti == nil || ti.AssetClass != util.AssetClassCash {
		t.Fatalf("registered token class not kept: %+v", ti)
	}
}
