// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"encoding/hex"
	"fmt"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/txdb"
	"github.com/decred/dcrd/hdkeychain/v3"
)

const (
	// hdKeyPurposeMulti is the BIP-43 purpose field for multisig keys.
	hdKeyPurposeMulti uint32 = hdkeychain.HardenedKeyStart + 0x6D756C74 // ASCII "mult"
)

// WalletForm is information necessary to create a new exchange wallet.
// The ConfigText, if provided, will be parsed for wallet connection settings.
type WalletForm struct {
	AssetID uint32
	Config  map[string]string
	Type    string
}

// WalletBalance is an exchange wallet's balance which includes various locked
// amounts in addition to other balance details stored in db. ContractLocked is
// not included in the Locked field of the embedded asset.Balance since it
// corresponds to outputs that are foreign to the wallet, i.e. only spendable
// by externally-crafted transactions.
type WalletBalance struct {
	*db.Balance
	// ContractLocked is the total amount of funds locked in unspent (i.e.
	// unredeemed / unrefunded) swap contracts. This amount is NOT included in
	// the db.Balance.
	ContractLocked uint64 `json:"contractlocked"`
}

// WalletState is the current status of an exchange wallet.
type WalletState struct {
	Symbol         string                             `json:"symbol"`
	AssetID        uint32                             `json:"assetID"`
	Version        uint32                             `json:"version"`
	WalletType     string                             `json:"type"`
	Class          asset.BlockchainClass              `json:"class"`
	Traits         asset.WalletTrait                  `json:"traits"`
	Open           bool                               `json:"open"`
	Running        bool                               `json:"running"`
	Balance        *WalletBalance                     `json:"balance"`
	Address        string                             `json:"address"`
	Encrypted      bool                               `json:"encrypted"`
	PeerCount      uint32                             `json:"peerCount"`
	Synced         bool                               `json:"synced"`
	SyncProgress   float32                            `json:"syncProgress"`
	SyncStatus     *asset.SyncStatus                  `json:"syncStatus"`
	Disabled       bool                               `json:"disabled"`
	BridgeApproved map[string]asset.ApprovalStatus    `json:"bridgeApproved"`
	PendingTxs     map[string]*txdb.WalletTransaction `json:"pendingTxs"`
	// Trustline is set only for token wallets whose token needs an explicit
	// opt-in before the account can receive it (asset.TrustlineEstablisher).
	// Changes arrive as a "trustline" wallet note carrying the new state.
	Trustline *asset.TrustlineState `json:"trustline,omitempty"`
	// MinDeposit is the smallest first deposit that creates the account on
	// the ledger, for wallets that implement asset.MinimumDepositer. Zero
	// for every other wallet.
	MinDeposit uint64 `json:"minDeposit,omitempty"`
	// BalanceWarning is set while a wallet that implements
	// asset.BalanceWarner reports that its balance can be missing funds.
	// Changes arrive as a "balanceWarning" wallet note carrying the new
	// warning, null when it has ended.
	BalanceWarning *asset.BalanceWarning `json:"balanceWarning,omitempty"`
}

// FeeState is an on-demand estimate of the current network fee rate and the
// fee for a standard send, returned by Core.WalletFeeState. It is computed when
// requested rather than cached on the wallet.
type FeeState struct {
	Rate    uint64 `json:"rate"`
	Send    uint64 `json:"send"`
	StampMS int64  `json:"stampMS"`
}

// SendFeeEstimate is the result of estimating the network fee for a send,
// returned by Core.EstimateSendTxFee. Fee is the total fee at FeeRate, computed
// against the wallet's actual funds where possible. The front end submits
// FeeRate to Send so the rate the user approved is the rate that is charged. For
// account/EVM assets the wallet computes its own rate or fee cap, so FeeRate is
// informational and ignored by the send.
type SendFeeEstimate struct {
	Fee          uint64 `json:"fee"`
	FeeRate      uint64 `json:"feeRate"`
	ValidAddress bool   `json:"validAddress"`
}

// BridgeFeesAndLimits contains the fees and limits for a bridge operation.
type BridgeFeesAndLimits struct {
	Fees      map[uint32]uint64 `json:"fees"`
	MinLimit  uint64            `json:"minLimit"`
	MaxLimit  uint64            `json:"maxLimit"`
	HasLimits bool              `json:"hasLimits"`
}

// User is information about the user's wallets.
type User struct {
	Initialized        bool                       `json:"inited"`
	SeedGenerationTime uint64                     `json:"seedgentime"`
	Assets             map[uint32]*SupportedAsset `json:"assets"`
	FiatRates          map[uint32]float64         `json:"fiatRates"`
	// TickerRates is the fiat rate for each ticker group, keyed by the
	// normalized ticker (see SupportedAsset.TickerGroup). Variants of a group
	// share an economic value, so their per-asset rates are collapsed into one
	// entry; the front end uses it to price ticker-aggregated balances without
	// having to pick a representative asset ID.
	TickerRates map[string]float64          `json:"tickerRates"`
	Net         util.Network                `json:"net"`
	Actions     []*asset.ActionRequiredNote `json:"actions,omitempty"`
	// Lending is the wallet balances paired with the lending summary, read
	// from local records (see Core.RheaPortfolio). It is nil for a wallet
	// that has never used lending, and set with LendingError when the
	// lending records could not be read.
	Lending *RheaPortfolio `json:"lending,omitempty"`
}

// SupportedAsset is data about an asset and possibly the wallet associated
// with it.
type SupportedAsset struct {
	ID     uint32       `json:"id"`
	Symbol string       `json:"symbol"`
	Name   string       `json:"name"`
	Wallet *WalletState `json:"wallet"`
	// Info is only populated for base chain assets. One of either Info or
	// Token will be populated.
	Info *asset.WalletInfo `json:"info"`
	// Token is only populated for token assets.
	Token    *asset.Token  `json:"token"`
	UnitInfo util.UnitInfo `json:"unitInfo"`
	// TickerGroup is the normalized ticker that groups this asset with its
	// deployments on other networks (e.g. USDC on Ethereum and Polygon), with
	// wrapped natives folded onto their base asset (WETH->ETH). It is the key
	// for ticker-scoped transaction history.
	TickerGroup string `json:"tickerGroup"`
	// AssetClass is the asset's class, from Info for a base chain asset and
	// from Token for a token. Every member of a ticker group has the same
	// class.
	AssetClass util.AssetClass `json:"assetClass"`
}

// MiniOrder is minimal information about an order in a market's order book.
// Replaced MiniOrder, which had a float Qty in conventional units.
type MiniOrder struct {
	Qty       float64 `json:"qty"`
	QtyAtomic uint64  `json:"qtyAtomic"`
	Rate      float64 `json:"rate"`
	MsgRate   uint64  `json:"msgRate"`
	Epoch     uint64  `json:"epoch,omitempty"`
	Sell      bool    `json:"sell"`
	Token     string  `json:"token"`
}

// coinIDString converts a coin ID to a human-readable string. If an error is
// encountered the value starting with "<invalid coin>:" prefix is returned.
func coinIDString(assetID uint32, coinID []byte) string {
	coinStr, err := asset.DecodeCoinID(assetID, coinID)
	if err != nil {
		// Logging error here with fmt.Printf is better than dropping it. It's not
		// worth polluting this func signature passing in logger because it is used
		// a lot in many places.
		fmt.Printf("invalid coin ID %x for asset %d -> %s: %v\n", coinID, assetID, unbip(assetID), err)

		return "<invalid coin>:" + hex.EncodeToString(coinID)
	}
	return coinStr
}

// assetMap tracks a series of assets and provides methods for registering an
// asset and merging with another assetMap.
type assetMap map[uint32]struct{}

// count registers a new asset.
func (c assetMap) count(assetID uint32) {
	c[assetID] = struct{}{}
}

// merge merges the entries of another assetMap.
func (c assetMap) merge(other assetMap) {
	for assetID := range other {
		c[assetID] = struct{}{}
	}
}
