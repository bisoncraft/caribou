// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/db"
)

// rheaAssetUnits looks up a wallet asset's units. Tests replace it.
var rheaAssetUnits = asset.UnitInfo

// stampDisplay sets the fields an operation carries for display: its
// outcome, its wallet-side amount in the wallet asset's atoms, and a recorded
// split's interest in token base units.
func stampDisplay(ops []*RheaOp) {
	for _, op := range ops {
		op.Outcome = op.DisplayOutcome()
		op.WalletAtoms = rheaWalletAtoms(op)
		op.InterestToken = rheaInterestToken(op)
		op.Direction = op.DisplayDirection()
	}
}

// rheaWalletAtoms is the leg's wallet-side amount in the wallet asset's
// atoms, rounded down: the amount a supply sent, or the amount a payout
// delivered once the service reports it. It is "" without a leg amount,
// without the service decimals stored at creation, or without the wallet
// asset's units: a scale is never guessed.
func rheaWalletAtoms(op *RheaOp) string {
	if op.Leg == nil || op.ServiceDecimals == nil {
		return ""
	}
	amount := op.Leg.AmountIn
	if op.Kind != db.RheaOpSupply {
		amount = op.Leg.Delivered
	}
	if amount == "" {
		return ""
	}
	return serviceToAtoms(amount, op.WalletAssetID, *op.ServiceDecimals)
}

// serviceToAtoms converts an amount in the swap service's units for an
// asset, at the given decimals, to the asset's atoms, rounded down, or ""
// when the asset's units aren't known or the amount doesn't convert.
func serviceToAtoms(amount string, assetID uint32, decimals uint8) string {
	ui, err := rheaAssetUnits(assetID)
	if err != nil {
		return ""
	}
	atoms, err := fromIntentsAmount(amount, &ui, int(decimals))
	if err != nil {
		return ""
	}
	return strconv.FormatUint(atoms, 10)
}

// rheaInterestToken is a withdrawal's recorded interest in token base
// units, or "" without a recorded split or without the extra decimals that
// scale it.
func rheaInterestToken(op *RheaOp) string {
	s := op.Split
	if !s.Recorded() || s.Interest == "" || op.ExtraDecimals == nil {
		return ""
	}
	v, ok := new(big.Int).SetString(s.Interest, 10)
	if !ok {
		return ""
	}
	return signedFromInternal(v, *op.ExtraDecimals).String()
}

// tokenCoins converts an amount in token base units to whole coins as a
// decimal string ("100", "100.5"), or "" without the decimals that scale it
// or without an amount.
func tokenCoins(amount string, decimals *uint8) string {
	if decimals == nil || amount == "" {
		return ""
	}
	v, ok := new(big.Int).SetString(amount, 10)
	if !ok || v.Sign() < 0 {
		return ""
	}
	s := new(big.Rat).SetFrac(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(*decimals)), nil)).FloatString(int(*decimals))
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// decimalsOf narrows a decimal count to the stored width, or nil when it
// doesn't fit.
func decimalsOf(d int) *uint8 {
	if d < 0 || d > math.MaxUint8 {
		return nil
	}
	v := uint8(d)
	return &v
}
