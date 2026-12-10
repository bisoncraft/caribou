// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package util

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	UnsupportedScriptError = ErrorKind("unsupported script type")
)

// Network flags passed to asset backends to signify which network to use.
type Network uint8

const (
	Mainnet Network = iota
	Testnet
	Regtest
)

// Simnet is an alias of Regtest.
const Simnet = Regtest

// String returns the string representation of a Network.
func (n Network) String() string {
	switch n {
	case Mainnet:
		return "mainnet"
	case Testnet:
		return "testnet"
	case Simnet:
		return "simnet"
	}
	return ""
}

// NetFromString returns the Network for the given network name.
func NetFromString(net string) (Network, error) {
	switch strings.ToLower(net) {
	case "mainnet":
		return Mainnet, nil
	case "testnet":
		return Testnet, nil
	case "regtest", "regnet", "simnet":
		return Simnet, nil
	}
	return 255, fmt.Errorf("unknown network %s", net)
}

// Asset is the configurable asset variables.
type Asset struct {
	ID         uint32   `json:"id"`
	Symbol     string   `json:"symbol"`
	Version    uint32   `json:"version"`
	MaxFeeRate uint64   `json:"maxFeeRate"`
	SwapConf   uint32   `json:"swapConf"`
	UnitInfo   UnitInfo `json:"unitInfo"`
}

// Denomination is a unit and its conversion factor.
type Denomination struct {
	Unit             string `json:"unit"`
	ConversionFactor uint64 `json:"conversionFactor"`
}

// UnitInfo conveys information about the units and available denominations for
// an asset.
type UnitInfo struct {
	// AtomicUnit is the name associated with the asset's integral unit of
	// measure, e.g. satoshis, atoms, gwei (for DEX purposes).
	AtomicUnit string `json:"atomicUnit"`
	// Conventional is the conventionally-used denomination.
	Conventional Denomination `json:"conventional"`
	// Alternatives lists additionally available Denominations, and can be
	// empty.
	Alternatives []Denomination `json:"denominations"`
	// FeeRateDenom is the denominator used for fee rates.
	FeeRateDenom string `json:"feeRateDenom"`
}

// ConventionalString converts the quantity to conventional units, and returns
// the formatted float string.
func (ui *UnitInfo) ConventionalString(v uint64) string {
	c := ui.Conventional.ConversionFactor
	prec := int(math.Round(math.Log10(float64(c)))) // Assumes integer powers of 10
	return strconv.FormatFloat(float64(v)/float64(c), 'f', prec, 64)
}

func trimTrailingZeros(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// FormatConventional formats the quantity to conventional units, and returns
// the formatted float string with the unit.
func (ui *UnitInfo) FormatConventional(v uint64) string {
	return fmt.Sprintf("%s %s", trimTrailingZeros(ui.ConventionalString(v)), ui.Conventional.Unit)
}

// FormatAtoms formats the atomic value as a string with units. The number is
// formatted with full precision. For small values, the value is formatted in
// atomic units, while for larger values the value is formatted in conventional
// units.
func (ui *UnitInfo) FormatAtoms(v uint64) string {
	const bestDisplayOrder = 1
	conv := float64(v) / float64(ui.Conventional.ConversionFactor)
	convDelta := uint(math.Abs(math.Floor(math.Log10(conv)) - bestDisplayOrder))
	atomicDelta := uint(math.Abs(math.Floor(math.Log10(float64(v))) - bestDisplayOrder))
	if convDelta <= atomicDelta {
		prec := int(math.Round(math.Log10(float64(ui.Conventional.ConversionFactor))))
		return fmt.Sprintf("%s %s", strconv.FormatFloat(conv, 'f', prec, 64), ui.Conventional.Unit)
	}
	return fmt.Sprintf("%d %s", v, ui.AtomicUnit)
}

func (ui *UnitInfo) FormatSignedAtoms(v int64, plusSign ...bool) string {
	if v >= 0 {
		if len(plusSign) > 0 && plusSign[0] {
			return "+" + ui.FormatAtoms(uint64(v))
		}
		return ui.FormatAtoms(uint64(v))
	}
	return "-" + ui.FormatAtoms(uint64(-v))
}

// AssetClass is the part of the portfolio an asset belongs to. Every
// registered asset has exactly one class, so class totals partition the
// portfolio and each asset has one class view to open. Properties that can
// combine (yield bearing, redeemable, wrapped) are not classes.
type AssetClass string

const (
	// AssetClassGold is tokenized physical gold, e.g. PAXG and XAUT.
	AssetClassGold AssetClass = "Gold"
	// AssetClassCash is fiat-pegged stablecoins, e.g. USDC and USDT.
	AssetClassCash AssetClass = "Cash"
	// AssetClassCoins is the native coin of each network, e.g. BTC and ETH,
	// and tokens that track no outside asset.
	AssetClassCoins AssetClass = "Coins"
	// AssetClassInvestments is tokenized stocks and funds.
	AssetClassInvestments AssetClass = "Investments"
)

// IsValid is true for the defined AssetClass constants.
func (c AssetClass) IsValid() bool {
	switch c {
	case AssetClassGold, AssetClassCash, AssetClassCoins, AssetClassInvestments:
		return true
	}
	return false
}

// Token is a generic representation of a token-type asset.
type Token struct {
	// NetworkID is the asset ID of the network (chain) this token lives on.
	NetworkID uint32 `json:"networkID"`
	// Name is the display name of the token asset.
	Name string `json:"name"`
	// AssetClass is the token's class. It is independent of the network's
	// class: a stablecoin on Ethereum is Cash, while ETH is Coins.
	AssetClass AssetClass `json:"assetClass"`
	// UnitInfo is the UnitInfo for the token.
	UnitInfo UnitInfo `json:"unitInfo"`
}

// IntDivUp divides two integers, rounding up, without using floating point
// conversion. This will panic if the denominator is zero, just like regular
// integer division. This function should be used instead of ad hoc solutions or
// being lazy with floating point math.
func IntDivUp(val, div int64) int64 {
	// https://github.com/rust-lang/rust/blob/343889b7234bf786e2bc673029467052f22fca08/library/core/src/num/uint_macros.rs#L2061
	q, rem := val/div, val%div
	if (rem > 0 && div > 0) || (rem < 0 && div < 0) {
		q++
	}
	return q
	// return (val + div - 1) / div
}
