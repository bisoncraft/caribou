// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package asset

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/bisoncraft/caribou/util"
)

// nettedToken is a Token with its available networks. Saving the valid
// networks enables filtering out tokens via the package's SetNetwork.
type nettedToken struct {
	*Token
	erc20NetAddrs map[util.Network]string
}

var (
	driversMtx sync.RWMutex
	drivers    = make(map[uint32]Driver)
	tokens     = make(map[uint32]*nettedToken)
)

// CreateWalletParams are the parameters for internal wallet creation. The
// Settings provided should be the same wallet configuration settings passed to
// OpenWallet.
type CreateWalletParams struct {
	Type     string
	Seed     []byte
	Pass     []byte
	Birthday uint64
	Settings map[string]string
	DataDir  string
	Net      util.Network
	Logger   util.Logger
	TorProxy string
}

// Driver is the interface required of all exchange wallets.
type Driver interface {
	Open(*WalletConfig, util.Logger, util.Network) (Wallet, error)
	DecodeCoinID(coinID []byte) (string, error)
	Info() *WalletInfo
}

// Creator defines methods for Drivers that will be called to initialize seeded
// wallets during CreateWallet. Only assets that provide seeded wallets need to
// implement Creator.
type Creator interface {
	Exists(walletType, dataDir string, settings map[string]string, net util.Network) (bool, error)
	// Create creates the wallet. The context bounds the work: a Create that
	// uses the network ends it and returns when the context is done. What an
	// interrupted Create leaves in the data directory must not prevent a
	// later Create.
	Create(context.Context, *CreateWalletParams) error
}

func withDriver(assetID uint32, f func(Driver) error) error {
	driversMtx.RLock()
	drv, ok := drivers[assetID]
	driversMtx.RUnlock()
	if !ok {
		return fmt.Errorf("asset: unknown driver asset %d", assetID)
	}

	return f(drv)
}

// Register should be called by the init function of an asset's package. It
// panics if the driver's WalletInfo lacks a conversion factor or a valid
// AssetClass.
func Register(assetID uint32, driver Driver, overwrite ...bool) {
	driversMtx.Lock()
	defer driversMtx.Unlock()

	if driver == nil {
		panic("asset: Register driver is nil")
	}
	if _, dup := drivers[assetID]; dup && !(len(overwrite) > 0 && overwrite[0]) {
		panic(fmt.Sprint("asset: Register called twice for asset driver ", assetID))
	}
	if driver.Info().UnitInfo.Conventional.ConversionFactor == 0 {
		panic(fmt.Sprint("asset: Registered driver doesn't have a conventional conversion factor set in the wallet info ", assetID))
	}
	if c := driver.Info().AssetClass; !c.IsValid() {
		panic(fmt.Sprintf("asset: Registered driver for asset %d has invalid asset class %q", assetID, c))
	}
	drivers[assetID] = driver
}

// RegisterToken should be called to register tokens. If no nets are specified
// the token will be registered for all networks. The user must invoke
// SetNetwork to enable net-based filtering of package function output. It
// panics if the token's network is not registered or the token lacks a valid
// AssetClass.
func RegisterToken(
	tokenID uint32,
	token *util.Token,
	walletDef *WalletDefinition,
	erc20NetAddrs map[util.Network]string,
	overwrite ...bool,
) {
	driversMtx.Lock()
	defer driversMtx.Unlock()
	if _, exists := tokens[tokenID]; exists && !(len(overwrite) > 0 && overwrite[0]) {
		panic(fmt.Sprintf("token %d already exists", tokenID))
	}
	_, exists := drivers[token.NetworkID]
	if !exists {
		panic(fmt.Sprintf("token %d's network asset %d isn't registered", tokenID, token.NetworkID))
	}
	if !token.AssetClass.IsValid() {
		panic(fmt.Sprintf("token %d has invalid asset class %q", tokenID, token.AssetClass))
	}
	tokens[tokenID] = &nettedToken{
		Token: &Token{
			Token:      token,
			Definition: walletDef,
			// ContractAddress specified in SetNetwork.
		},
		erc20NetAddrs: erc20NetAddrs,
	}
}

// WalletExists will be true if the specified wallet exists.
func WalletExists(assetID uint32, walletType, dataDir string, settings map[string]string, net util.Network) (exists bool, err error) {
	return exists, withDriver(assetID, func(drv Driver) error {
		creator, is := drv.(Creator)
		if !is {
			return fmt.Errorf("driver has no Exists method")
		}
		exists, err = creator.Exists(walletType, dataDir, settings, net)
		return err
	})
}

// CreateWallet creates a new wallet. Only use Create for seeded wallet types.
func CreateWallet(ctx context.Context, assetID uint32, seedParams *CreateWalletParams) error {
	return withDriver(assetID, func(drv Driver) error {
		creator, is := drv.(Creator)
		if !is {
			return fmt.Errorf("driver has no Create method")
		}
		return creator.Create(ctx, seedParams)
	})
}

// OpenWallet sets up the asset, returning the exchange wallet.
func OpenWallet(assetID uint32, cfg *WalletConfig, logger util.Logger, net util.Network) (w Wallet, err error) {
	return w, withDriver(assetID, func(drv Driver) error {
		w, err = drv.Open(cfg, logger, net)
		return err
	})
}

// DecodeCoinID creates a human-readable representation of a coin ID for a named
// asset with a corresponding driver registered with this package. For now,
// token id decoding is deferred to the parent asset.
func DecodeCoinID(assetID uint32, coinID []byte) (cid string, err error) {
	driversMtx.RLock()
	defer driversMtx.RUnlock()
	drv, ok := drivers[assetID]
	if ok {
		return drv.DecodeCoinID(coinID)
	}
	tkn, ok := tokens[assetID]
	if !ok {
		return "", fmt.Errorf("no driver or token info for asset %d (%s)", assetID, util.BipIDSymbol(assetID))
	}
	drv, ok = drivers[tkn.NetworkID]
	if ok {
		return drv.DecodeCoinID(coinID)
	}
	return "", fmt.Errorf("no %d (%s) network asset driver for token %d (%s)",
		tkn.NetworkID, util.BipIDSymbol(tkn.NetworkID), assetID, util.BipIDSymbol(assetID))
}

// A registered asset is information about a supported asset.
type RegisteredAsset struct {
	ID     uint32
	Symbol string
	Info   *WalletInfo
	Tokens map[uint32]*Token
}

// Assets returns a list of information about supported assets.
func Assets() map[uint32]*RegisteredAsset {
	driversMtx.RLock()
	defer driversMtx.RUnlock()
	assets := make(map[uint32]*RegisteredAsset, len(drivers))
	for assetID, driver := range drivers {
		assets[assetID] = &RegisteredAsset{
			ID:     assetID,
			Symbol: util.BipIDSymbol(assetID),
			Info:   driver.Info(),
		}
	}

	for tokenID, token := range tokens {
		network, found := assets[token.NetworkID]
		if !found {
			// should be impossible.
			fmt.Println("networkless token", tokenID, token.Name)
			continue
		}
		if network.Tokens == nil {
			network.Tokens = make(map[uint32]*Token, 1)
		}
		network.Tokens[tokenID] = token.Token
	}
	return assets
}

// Asset gets the RegisteredAsset for the specified asset ID. Asset is for
// base chain assets, not tokens.
func Asset(assetID uint32) *RegisteredAsset {
	driversMtx.RLock()
	defer driversMtx.RUnlock()
	drv := drivers[assetID]
	if drv == nil {
		return nil
	}
	ra := &RegisteredAsset{
		ID:     assetID,
		Symbol: util.BipIDSymbol(assetID),
		Info:   drv.Info(),
	}
	for tokenID, token := range tokens {
		if token.NetworkID == assetID {
			if ra.Tokens == nil {
				ra.Tokens = make(map[uint32]*Token, 1)
			}
			ra.Tokens[tokenID] = token.Token
		}
	}
	return ra
}

// TokenInfo returns *Token for a registered token, or nil if the token is
// unknown.
func TokenInfo(assetID uint32) *Token {
	driversMtx.RLock()
	defer driversMtx.RUnlock()
	nt := tokens[assetID]
	if nt == nil {
		return nil
	}
	return nt.Token
}

// Info returns the WalletInfo for the specified asset, if supported. Info only
// returns WalletInfo for base chain assets, not tokens.
func Info(assetID uint32) (*WalletInfo, error) {
	driversMtx.RLock()
	drv, ok := drivers[assetID]
	driversMtx.RUnlock()
	if !ok {
		return nil, fmt.Errorf("asset: unsupported asset %d", assetID)
	}
	return drv.Info(), nil
}

// UnitInfo returns the util.UnitInfo for the asset or token.
func UnitInfo(assetID uint32) (util.UnitInfo, error) {
	driversMtx.RLock()
	defer driversMtx.RUnlock()
	drv, ok := drivers[assetID]
	if ok {
		return drv.Info().UnitInfo, nil
	}
	token, ok := tokens[assetID]
	if ok {
		return token.UnitInfo, nil
	}
	return util.UnitInfo{}, fmt.Errorf("asset: unsupported asset %d", assetID)
}

// SetNetwork will filter registered assets for those available on the specified
// network. SetNetwork need only be called once during initialization.
func SetNetwork(net util.Network) {
	for assetID, nt := range tokens {
		addr, exists := nt.erc20NetAddrs[net]
		if !exists {
			delete(tokens, assetID)
			continue
		}
		nt.Token.ContractAddress = addr
	}
}

// WalletDef gets the registered WalletDefinition for the asset and
// wallet type.
func WalletDef(assetID uint32, walletType string) (*WalletDefinition, error) {
	token := TokenInfo(assetID)
	if token != nil {
		return token.Definition, nil
	}
	winfo, err := Info(assetID)
	if err != nil {
		return nil, fmt.Errorf("Info error: %w", err)
	}
	var wd *WalletDefinition
	for _, def := range winfo.AvailableWallets {
		if def.Type == walletType {
			wd = def
		}
	}
	if wd == nil {
		return nil, fmt.Errorf("could not find wallet definition for asset %s, type %q", util.BipIDSymbol(assetID), walletType)
	}
	return wd, nil
}

// MinimumLotSize returns the minimimum lot size for a registered asset.
func MinimumLotSize(assetID uint32, maxFeeRate uint64) (minLotSize uint64, found bool) {
	baseChainID := assetID
	if token, is := tokens[assetID]; is {
		baseChainID = token.NetworkID
	}
	drv, found := drivers[baseChainID]
	if !found {
		return 0, false
	}
	m, is := drv.(interface {
		MinLotSize(maxFeeRate uint64) uint64
	})
	if !is {
		return 1, true
	}
	return m.MinLotSize(maxFeeRate), true
}

func FormatAtoms(assetID uint32, atoms uint64) string {
	if ui, err := UnitInfo(assetID); err == nil {
		return ui.FormatAtoms(atoms)
	}
	return "<unknown asset>"
}

type spvWithdrawFunc func(ctx context.Context, walletPW []byte, recipient, dataDir string, net util.Network, log util.Logger) ([]byte, error)

var spvRecovererFuncs = make(map[uint32]spvWithdrawFunc)

// RegisterSPVWithdrawFunc registers the function to genreate a withdraw
// transaction that spends funds from a deprecated SPV wallet.
func RegisterSPVWithdrawFunc(assetID uint32, f spvWithdrawFunc) {
	spvRecovererFuncs[assetID] = f
}

// SPVWithdrawTx generates a transaction that spends all funds from a deprecated
// spv wallet.
func SPVWithdrawTx(ctx context.Context, assetID uint32, walletPW []byte, recipient, dataDir string, net util.Network, log util.Logger) ([]byte, error) {
	f, found := spvRecovererFuncs[assetID]
	if !found {
		return nil, errors.New("no withdraw function")
	}
	return f(ctx, walletPW, recipient, dataDir, net, log)
}
