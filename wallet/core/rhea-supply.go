// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA lending supply: a 1Click swap from a wallet asset to the market token
// on NEAR, delivered to the MCA (or, to create the MCA, to the account
// manager) with a recipient message that makes the account manager's
// pinned template supply it to Burrow. The 1Click leg follows the shared
// leg rules (intents-leg.go); the outcome is then attributed from the
// receipt trees of the NEAR transactions 1Click reports, never from
// balance changes.

package core

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/util/encrypt"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
	"github.com/decred/base58"
)

const (
	// NoteTypeRheaOp identifies lending operation notifications.
	NoteTypeRheaOp = "rheaop"
	// TopicRheaOpUpdate is emitted whenever a lending operation changes.
	TopicRheaOpUpdate Topic = "rheaopupdate"

	// rheaOpPollInterval is the cadence of the operation poller while any
	// operation is active.
	rheaOpPollInterval = 15 * time.Second
	// rheaVerifier is the intents verifier, the signer of 1Click delivery
	// transactions on NEAR.
	rheaVerifier = "intents.near"
)

// A creation supply's guaranteed delivery (the quote's minAmountOut) must
// reach the creation minimum: rheaCreationFeeMultiple times the creation
// fee, or the token amount worth rheaCreationMinMicroUSD at the market's
// fiat rate, whichever is more. The fee term leaves a supply at least the
// size of the fee at the delivery floor and absorbs a fee change before
// delivery; the USD term keeps an account from being created for a supply
// worth a few cents. Prices come from Caribou's fiat rates
// (marketUSDRate), without which no supply is planned.
const (
	rheaCreationFeeMultiple = 2
	rheaCreationMinMicroUSD = 5_000_000 // 5 USD
)

// RheaOpNote reports a new or updated lending operation.
type RheaOpNote struct {
	db.Notification
	Op *RheaOp `json:"op"`
}

func newRheaOpNote(op *RheaOp, subject, details string, severity db.Severity) *RheaOpNote {
	return &RheaOpNote{
		Notification: db.NewNotification(NoteTypeRheaOp, TopicRheaOpUpdate, subject, details, severity),
		Op:           op,
	}
}

// RheaSupplyPreview is a dry-quote preview of a supply. Token amounts are
// market-token base units.
type RheaSupplyPreview struct {
	SourceAssetID uint32 `json:"sourceAssetID"`
	TokenID       string `json:"tokenID"`
	Symbol        string `json:"symbol"`
	Decimals      int    `json:"decimals"`
	AtomsIn       uint64 `json:"atomsIn"`
	AmountInUSD   string `json:"amountInUSD"`
	// Delivered is the quoted delivery; MinDelivered the least a solver
	// may deliver, the floor execute is bound to.
	Delivered    string `json:"delivered"`
	MinDelivered string `json:"minDelivered"`
	AmountOutUSD string `json:"amountOutUSD"`
	// Creating is set when no MCA exists and the supply creates one.
	// CreationFee is then the one-time account creation fee, deducted from
	// the delivery and shown as its own line; MinSupplied is the supply
	// left at the delivery floor after it. Execute is bound to
	// CreationFee.Amount (maxCreationFee). CreationMinimum is the least
	// MinDelivered a creating supply accepts, and BelowCreationMinimum is
	// set when this quote's MinDelivered is below it: execute would refuse
	// the amount as too small.
	Creating             bool                 `json:"creating"`
	BelowCreationMinimum bool                 `json:"belowCreationMinimum,omitempty"`
	MCA                  string               `json:"mca,omitempty"`
	CreationFee          *RheaFeeLine         `json:"creationFee,omitempty"`
	CreationMinimum      *RheaCreationMinimum `json:"creationMinimum,omitempty"`
	MinSupplied          string               `json:"minSupplied"`
	SupplyAPR            string               `json:"supplyAPR"`
	AppFees              []intents.AppFee     `json:"appFees"`
	// CaribouFee is Caribou's part of the swap, in source atoms; nil when
	// the quote has no entry for Caribou's recipient.
	CaribouFee *RheaAppFee `json:"caribouFee,omitempty"`
	// NetworkFee is the wallet's estimate for this deposit; nil when the
	// wallet gave none, which is unknown, not free.
	NetworkFee *RheaNetworkFee `json:"networkFee,omitempty"`
	// FeeShort is set when the coin that pays the network fee doesn't
	// cover it (with the amount, for a native coin). NetworkFee is then
	// the wallet's estimate without the balance checks, and execute
	// refuses until the balance covers it.
	FeeShort bool `json:"feeShort,omitempty"`
	// PreviewID is the approval execute takes (see rhea-approval.go), and
	// RheaRecentOps the operations under way or just ended.
	PreviewID string `json:"previewID"`
	RheaRecentOps
	TimeEstimate int64     `json:"timeEstimate"`
	Block        RheaBlock `json:"block"`
}

// RheaCreationMinimum is the least guaranteed delivery an account-creating
// supply accepts: twice the creation fee, or the token amount worth 5 USD
// at Caribou's fiat rate, whichever is more.
type RheaCreationMinimum struct {
	// Amount is in base units of the market token.
	Amount string `json:"amount"`
	// USD values Amount at the fiat rate.
	USD string `json:"usd"`
}

// rheaSupplyPlan is a supply resolved against chain state, the catalog,
// and a quote.
type rheaSupplyPlan struct {
	eng          *rheaEngine
	ieng         *intentsEngine
	market       *rhea.Market
	block        *nearrpc.BlockHeader
	identity     rheaIdentity
	mca          string // empty when creating
	creating     bool
	creationCost *rheaCreationCost
	creationFee  *big.Int
	creationMin  *big.Int
	// usdRate is the market token's fiat rate (USD per whole token).
	usdRate   float64
	recipient string
	msg       string
	asset     *rhea.Asset
	wallet    *xcWallet
	source    *intents.Token
	dest      *intents.Token
	// decimals is the market token's decimals from its on-chain metadata,
	// used for every token-side amount.
	decimals     int
	req          *intents.QuoteRequest
	resp         *intents.QuoteResponse
	delivered    *big.Int
	minDelivered *big.Int
	// belowMinimum is set on a dry plan whose guaranteed delivery is below
	// the creation minimum.
	belowMinimum bool
	// startReading is the creating supply's starting reading: zero shares
	// and the pool at the block where the account was shown not to exist.
	startReading *db.RheaReadingPoint
}

// placeholderCreationSig stands in for the creation signature in a dry
// quote, which needs no password. It has the real signature's length, so
// the message priced is the size of the one executed.
var placeholderCreationSig = strings.Repeat("0", 130)

// planSupply resolves a supply: the account (existing, or created by this
// supply), the pinned templates, the market's deposit state and supply
// limit, the creation fee and minimum, and a verified quote. creationSig
// returns the creation signature for an identity, called only when
// creating.
func (c *Core) planSupply(ctx context.Context, sourceAssetID uint32, tokenID string, atoms uint64, dry bool,
	creationSig func(rheaIdentity) (string, error)) (*rheaSupplyPlan, error) {

	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	ieng, err := eng.oneClick()
	if err != nil {
		return nil, err
	}
	p := &rheaSupplyPlan{eng: eng, ieng: ieng}
	if p.market = eng.dep.Market(tokenID); p.market == nil {
		return nil, fmt.Errorf("%s is not a supported lending market", tokenID)
	}
	if p.usdRate, err = eng.marketUSDRate(p.market); err != nil {
		return nil, err
	}
	if atoms == 0 {
		return nil, errors.New("cannot supply zero")
	}
	ids := eng.identities()
	if len(ids) == 0 {
		return nil, errors.New("log in to supply")
	}
	if p.block, err = eng.chain.FinalBlock(ctx); err != nil {
		return nil, fmt.Errorf("error reading the final block: %w", err)
	}
	B := p.block.Hash

	disc := eng.discover(ctx, ids, B)
	switch disc.Status {
	case RheaFound:
		p.mca, p.recipient = disc.found.MCA, disc.found.MCA
		p.identity = rheaIdentity{Version: rhea.DerivationVersion(disc.found.Version), Identity: rhea.Identity(disc.found.Identity)}
		// The position is read before the supply, as a withdrawal's is,
		// so its interest is checked from a reading and not from zero.
		acct, err := eng.recordAccount(disc.found, p.block)
		if err != nil {
			return nil, fmt.Errorf("error recording the lending account: %w", err)
		}
		nonce, _, err := eng.reader.Nonce(ctx, p.mca, B)
		if err != nil {
			return nil, err
		}
		eng.takeReadings(ctx, acct, rheaBlock(p.block), nonce, tokenID)
	case RheaNone:
		p.creating = true
		p.identity = ids[len(ids)-1] // the newest derivation version
		p.recipient = eng.dep.AccountManager
		if err := eng.corroborateNoMCA(ctx, p.identity.Identity, B); err != nil {
			return nil, fmt.Errorf("cannot create a lending account: %w", err)
		}
	default:
		return nil, fmt.Errorf("lending account discovery is %s", disc.Status)
	}
	if p.creating {
		if err := eng.checkCreationGuard(p.identity); err != nil {
			return nil, err
		}
	}

	eng.viewed.Store(true) // supplying is lending use; see engaged
	if _, err := eng.reader.CheckSupplyTemplates(ctx, B); err != nil {
		return nil, fmt.Errorf("supply templates: %w", err)
	}
	if p.asset, _, err = eng.reader.Asset(ctx, tokenID, B); err != nil {
		return nil, err
	}
	// A closed pool or a full one is a coded refusal (RheaPoolClosed,
	// RheaPoolFull), as for a sweep into supply, so the screens can word
	// it from the code. A failure to read the mode is not one.
	if !p.asset.Config.CanDeposit {
		return nil, rheaUnavailable(RheaPoolClosed, "the %s market is not accepting deposits", p.market.Symbol)
	}
	if err := eng.depositsOpen(ctx, B); err != nil {
		if errors.Is(err, errRheaDepositsClosed) {
			return nil, rheaUnavailable(RheaPoolClosed, "%v", err)
		}
		return nil, err
	}
	if p.creating {
		if p.creationCost, err = eng.creationCost(ctx, tokenID, B); err != nil {
			return nil, err
		}
		p.creationFee = p.creationCost.total()
	}

	cat, err := ieng.freshCatalog(ctx)
	if err != nil {
		return nil, err
	}
	if p.source = resolveIntentsAsset(cat, sourceAssetID); p.source == nil {
		return nil, fmt.Errorf("%s is not supported for cross-chain swaps", unbip(sourceAssetID))
	}
	if p.dest = cat.ByAssetID(p.market.OneClickAssetID); p.dest == nil {
		return nil, fmt.Errorf("the %s market token is not in the swap catalog", p.market.Symbol)
	}
	if err := verifyMarketAsset(cat, p.dest.AssetID, p.market); err != nil {
		return nil, err
	}
	// Token amounts are scaled by the token contract's own decimals. A
	// catalog that disagrees describes a different token, or would price
	// the delivery by the wrong scale, so the quote is refused.
	md, _, err := eng.reader.FTMetadata(ctx, tokenID, B)
	if err != nil {
		return nil, fmt.Errorf("error reading the %s token metadata: %w", p.market.Symbol, err)
	}
	if int(md.Decimals) != p.dest.Decimals {
		return nil, fmt.Errorf("the swap catalog lists %s with %d decimals, but the token contract has %d",
			p.market.Symbol, p.dest.Decimals, md.Decimals)
	}
	p.decimals = int(md.Decimals)
	if p.creating {
		p.startReading = &db.RheaReadingPoint{
			Height:        p.block.Height,
			Hash:          p.block.Hash,
			Time:          p.block.Timestamp,
			Balance:       "0",
			Shares:        "0",
			Collateral:    "0",
			Debt:          "0",
			Plain:         "0",
			PoolBalance:   p.asset.Supplied.Balance.String(),
			PoolShares:    p.asset.Supplied.Shares.String(),
			ExtraDecimals: p.asset.Config.ExtraDecimals,
			Decimals:      md.Decimals,
			ReadAt:        eng.now(),
		}
	}
	var found bool
	if p.wallet, found = c.wallet(sourceAssetID); !found {
		return nil, newError(missingWalletErr, "no wallet found for %s", unbip(sourceAssetID))
	}

	switch {
	case !p.creating:
		p.msg = rhea.SupplyMsg(p.identity.Identity)
	case dry:
		p.msg = (&rhea.RecipientMsg{
			Wallets:    []rhea.Wallet{p.identity.Identity.Wallet()},
			Template:   rhea.TemplateBurrowRegisterAndSupply,
			Signatures: []string{placeholderCreationSig},
		}).String()
	default:
		sig, err := creationSig(p.identity)
		if err != nil {
			return nil, err
		}
		if p.msg, err = rhea.RegisterAndSupplyMsg(p.identity.Identity, sig); err != nil {
			return nil, err
		}
	}

	amount, err := toIntentsAmount(atoms, &p.wallet.Info().UnitInfo, p.source.Decimals)
	if err != nil {
		return nil, err
	}
	refundTo, err := intentsWalletAddress(p.wallet, false)
	if err != nil {
		return nil, fmt.Errorf("error getting refund address: %w", err)
	}
	// The supply carries the default application fee: the request sets no
	// fees of its own, so the client attaches its configured ones.
	p.req = &intents.QuoteRequest{
		Dry:                dry,
		SwapType:           intents.SwapTypeExactInput,
		SlippageTolerance:  intentsDefaultSlippageBps,
		OriginAsset:        p.source.AssetID,
		DepositType:        intents.LocationOriginChain,
		DestinationAsset:   p.dest.AssetID,
		Amount:             amount,
		RefundTo:           refundTo,
		RefundType:         intents.LocationOriginChain,
		Recipient:          p.recipient,
		RecipientType:      intents.LocationDestinationChain,
		Deadline:           time.Now().Add(intentsDeadline(sourceAssetID)).UTC().Format("2006-01-02T15:04:05.000Z"),
		CustomRecipientMsg: p.msg,
	}
	if p.resp, err = ieng.client.Quote(ctx, p.req); err != nil {
		if min, ok := intents.QuoteMinimum(err); ok {
			return nil, swapMinimumError(&p.wallet.Info().UnitInfo, p.source, min, err)
		}
		return nil, err
	}
	if err := verifyQuoteAsset(cat, p.resp.Request.OriginAsset, sourceAssetID); err != nil {
		return nil, fmt.Errorf("quote origin asset: %w", err)
	}
	if err := verifyMarketAsset(cat, p.resp.Request.DestinationAsset, p.market); err != nil {
		return nil, fmt.Errorf("quote destination asset: %w", err)
	}
	if p.delivered, err = parseTokenAmount(p.resp.Quote.AmountOut); err != nil {
		return nil, fmt.Errorf("bad quoted amountOut: %w", err)
	}
	if p.minDelivered, err = parseTokenAmount(p.resp.Quote.MinAmountOut); err != nil {
		return nil, fmt.Errorf("bad quoted minAmountOut: %w", err)
	}
	if p.minDelivered.Cmp(p.delivered) > 0 {
		return nil, errors.New("quote's minimum delivery exceeds its delivery")
	}

	if headroom := p.asset.SupplyHeadroom(); headroom != nil {
		if rhea.ToInternal(p.delivered, p.asset.Config.ExtraDecimals).Cmp(headroom) > 0 {
			return nil, rheaUnavailable(RheaPoolFull, "the %s market's supply limit leaves room for only %s", p.market.Symbol,
				rhea.FromInternal(headroom, p.asset.Config.ExtraDecimals))
		}
	}
	if p.creating {
		if p.creationMin, err = creationMinimum(p.creationFee, p.decimals, p.usdRate); err != nil {
			return nil, err
		}
		if p.minDelivered.Cmp(p.creationMin) < 0 {
			// A preview reports it with the minimum as a figure
			// (RheaSupplyPreview.BelowCreationMinimum).
			if !dry {
				return nil, newError(rheaAmountTooSmallErr, "%w", p.creationMinimumError())
			}
			p.belowMinimum = true
		}
	}
	return p, nil
}

// creationMinimum returns the creation minimum for a creation fee in a
// token of decimals at price (USD per whole token).
func creationMinimum(fee *big.Int, decimals int, price float64) (*big.Int, error) {
	rate, ok := rheaPrice(price)
	if !ok || decimals < 0 {
		return nil, fmt.Errorf("no usable USD rate (%v) for the creation minimum", price)
	}
	least := new(big.Int).Mul(fee, big.NewInt(rheaCreationFeeMultiple))
	// The token amount worth the USD floor at the exact rate, rounded up so
	// the minimum is never worth less than the floor.
	if floor := rheaUSDToUnits(rheaCreationMinMicroUSD, decimals, rate, true); floor.Cmp(least) > 0 {
		least = floor
	}
	return least, nil
}

// creationMinimumError names the creation minimum a quote's guaranteed
// delivery falls short of.
func (p *rheaSupplyPlan) creationMinimumError() error {
	sym, d := p.market.Symbol, p.decimals
	return fmt.Errorf("a supply that creates the lending account must guarantee a delivery of at least %s %s ($%s), "+
		"the larger of twice the %s %s account creation fee and $%d; this quote guarantees %s %s; supply more",
		formatBaseUnits(p.creationMin, d), sym, rheaUSD(p.creationMin, d, p.usdRate),
		formatBaseUnits(p.creationFee, d), sym, rheaCreationMinMicroUSD/1_000_000,
		formatBaseUnits(p.minDelivered, d), sym)
}

// formatBaseUnits renders base units of a token with decimals as a decimal
// amount with trailing zeros trimmed.
func formatBaseUnits(v *big.Int, decimals int) string {
	if decimals <= 0 {
		return v.String()
	}
	q, r := new(big.Int).QuoRem(v, pow10Big(decimals), new(big.Int))
	if r.Sign() == 0 {
		return q.String()
	}
	frac := r.String()
	frac = strings.Repeat("0", decimals-len(frac)) + frac
	return q.String() + "." + strings.TrimRight(frac, "0")
}

func pow10Big(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// minSupplied is the supply left at the delivery floor.
func (p *rheaSupplyPlan) minSupplied() *big.Int {
	if !p.creating {
		return new(big.Int).Set(p.minDelivered)
	}
	v := new(big.Int).Sub(p.minDelivered, p.creationFee)
	if v.Sign() < 0 {
		v.SetInt64(0)
	}
	return v
}

func parseTokenAmount(s string) (*big.Int, error) {
	if s == "" {
		return nil, errors.New("empty amount")
	}
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.Sign() < 0 {
		return nil, fmt.Errorf("bad amount %q", s)
	}
	return v, nil
}

// verifyMarketAsset checks that an Intents asset ID resolves, through the
// catalog, to the market token held on NEAR. The service normalizes asset
// IDs between schemes, and the catalog lists some tokens under more than
// one chain (ZEC on Zcash and on NEAR), so the entry's chain and contract
// are both checked.
func verifyMarketAsset(cat *intents.Catalog, assetID string, m *rhea.Market) error {
	tok := cat.ByAssetID(assetID)
	if tok == nil || tok.Blockchain != "near" || tok.ContractAddress != m.TokenID {
		return fmt.Errorf("%q is not %s on NEAR", assetID, m.TokenID)
	}
	return nil
}

// corroborateNoMCA requires a quorum of endpoints (see
// nearrpc.Client.CallQuorum) to answer null for the identity at the named
// block. Too few answers, or any endpoint reporting an account, fails it:
// a second creation for an identity already bound would take the account
// manager's refund path. Creation planning and the no-account proof both
// use it.
func (e *rheaEngine) corroborateNoMCA(ctx context.Context, id rhea.Identity, blockHash string) error {
	args, err := json.Marshal(map[string]rhea.Wallet{"wallet": id.Wallet()})
	if err != nil {
		return err
	}
	res, err := e.chain.CallFunctionQuorum(ctx, e.dep.AccountManager, "get_mca_by_wallet", args, blockHash)
	if err != nil {
		return fmt.Errorf("absence of an account is not corroborated: %w", err)
	}
	if len(res) == 0 {
		return errors.New("absence of an account is not corroborated: no endpoints")
	}
	for _, r := range res {
		if r.BlockHash != blockHash || !bytes.Equal(bytes.TrimSpace(r.Result), []byte("null")) {
			e.log.Meter("disagree:"+string(id), 10*time.Minute).Warnf("RPC endpoint %s reports an account for %s at block %s, against discovery",
				r.Endpoint, id, blockHash)
			return fmt.Errorf("endpoint %s reports an account for this identity", r.Endpoint)
		}
	}
	return nil
}

// corroborateBinding establishes that the account manager binds identity
// to mca: at the current final block, a quorum of endpoints reports mca for
// the identity and none reports anything else (another MCA, null, or an
// answer at another block). It never runs under opMtx.
func (e *rheaEngine) corroborateBinding(ctx context.Context, identity, mca string) (*db.RheaBindingProof, error) {
	id, err := rhea.ParseIdentity(identity)
	if err != nil {
		return nil, err
	}
	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		return nil, err
	}
	args, err := json.Marshal(map[string]rhea.Wallet{"wallet": id.Wallet()})
	if err != nil {
		return nil, err
	}
	res, err := e.chain.CallFunctionQuorum(ctx, e.dep.AccountManager, "get_mca_by_wallet", args, block.Hash)
	if err != nil {
		return nil, fmt.Errorf("the account binding is not corroborated: %w", err)
	}
	if len(res) == 0 {
		return nil, errors.New("the account binding is not corroborated: no endpoints")
	}
	for _, r := range res {
		var got string
		if r.BlockHash != block.Hash || json.Unmarshal(r.Result, &got) != nil || got != mca {
			e.log.Meter("binding:"+identity, 10*time.Minute).Warnf("RPC endpoint %s reports %s for %s at block %s, not the account %s",
				r.Endpoint, bytes.TrimSpace(r.Result), identity, block.Hash, mca)
			return nil, fmt.Errorf("endpoint %s does not report the account %s for this identity", r.Endpoint, mca)
		}
	}
	return &db.RheaBindingProof{MCA: mca, BlockHeight: block.Height, BlockHash: block.Hash}, nil
}

// noAccountProof establishes that a creation supply in DELIVERY_UNRESOLVED
// can no longer create its MCA. The caller has established that every
// transaction 1Click reported for the delivery is final and fully reported,
// and that delivery, the only one carrying the operation's message,
// created no MCA. Beyond that the proof requires:
//
//   - the quote deadline passed, so 1Click starts no new swap for the
//     deposit;
//   - a final block above every block of the delivery transaction, at which
//     a quorum of endpoints reports no MCA for the identity, and none
//     reports one.
//
// Any read that fails, and any endpoint reporting an account, leaves the
// guard in place.
func (e *rheaEngine) noAccountProof(ctx context.Context, op *RheaOp, delivery *rhea.TxTree) (*db.RheaNoAccountProof, error) {
	if !e.now().After(op.Leg.Deadline) {
		return nil, fmt.Errorf("the quote deadline %s has not passed", op.Leg.Deadline.UTC().Format(time.RFC3339))
	}
	id, err := rhea.ParseIdentity(op.Identity)
	if err != nil {
		return nil, err
	}
	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		return nil, err
	}
	hashes := delivery.BlockHashes()
	if len(hashes) == 0 {
		return nil, errors.New("the delivery transaction names no blocks")
	}
	for _, h := range hashes {
		b, err := e.chain.BlockByHash(ctx, h)
		if err != nil {
			return nil, fmt.Errorf("delivery block %s: %w", h, err)
		}
		if b.Height >= block.Height {
			return nil, fmt.Errorf("delivery block %d is not below the final block %d", b.Height, block.Height)
		}
	}
	if err := e.corroborateNoMCA(ctx, id, block.Hash); err != nil {
		return nil, err
	}
	return &db.RheaNoAccountProof{DeliveryTx: delivery.Hash, BlockHeight: block.Height, BlockHash: block.Hash}, nil
}

// swapMinimumError is the error for a supply amount below the swap service's
// minimum, min in the source asset's service units. It carries
// rheaAmountTooSmallErr and names the minimum in the wallet's conventional
// units, rounded up to a wallet atom, with the service's symbol.
func swapMinimumError(ui *util.UnitInfo, source *intents.Token, min string, err error) error {
	atoms, convErr := fromIntentsAmountCeil(min, ui, source.Decimals)
	if convErr != nil {
		return newError(rheaAmountTooSmallErr, "%v", err)
	}
	amt := strings.TrimRight(strings.TrimRight(ui.ConventionalString(atoms), "0"), ".")
	return newError(rheaAmountTooSmallErr, "The swap service takes at least %s %s.", amt, source.Symbol)
}

// checkCreationGuard refuses a second creation supply for an identity
// while an earlier one is unresolved locally. A creation that can no longer
// create the account (RheaOp.NoAccountProof), or whose guard the user
// released with the creation-guard override (RheaOverrideOp), holds no
// guard. It is checked
// when planning and again under opMtx immediately before the operation is
// persisted.
func (e *rheaEngine) checkCreationGuard(id rheaIdentity) error {
	active, err := e.db.ActiveRheaOps()
	if err != nil {
		return fmt.Errorf("error loading lending operations: %w", err)
	}
	for _, op := range active {
		if op.Kind == db.RheaOpSupply && op.Creation && op.Identity == string(id.Identity) && op.NoAccountProof == nil &&
			(op.Override == nil || op.Override.Kind != db.RheaOverrideCreationGuard) {
			return newError(rheaBusyErr, "an account creation supply (%s) is still in progress", op.ID)
		}
	}
	return nil
}

// rheaCreationCost is the token cost of creating an MCA from a supply, in
// its two parts: the account manager's fixed creation fee
// (get_create_mca_fee) and the token value of the new account's initial
// NEAR balance (get_mca_init_balance at get_near_value, rounded up).
type rheaCreationCost struct {
	fixed   *big.Int
	funding *big.Int
	// fundingNEAR is the initial NEAR balance funded, in yoctoNEAR.
	fundingNEAR *big.Int
}

func (c *rheaCreationCost) total() *big.Int {
	return new(big.Int).Add(c.fixed, c.funding)
}

// creationCost reads the creation cost of an MCA for a supply of tokenID
// at blockHash.
func (e *rheaEngine) creationCost(ctx context.Context, tokenID, blockHash string) (*rheaCreationCost, error) {
	fee, _, err := e.reader.CreateMCAFee(ctx, tokenID, blockHash)
	if err != nil {
		return nil, fmt.Errorf("account creation fee: %w", err)
	}
	nearValue, _, err := e.reader.NearValue(ctx, tokenID, blockHash)
	if err != nil {
		return nil, fmt.Errorf("near value: %w", err)
	}
	if nearValue.Sign() <= 0 {
		return nil, errors.New("near value is not positive")
	}
	initBalance, _, err := e.reader.MCAInitBalance(ctx, blockHash)
	if err != nil {
		return nil, fmt.Errorf("account initial balance: %w", err)
	}
	return &rheaCreationCost{
		fixed:       fee,
		funding:     ceilDivBig(new(big.Int).Mul(initBalance, nearValue), yoctoPerNEARBig),
		fundingNEAR: initBalance,
	}, nil
}

// RheaFeeLine is a fee presented as its own line, never folded into
// another amount. Amounts are base units of the fee's token.
type RheaFeeLine struct {
	TokenID  string `json:"tokenID"`
	Symbol   string `json:"symbol"`
	Decimals int    `json:"decimals"`
	// Amount is the fee; empty when Unavailable.
	Amount string `json:"amount,omitempty"`
	// USD values Amount at Caribou's fiat rate; empty when Unavailable.
	USD string `json:"usd"`
	// OneTime marks a fee charged once (account creation), not with every
	// operation.
	OneTime    bool                `json:"oneTime"`
	Components []*RheaFeeComponent `json:"components,omitempty"`
	// Unavailable explains why the fee could not be read, or why the
	// market is unavailable (no current USD rate).
	Unavailable string `json:"unavailable,omitempty"`
	// CreationMinimum is the least guaranteed delivery of a first supply
	// to the market. It is set on the account view's creation fee lines;
	// the supply preview carries its own.
	CreationMinimum *RheaCreationMinimum `json:"creationMinimum,omitempty"`
}

// Fee component kinds.
const (
	// RheaFeeFixed is the account manager's fixed creation fee
	// (get_create_mca_fee).
	RheaFeeFixed = "fixed"
	// RheaFeeAccountFunding is the new account's initial NEAR balance,
	// paid in the token at the account manager's near value.
	RheaFeeAccountFunding = "accountFunding"
)

// RheaFeeComponent is one part of a fee line, in the line's token.
type RheaFeeComponent struct {
	Kind   string `json:"kind"`
	Amount string `json:"amount"`
	USD    string `json:"usd"`
	// NEAR is the NEAR amount an accountFunding component funds, in
	// yoctoNEAR.
	NEAR string `json:"near,omitempty"`
}

// creationFeeLine presents a creation cost as a one-time fee line. price
// is the token's fiat rate (USD per whole token).
func creationFeeLine(m *rhea.Market, decimals int, c *rheaCreationCost, price float64) *RheaFeeLine {
	usd := func(amt *big.Int) string {
		return rheaUSD(amt, decimals, price)
	}
	total := c.total()
	return &RheaFeeLine{
		TokenID:  m.TokenID,
		Symbol:   m.Symbol,
		Decimals: decimals,
		Amount:   total.String(),
		USD:      usd(total),
		OneTime:  true,
		Components: []*RheaFeeComponent{
			{Kind: RheaFeeFixed, Amount: c.fixed.String(), USD: usd(c.fixed)},
			{Kind: RheaFeeAccountFunding, Amount: c.funding.String(), USD: usd(c.funding), NEAR: c.fundingNEAR.String()},
		},
	}
}

// rheaNoRateError refuses a supply for want of a current USD rate for
// symbol.
func rheaNoRateError(symbol string) error {
	return fmt.Errorf("no current USD rate for %s; supplying is unavailable until rates refresh", symbol)
}

// tickerRate returns Caribou's fiat rate (USD per whole unit) for a
// normalized ticker, which is absent when no rate source has a fresh value
// for any registered asset of the ticker. ok is false without a usable
// rate.
func (e *rheaEngine) tickerRate(ticker string) (rate float64, ok bool) {
	if e.tickerRates == nil || ticker == "" {
		return 0, false
	}
	if rate, ok = e.tickerRates()[ticker]; !ok {
		return 0, false
	}
	if _, ok := rheaPrice(rate); !ok {
		return 0, false
	}
	return rate, true
}

// marketUSDRate returns Caribou's fiat rate for one whole market token, the
// rate of the market's FiatTicker, or rheaNoRateError without a usable one.
// Supplies require it; withdrawals and sweeps prefer it for their fee caps
// (feeCapPrice); reconciliation and recovery never read it.
func (e *rheaEngine) marketUSDRate(m *rhea.Market) (float64, error) {
	if rate, ok := e.tickerRate(m.FiatTicker); ok {
		return rate, nil
	}
	return 0, rheaNoRateError(m.Symbol)
}

// rheaUSD values amount (base units of a token with decimals) at price
// (USD per whole token) as a two-decimal USD string, rounded to the
// nearest cent, or "" when the price is unusable.
func rheaUSD(amount *big.Int, decimals int, price float64) string {
	if amount == nil || decimals < 0 {
		return ""
	}
	rate, ok := rheaPrice(price)
	if !ok {
		return ""
	}
	// cents = amount × rate × 100 / 10^decimals, rounded half up.
	num := new(big.Int).Mul(amount, rate.Num())
	num.Mul(num, big.NewInt(100))
	den := new(big.Int).Mul(pow10Big(decimals), rate.Denom())
	num.Add(num, new(big.Int).Quo(den, big.NewInt(2)))
	cents := num.Quo(num, den)
	dollars, c := new(big.Int).QuoRem(cents, big.NewInt(100), new(big.Int))
	return fmt.Sprintf("%s.%02d", dollars, c.Int64())
}

// rheaPrice returns the exact rational value of a price (USD per whole
// token), reporting false when the price is not finite or lies outside one
// micro-USD to 1e12 USD. Conversions built on it are exact up to their
// final rounding, so a rounding direction chosen for a bound holds at the
// price itself.
func rheaPrice(price float64) (*big.Rat, bool) {
	if math.IsNaN(price) || price < 1e-6 || price > 1e12 {
		return nil, false
	}
	return new(big.Rat).SetFloat64(price), true
}

// rheaUSDToUnits converts microUSD to base units of a token with decimals
// at rate (from rheaPrice), rounding up when up and down otherwise.
func rheaUSDToUnits(microUSD int64, decimals int, rate *big.Rat, up bool) *big.Int {
	// units = microUSD × 10^decimals / (10^6 × rate)
	num := new(big.Int).Mul(big.NewInt(microUSD), pow10Big(decimals))
	num.Mul(num, rate.Denom())
	den := new(big.Int).Mul(big.NewInt(1_000_000), rate.Num())
	if up {
		return ceilDivBig(num, den)
	}
	return num.Quo(num, den)
}

var yoctoPerNEARBig = new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil)

func ceilDivBig(a, b *big.Int) *big.Int {
	q, m := new(big.Int).DivMod(a, b, new(big.Int))
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

// RheaSupplyPreview obtains a dry quote for a supply of atoms of the
// source wallet asset to a market.
func (c *Core) RheaSupplyPreview(ctx context.Context, sourceAssetID uint32, tokenID string, atoms uint64) (*RheaSupplyPreview, error) {
	if atoms > maxSafeJSInt {
		return nil, errors.New("amount too large")
	}
	p, err := c.planSupply(ctx, sourceAssetID, tokenID, atoms, true, nil)
	if err != nil {
		return nil, err
	}
	q := &p.resp.Quote
	atomsIn, err := fromIntentsAmount(q.AmountIn, &p.wallet.Info().UnitInfo, p.source.Decimals)
	if err != nil {
		return nil, err
	}
	if atomsIn != atoms {
		return nil, fmt.Errorf("the quote is for %d, not the %d asked", atomsIn, atoms)
	}
	pv := &RheaSupplyPreview{
		SourceAssetID: sourceAssetID,
		TokenID:       tokenID,
		Symbol:        p.market.Symbol,
		Decimals:      p.decimals,
		AtomsIn:       atomsIn,
		AmountInUSD:   q.AmountInUsd,
		Delivered:     p.delivered.String(),
		MinDelivered:  p.minDelivered.String(),
		AmountOutUSD:  q.AmountOutUsd,
		Creating:      p.creating,
		MCA:           p.mca,
		MinSupplied:   p.minSupplied().String(),
		SupplyAPR:     p.asset.SupplyAPR,
		AppFees:       p.resp.Request.AppFees,
		CaribouFee:    caribouAppFee(p.resp.Request.AppFees, new(big.Int).SetUint64(atomsIn), q.AmountInUsd),
		TimeEstimate:  q.TimeEstimate,
		Block:         rheaBlock(p.block),
	}
	pv.NetworkFee, pv.FeeShort = c.previewDepositFee(p.wallet, atoms)
	args := &rheaSupplyArgs{
		sourceAssetID: sourceAssetID,
		tokenID:       tokenID,
		atoms:         atoms,
		minDelivered:  p.minDelivered.String(),
		creating:      p.creating,
		fee:           pv.NetworkFee,
	}
	if p.creating {
		args.maxCreationFee = p.creationFee.String()
	}
	id, recent, err := c.approve(p.eng, db.RheaOpSupply, db.RheaIntoPool, func(ap *rheaApproval) { ap.supply = args })
	if err != nil {
		return nil, err
	}
	pv.PreviewID, pv.RheaRecentOps = id, *recent
	if p.creating {
		pv.CreationFee = creationFeeLine(p.market, p.decimals, p.creationCost, p.usdRate)
		pv.BelowCreationMinimum = p.belowMinimum
		pv.CreationMinimum = &RheaCreationMinimum{
			Amount: p.creationMin.String(),
			USD:    rheaUSD(p.creationMin, p.decimals, p.usdRate),
		}
	}
	return pv, nil
}

// depositFee is the wallet's own estimate of the network fee for sending
// atoms to address at feeRate, with the asset that pays it. With
// checkAddress, an address the wallet doesn't accept is refused with
// rheaPreviewAgainErr; a preview's stand-in address isn't checked.
func (c *Core) depositFee(w *xcWallet, address string, atoms, feeRate uint64, checkAddress bool) (*RheaNetworkFee, error) {
	est, ok := w.Wallet.(asset.TxFeeEstimator)
	if !ok {
		return nil, fmt.Errorf("the %s wallet gives no fee estimate", unbip(w.AssetID))
	}
	if feeRate == 0 && w.Info().BlockchainClass == asset.BlockchainClassUTXO {
		return nil, fmt.Errorf("no live fee-rate estimate for %s", unbip(w.AssetID))
	}
	fee, validAddress, err := est.EstimateSendTxFee(address, atoms, feeRate, false, false)
	if err != nil {
		return nil, fmt.Errorf("error estimating the %s deposit fee: %w", unbip(w.AssetID), err)
	}
	if checkAddress && !validAddress {
		return nil, newError(rheaPreviewAgainErr, "the %s wallet doesn't accept the deposit address; preview again", unbip(w.AssetID))
	}
	feeAsset := w.AssetID
	if tkn := asset.TokenInfo(w.AssetID); tkn != nil {
		feeAsset = tkn.NetworkID
	}
	nf := &RheaNetworkFee{AssetID: feeAsset, Amount: fee}
	if usd := c.atomsUSD(feeAsset, fee); usd > 0 {
		nf.USD = strconv.FormatFloat(usd, 'f', 4, 64)
	}
	return nf, nil
}

// fullEstimateWithoutAddress reports whether a wallet's estimate without
// an address is the whole cost of a deposit, with no balance checks: only
// on the EVM networks. Elsewhere it checks the balance anyway, or leaves
// part of the cost out, as Solana's leaves out a new token account.
func fullEstimateWithoutAddress(w *xcWallet) bool {
	return w.Info().BlockchainClass.IsEVM()
}

// previewDepositFee is a supply preview's deposit fee, for the preview's
// stand-in address, and whether the coin that pays it falls short. On the
// EVM networks an estimate that fails, as one does when the balance can't
// pay the fee, is asked again without an address, which skips the balance
// checks (fullEstimateWithoutAddress); a fee known that way is checked
// against the balance here. nil when no full fee is known, or when the
// balance to check it against can't be read.
func (c *Core) previewDepositFee(w *xcWallet, atoms uint64) (*RheaNetworkFee, bool) {
	rate := w.usableFeeRate()
	nf, err := c.depositFee(w, previewDepositAddress(w), atoms, rate, false)
	if err == nil {
		return nf, false
	}
	if !fullEstimateWithoutAddress(w) {
		c.log.Warnf("No deposit fee estimate for the %s supply preview: %v", unbip(w.AssetID), err)
		return nil, false
	}
	nf, err2 := c.depositFee(w, "", atoms, rate, false)
	if err2 != nil {
		c.log.Warnf("No deposit fee estimate for the %s supply preview: %v; without an address: %v", unbip(w.AssetID), err, err2)
		return nil, false
	}
	short, err := c.depositFeeShort(w, atoms, nf)
	if err != nil {
		c.log.Warnf("No deposit fee estimate for the %s supply preview: %v", unbip(w.AssetID), err)
		return nil, false
	}
	return nf, short
}

// depositFeeShort reports whether the coin that pays a deposit's fee can't
// cover it: the source coin itself, with the amount, or a token's parent
// chain coin. A balance that can't be read is an error, not a shortfall.
func (c *Core) depositFeeShort(w *xcWallet, atoms uint64, nf *RheaNetworkFee) (bool, error) {
	payer, need := w, nf.Amount
	if nf.AssetID == w.AssetID {
		need += atoms
	} else {
		parent, found := c.wallet(nf.AssetID)
		if !found {
			return false, fmt.Errorf("no %s wallet to pay the deposit fee", unbip(nf.AssetID))
		}
		payer = parent
	}
	bal, err := payer.Wallet.Balance()
	if err != nil {
		return false, fmt.Errorf("error checking the %s balance: %w", unbip(payer.AssetID), err)
	}
	return bal.Available < need, nil
}

// atomsUSD values atoms of an asset at its fiat rate; zero when there is
// none.
func (c *Core) atomsUSD(assetID uint32, atoms uint64) float64 {
	rate := c.fiatConversions()[assetID]
	ui, err := asset.UnitInfo(assetID)
	if rate <= 0 || err != nil || ui.Conventional.ConversionFactor == 0 {
		return 0
	}
	return float64(atoms) / float64(ui.Conventional.ConversionFactor) * rate
}

var solBipID, _ = util.BipSymbolID("sol")

// previewDepositAddress is the stand-in for a deposit address in a supply
// preview, whose dry quote has none: the wallet's own address, or on
// Solana a fresh random key, so the estimate includes opening the token
// account a new deposit address needs.
func previewDepositAddress(w *xcWallet) string {
	chain := w.AssetID
	if tkn := asset.TokenInfo(w.AssetID); tkn != nil {
		chain = tkn.NetworkID
	}
	if chain == solBipID {
		return base58.Encode(encode.RandomBytes(32))
	}
	return w.currentDepositAddress()
}

// Deposit fee rises a supply execute tolerates over the fee shown: up to a
// quarter, or up to $0.10.
const (
	rheaDepositFeeSlackRatio = 1.25
	rheaDepositFeeSlackUSD   = 0.10
)

// depositFeeRose reports whether a deposit fee rose past what a supply
// execute tolerates over the fee shown: more than a quarter, and more than
// $0.10 or by an unknown dollar amount (riseUSD zero).
func depositFeeRose(shown, fee uint64, riseUSD float64) bool {
	if float64(fee) <= float64(shown)*rheaDepositFeeSlackRatio {
		return false
	}
	return riseUSD <= 0 || riseUSD > rheaDepositFeeSlackUSD
}

// checkDepositFee checks the wallet's own estimate for the exact deposit
// at feeRate, the rate the send then uses, before a supply is stored: the
// wallet accepts the address, the source balance covers the amount, the
// asset that pays the fee covers the fee by itself, and the fee is not
// more than a quarter and more than $0.10 above the one shown. A preview
// that showed no fee, an address the wallet doesn't accept, a shortfall or
// such a rise is refused with rheaPreviewAgainErr.
func (c *Core) checkDepositFee(w *xcWallet, address string, atoms, feeRate uint64, shown *RheaNetworkFee) error {
	if shown == nil {
		return newError(rheaPreviewAgainErr, "the preview had no deposit fee estimate; preview again")
	}
	fee, err := c.depositFee(w, address, atoms, feeRate, true)
	if err != nil {
		if errorHasCode(err, rheaPreviewAgainErr) {
			return err
		}
		// Where the estimate without an address isn't the whole cost, a
		// failed estimate is refused, so that a new preview shows what is
		// known.
		if !fullEstimateWithoutAddress(w) {
			return newError(rheaPreviewAgainErr, "%v; preview again", err)
		}
		// An estimate that fails because the fee coin falls short is a
		// refusal, as for a preview that showed the shortfall.
		if nf, err2 := c.depositFee(w, "", atoms, feeRate, false); err2 == nil {
			if short, err3 := c.depositFeeShort(w, atoms, nf); err3 == nil && short {
				return newError(rheaPreviewAgainErr, "the %s balance doesn't cover the deposit fee; preview again", unbip(nf.AssetID))
			}
		}
		return err
	}
	bal, err := w.Wallet.Balance()
	if err != nil {
		return fmt.Errorf("error checking the %s balance: %w", unbip(w.AssetID), err)
	}
	need := atoms
	if fee.AssetID == w.AssetID {
		need += fee.Amount
	}
	if bal.Available < need {
		return newError(rheaPreviewAgainErr, "the %s balance doesn't cover the deposit and its fee; preview again", unbip(w.AssetID))
	}
	if fee.AssetID != w.AssetID {
		parent, found := c.wallet(fee.AssetID)
		if !found {
			return fmt.Errorf("no %s wallet to pay the deposit fee", unbip(fee.AssetID))
		}
		pbal, err := parent.Wallet.Balance()
		if err != nil {
			return fmt.Errorf("error checking the %s balance: %w", unbip(fee.AssetID), err)
		}
		if pbal.Available < fee.Amount {
			return newError(rheaPreviewAgainErr, "the %s balance doesn't cover the deposit fee; preview again", unbip(fee.AssetID))
		}
	}
	if shown.AssetID != fee.AssetID {
		return newError(rheaPreviewAgainErr, "the deposit fee is paid in another asset than shown; preview again")
	}
	var riseUSD float64
	if fee.Amount > shown.Amount {
		riseUSD = c.atomsUSD(fee.AssetID, fee.Amount-shown.Amount)
	}
	if !depositFeeRose(shown.Amount, fee.Amount, riseUSD) {
		return nil
	}
	return newError(rheaPreviewAgainErr, "the deposit fee rose to %d from the %d shown; preview again", fee.Amount, shown.Amount)
}

// recordSendError records on a stored supply's leg why its deposit send
// failed, and returns the operation. The send may still have been
// broadcast; the leg's poller settles it from the deposit address, and an
// unfunded quote expires.
func (e *rheaEngine) recordSendError(op *RheaOp, sendErr error) *RheaOp {
	e.log.Errorf("Supply %s stored, but its deposit send failed: %v", op.ID, sendErr)
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if o.Leg == nil || o.Leg.SendError != "" {
			return false
		}
		o.Leg.SendError = sendErr.Error()
		return true
	})
	if err != nil {
		e.log.Errorf("Error recording the deposit send failure of supply %s: %v", op.ID, err)
	}
	if updated != nil {
		return updated
	}
	if op.Leg != nil && op.Leg.SendError == "" {
		op.Leg.SendError = sendErr.Error()
	}
	return op
}

// rheaCreationSig signs the creation message for an identity with the key
// derived from the password-unlocked app seed.
func (c *Core) rheaCreationSig(crypter encrypt.Crypter, id rheaIdentity) (string, error) {
	if crypter == nil {
		return "", errors.New("the app password is required to create the lending account")
	}
	var sig string
	err := c.withRheaKey(crypter, id, func(k *rhea.Key) error {
		var err error
		sig, err = k.SignCreation()
		return err
	})
	return sig, err
}

// RheaSupplyExecute executes the supply the preview previewID approved
// (see rhea-approval.go for the answers it gives). Creating the account
// signs with the lending identity, so it requires the app password whether
// or not sends do.
func (c *Core) RheaSupplyExecute(previewID string, password RheaPassword) (*RheaOp, error) {
	return c.rheaExecute(previewID, db.RheaOpSupply, password, func(_ *rheaEngine, ap *rheaApproval, pw []byte) (*RheaOp, error) {
		return c.rheaSupplyExecute(pw, ap, ap.supply)
	})
}

// rheaSupplyExecute obtains a committed quote and funds it, bound to the
// approved preview: the committed quote's input must be exactly the
// approved amount and its minimum delivery must clear minDelivered, the
// account state must be the one previewed (creating or not), a creation
// fee may not exceed maxCreationFee, and the wallet's estimate for the
// exact deposit must be payable and not materially above the fee shown.
// Planning again requires a current fiat rate, and the creation minimum is
// re-checked against the committed quote at that rate, before anything is
// stored or sent.
//
// An error means no operation was stored and no deposit sent; a local
// signature, a quote or an account record may exist. Once the operation is
// stored, the answer is the operation, with a deposit send that then failed
// recorded on its leg (RheaLeg.SendError). A refusal for bounds the fresh
// quote or fee moved past carries the code rheaPreviewAgainErr, and one for
// a first supply below the creation minimum rheaAmountTooSmallErr.
func (c *Core) rheaSupplyExecute(pw []byte, ap *rheaApproval, a *rheaSupplyArgs) (*RheaOp, error) {
	sourceAssetID, tokenID, atoms, creating := a.sourceAssetID, a.tokenID, a.atoms, a.creating
	if atoms == 0 {
		return nil, errors.New("no amount to supply")
	}
	floor, err := parseTokenAmount(a.minDelivered)
	if err != nil || floor.Sign() == 0 {
		return nil, errors.New("no previewed minimum delivery supplied")
	}
	var maxFee *big.Int
	if creating {
		if maxFee, err = parseTokenAmount(a.maxCreationFee); err != nil {
			return nil, errors.New("no previewed creation fee supplied")
		}
	}
	var crypter encrypt.Crypter
	if len(pw) > 0 {
		if crypter, err = c.encryptionKey(pw); err != nil {
			return nil, fmt.Errorf("password error: %w", err)
		}
		defer crypter.Close()
	}
	if creating && crypter == nil {
		return nil, errors.New("the app password is required to create the lending account")
	}

	ctx := c.ctx
	p, err := c.planSupply(ctx, sourceAssetID, tokenID, atoms, false, func(id rheaIdentity) (string, error) {
		return c.rheaCreationSig(crypter, id)
	})
	if err != nil {
		return nil, err
	}
	if p.creating != creating {
		return nil, newError(rheaPreviewAgainErr, "the lending account changed since the preview; preview again")
	}
	if p.creating && p.creationFee.Cmp(maxFee) > 0 {
		return nil, newError(rheaPreviewAgainErr, "the account creation fee rose to %s since the preview; preview again", p.creationFee)
	}
	if p.minDelivered.Cmp(floor) < 0 {
		return nil, newError(rheaPreviewAgainErr, "the rate moved: the committed quote guarantees only %s, below the previewed minimum of %s; preview again",
			p.minDelivered, floor)
	}
	quote := &p.resp.Quote
	if quote.DepositAddress == "" {
		return nil, errors.New("committed quote carries no deposit address")
	}
	if quote.DepositMemo != "" {
		return nil, errors.New("memo-mode deposits are not supported")
	}
	units := &p.wallet.Info().UnitInfo
	committedIn, err := fromIntentsAmountCeil(quote.AmountIn, units, p.source.Decimals)
	if err != nil {
		return nil, fmt.Errorf("bad committed amountIn: %w", err)
	}
	if committedIn != atoms {
		return nil, newError(rheaPreviewAgainErr, "the committed quote is for %s, not the approved %s; preview again",
			units.FormatAtoms(committedIn), units.FormatAtoms(atoms))
	}
	if err := c.connectAndUnlock(crypter, p.wallet); err != nil {
		return nil, err
	}
	if err := p.wallet.checkPeersAndSyncStatus(); err != nil {
		return nil, err
	}
	feeRate, err := c.legDepositFeeRate(p.wallet, quote.DepositAddress, atoms)
	if err != nil {
		return nil, err
	}
	if err := c.checkDepositFee(p.wallet, quote.DepositAddress, atoms, feeRate, a.fee); err != nil {
		return nil, err
	}
	envelope, err := p.resp.Envelope()
	if err != nil {
		return nil, fmt.Errorf("error persisting quote envelope: %w", err)
	}
	deadline, err := time.Parse(time.RFC3339, quote.Deadline)
	if err != nil {
		p.eng.log.Warnf("Unparseable quote deadline %q: %v", quote.Deadline, err)
		deadline = time.Now().Add(intentsDeadline(sourceAssetID))
	}

	op := &RheaOp{
		ID:                hex.EncodeToString(encode.RandomBytes(16)),
		PreviewID:         ap.id,
		Kind:              db.RheaOpSupply,
		State:             IntentsStateQuoted,
		AccountManager:    p.eng.dep.AccountManager,
		MCA:               p.mca,
		Identity:          string(p.identity.Identity),
		DerivationVersion: uint32(p.identity.Version),
		TokenID:           tokenID,
		WalletAssetID:     sourceAssetID,
		Amount:            p.delivered.String(),
		Creation:          p.creating,
		StartReading:      p.startReading,
		MinDelivered:      p.minDelivered.String(),
		ServiceDecimals:   decimalsOf(p.source.Decimals),
		TokenDecimals:     decimalsOf(p.decimals),
		Leg: &db.RheaLeg{
			DepositAddress:     quote.DepositAddress,
			OriginAsset:        p.source.AssetID,
			DestAsset:          p.dest.AssetID,
			AmountIn:           quote.AmountIn,
			AmountOut:          quote.AmountOut,
			MinAmountOut:       quote.MinAmountOut,
			Recipient:          p.recipient,
			CustomRecipientMsg: p.msg,
			RefundTo:           p.req.RefundTo,
			Deadline:           deadline,
			QuoteEnvelope:      envelope,
			Status:             IntentsStateQuoted,
		},
		USDIn:     parseUSD(quote.AmountInUsd),
		USDOut:    parseUSD(quote.AmountOutUsd),
		CreatedAt: time.Now(),
	}
	if p.creating {
		op.CreationFee = p.creationFee.String()
	}
	eng := p.eng
	var stored bool
	_, err = p.ieng.fundLeg(ctx, &legFunding{
		wallet:         p.wallet,
		depositAddress: quote.DepositAddress,
		atoms:          atoms,
		feeRate:        feeRate,
		persist: func() error {
			eng.opMtx.Lock()
			defer eng.opMtx.Unlock()
			// Every operation write holds opMtx, so rechecking the creation
			// guard here makes check-and-store atomic: of two concurrent
			// creation supplies for one identity, only the first to persist
			// is funded. The approval is claimed here too: a previewID
			// stored meanwhile stops the call before the send, with that
			// operation.
			if err := eng.claimApproval(ap); err != nil {
				return err
			}
			if op.Creation {
				if err := eng.checkCreationGuard(p.identity); err != nil {
					return err
				}
			}
			if err := eng.storeNewOp(op); err != nil {
				return fmt.Errorf("error persisting lending operation: %w", err)
			}
			stored = true
			eng.log.Infof("Committed supply %s: %s to %s %s (guaranteed delivery %s), deposit address %s, deadline %s",
				op.ID, units.FormatAtoms(atoms), p.market.Symbol, p.recipient, p.minDelivered,
				quote.DepositAddress, deadline.Format(time.RFC3339))
			return nil
		},
		recordSent: func(txID string, fee uint64, feeUSD float64) {
			eng.opMtx.Lock()
			defer eng.opMtx.Unlock()
			fresh, err := eng.db.RheaOp(op.ID)
			if err != nil {
				// The deposit moved; record it on the local copy.
				eng.log.Errorf("Error reloading lending operation %s after deposit: %v", op.ID, err)
				fresh = op
			}
			if fresh.State == IntentsStateQuoted {
				fresh.State = IntentsStateDepositSent
				fresh.Leg.Status = IntentsStateDepositSent
			}
			if fresh.Leg.DepositTxID == "" {
				fresh.Leg.DepositTxID = txID
			}
			if fresh.Leg.DepositTxFee == 0 {
				fresh.Leg.DepositTxFee, fresh.Leg.USDDepositFee = fee, feeUSD
			}
			if err := eng.storeOp(fresh); err != nil {
				eng.log.Errorf("Error storing lending operation %s after deposit: %v", op.ID, err)
			}
			op = fresh
		},
	})
	if err != nil {
		eng.pokeOps()
		if !stored {
			return nil, err
		}
		return eng.recordSendError(op, err), nil
	}
	eng.log.Infof("Supply %s deposit broadcast: %s tx %s", op.ID, unbip(sourceAssetID), op.Leg.DepositTxID)
	c.notify(newRheaOpNote(op, "Supply deposit sent",
		fmt.Sprintf("Supplying %s to the %s lending market. Deposit %s broadcast.",
			strings.ToUpper(unbip(sourceAssetID)), p.market.Symbol, op.Leg.DepositTxID), db.Poke))
	c.updateAssetBalance(sourceAssetID)
	eng.pokeOps()
	return op, nil
}

// opLeg returns a supply's 1Click leg. Until delivery the operation's
// state is the leg state.
func opLeg(op *RheaOp) *intentsLeg {
	return &intentsLeg{
		State:        op.State,
		Inferred:     op.Leg.Inferred,
		InferredFrom: op.Leg.InferredFrom,
		Deadline:     op.Leg.Deadline,
		DepositTxID:  op.Leg.DepositTxID,
		RefundReason: op.Leg.RefundReason,
	}
}

// setOpLeg copies a leg back to its operation. A delivered leg (1Click
// SUCCESS) moves the operation to DELIVERED for attribution, and so does
// any other terminal leg state once 1Click has listed NEAR transactions for
// the supply (RheaLeg.SawNearHashes): a delivery may have run, so neither a
// reported FAILED or REFUNDED, nor one inferred locally from a timeout or
// made final by retirement, ends the operation without receipt
// attribution. The caller sets SawNearHashes first. A supply attribution
// ended in a reported state (RheaOp.ReportedEnd) keeps that state.
func setOpLeg(op *RheaOp, l *intentsLeg) {
	op.Leg.Status = l.State
	op.Leg.Inferred = l.Inferred
	op.Leg.InferredFrom = l.InferredFrom
	op.Leg.RefundReason = l.RefundReason
	switch {
	case op.ReportedEnd != nil:
	case l.State == intents.StatusSuccess:
		op.State = db.RheaStateDelivered
	case op.Leg.SawNearHashes && legTerminal(l.State):
		op.State = db.RheaStateDelivered
	default:
		op.State = l.State
	}
}

// holdForAttribution moves a supply stored in a terminal leg state after
// 1Click listed NEAR transactions for it (one persisted before setOpLeg
// held such states, or an inferred state awaiting retirement) to
// DELIVERED for receipt attribution. It reports whether it changed the
// operation. A supply attribution ended in a reported state
// (RheaOp.ReportedEnd) is never moved back.
func holdForAttribution(o *RheaOp) bool {
	if !o.Leg.SawNearHashes || o.ReportedEnd != nil || supplyAttributing(o) || !legTerminal(o.State) {
		return false
	}
	o.State = db.RheaStateDelivered
	return true
}

// retireSupply makes a supply's inferred terminal leg state final. One
// whose expiry was inferred from QUOTED never had a deposit seen by the
// service; it ends unconfirmed (RheaLeg.Unconfirmed), not as unsent.
func retireSupply(o *RheaOp) bool {
	l := opLeg(o)
	fromQuoted := l.InferredFrom == IntentsStateQuoted
	if !l.retire() {
		return false
	}
	setOpLeg(o, l)
	if fromQuoted {
		o.Leg.Unconfirmed = true
	}
	return true
}

// supplyAttributing reports whether a supply's leg is done and its outcome
// is being attributed from receipts.
func supplyAttributing(op *RheaOp) bool {
	return op.State == db.RheaStateDelivered || op.State == db.RheaStateDeliveryUnresolved
}

// creditHolder returns the operation other than id that claims the
// delivery transaction or intent, or "" when none does. A failure to load
// the operations is reported as a holder, so the claim fails closed. The
// caller holds opMtx.
func (e *rheaEngine) creditHolder(id, tx, intent string) string {
	ops, err := e.db.RheaOps()
	if err != nil {
		e.log.Errorf("Error loading lending operations to check delivery claims: %v", err)
		return "(operations unavailable)"
	}
	for _, op := range ops {
		if op.ID == id || op.Leg == nil {
			continue
		}
		if op.Leg.CreditedTx == tx || (intent != "" && op.Leg.CreditedIntent == intent) {
			return op.ID
		}
	}
	return ""
}

// listedHashes returns every NEAR transaction listed for a supply leg:
// leg.ListedNearTxHashes, then any of leg.NearTxHashes and current not yet
// in it, in order, with at most one entry over rheaMaxReportedHashes.
func listedHashes(leg *db.RheaLeg, current []string) []string {
	all := make([]string, 0, len(leg.ListedNearTxHashes)+len(leg.NearTxHashes)+len(current))
	all = append(all, leg.ListedNearTxHashes...)
	all = append(all, leg.NearTxHashes...)
	all = append(all, current...)
	return boundHashes(all)
}

// recordListed records a 1Click transaction list on a supply leg before it
// replaces NearTxHashes: it sets SawNearHashes and adds the list to the
// union. The first list recorded on a leg that had never seen a
// transaction starts a complete union (RheaLeg.ListedComplete).
func recordListed(leg *db.RheaLeg, hashes []string) {
	if len(hashes) > 0 && !leg.SawNearHashes && len(leg.NearTxHashes) == 0 && len(leg.ListedNearTxHashes) == 0 {
		leg.ListedComplete = true
	}
	// A transaction listed again is read like any other: its unknown
	// record no longer holds.
	leg.UnknownNearTxs = slices.DeleteFunc(leg.UnknownNearTxs, func(u db.RheaUnknownTx) bool {
		return slices.Contains(hashes, u.Hash)
	})
	leg.SawNearHashes = leg.SawNearHashes || len(leg.NearTxHashes) > 0 || len(hashes) > 0
	leg.ListedNearTxHashes = listedHashes(leg, hashes)
}

// excludedHashes returns the dropped transactions of a supply leg recorded
// unknown on every endpoint (RheaLeg.UnknownNearTxs) that are not on
// current, in record order. They are not read while they stay dropped.
func excludedHashes(leg *db.RheaLeg, current []string) []string {
	var out []string
	for _, u := range leg.UnknownNearTxs {
		if !slices.Contains(current, u.Hash) {
			out = append(out, u.Hash)
		}
	}
	return out
}

// addUnknownTxs records new unknown-everywhere observations on a leg,
// skipping a hash already recorded, and reports whether it added any.
func addUnknownTxs(leg *db.RheaLeg, us []db.RheaUnknownTx) bool {
	var added bool
	for _, u := range us {
		if slices.ContainsFunc(leg.UnknownNearTxs, func(x db.RheaUnknownTx) bool { return x.Hash == u.Hash }) {
			continue
		}
		leg.UnknownNearTxs = append(leg.UnknownNearTxs, u)
		added = true
	}
	return added
}

// rheaMaxReportedHashes bounds each hash list of a 1Click status that
// attribution reads, and the union of the transaction lists. A longer list leaves the operation unresolved without
// a read per hash.
const rheaMaxReportedHashes = 8

// boundHashes drops empty and repeated hashes, keeping the reported order,
// and keeps at most one more than rheaMaxReportedHashes, so a list over the
// bound is still recognized as one.
func boundHashes(hs []string) []string {
	out := make([]string, 0, len(hs))
	seen := make(map[string]bool, len(hs))
	for _, h := range hs {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
		if len(out) > rheaMaxReportedHashes {
			break
		}
	}
	return out
}

// legStatus reads the 1Click status of an operation's leg. A status whose
// quote describes a different swap than the committed one (deposit
// address, assets, input amount, recipient, or recipient message) is
// rejected, and both hash lists are bounded and deduplicated.
func (e *rheaEngine) legStatus(ctx context.Context, ieng *intentsEngine, op *RheaOp) (*intents.StatusResponse, error) {
	st, err := ieng.client.Status(ctx, op.Leg.DepositAddress)
	if err != nil {
		return nil, err
	}
	if err := statusMatchesLeg(st, op.Leg); err != nil {
		return nil, fmt.Errorf("1Click status for %s rejected: %w", op.ID, err)
	}
	st.SwapDetails.NearTxHashes = boundHashes(st.SwapDetails.NearTxHashes)
	st.SwapDetails.IntentHashes = boundHashes(st.SwapDetails.IntentHashes)
	return st, nil
}

// statusMatchesLeg checks the quote a status carries, when it carries one,
// against the leg's committed quote. Fields the leg did not record are not
// compared.
func statusMatchesLeg(st *intents.StatusResponse, leg *db.RheaLeg) error {
	q := st.QuoteResponse
	if q == nil {
		return nil
	}
	mismatch := func(field, got, want string, fold bool) error {
		if want == "" || got == want || (fold && strings.EqualFold(got, want)) {
			return nil
		}
		return fmt.Errorf("the status quote's %s is %q, not the committed %q", field, got, want)
	}
	for _, err := range []error{
		mismatch("deposit address", q.Quote.DepositAddress, leg.DepositAddress, true),
		mismatch("origin asset", q.Request.OriginAsset, leg.OriginAsset, false),
		mismatch("destination asset", q.Request.DestinationAsset, leg.DestAsset, false),
		mismatch("input amount", q.Quote.AmountIn, leg.AmountIn, false),
		mismatch("recipient", q.Request.Recipient, leg.Recipient, true),
		mismatch("recipient message", q.Request.CustomRecipientMsg, leg.CustomRecipientMsg, false),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// updateOp applies f to the stored operation under opMtx and stores it when
// f reports a change. It returns the stored operation, or nil when nothing
// changed.
//
// A dismissed operation is never changed, so a poll in flight when the user
// dismissed it cannot overwrite the dismissal or reactivate it. A state
// change restarts the operation's attribution backoff, and leaving the
// pending-business states ends its resubmission interval.
func (e *rheaEngine) updateOp(id string, f func(op *RheaOp) bool) (*RheaOp, error) {
	e.opMtx.Lock()
	defer e.opMtx.Unlock()
	op, err := e.db.RheaOp(id)
	if err != nil {
		return nil, err
	}
	if op.Dismissal != nil {
		return nil, nil
	}
	prev := op.State
	if !f(op) {
		return nil, nil
	}
	if err := e.storeOp(op); err != nil {
		return nil, err
	}
	if op.State != prev {
		e.clearAttributionBackoff(id)
		if !db.RheaPendingBusinessStates[op.State] {
			e.clearResubmitInterval(id)
		}
	}
	return op, nil
}

// pollOps drives every active operation and returns how many were active,
// so the caller can park the poller when none are. loaded is false when the
// active set could not be read.
func (e *rheaEngine) pollOps(ctx context.Context) (active int, loaded bool) {
	ops, err := e.db.ActiveRheaOps()
	if err != nil {
		e.log.Errorf("Error loading active lending operations: %v", err)
		return 0, false
	}
	for _, op := range ops {
		if ctx.Err() != nil {
			return active, true
		}
		active++
		var err error
		switch op.Kind {
		case db.RheaOpSupply:
			err = e.pollSupply(ctx, op)
		case db.RheaOpWithdraw, db.RheaOpSweep:
			err = e.pollWithdraw(ctx, op)
		}
		if err != nil {
			e.log.Meter("op-err:"+op.ID, 2*time.Minute).Errorf("Error refreshing lending operation %s: %v", op.ID, err)
		}
	}
	return active, true
}

// pollSupply advances a supply: its 1Click leg under the shared leg rules,
// then attribution once delivered.
func (e *rheaEngine) pollSupply(ctx context.Context, op *RheaOp) error {
	if op.Leg == nil {
		return errors.New("supply without a 1Click leg")
	}
	if supplyAttributing(op) {
		return e.backoffOnError(ctx, op, e.pollAttributing(ctx, op))
	}
	if op.Leg.SawNearHashes && legTerminal(op.State) {
		updated, err := e.updateOp(op.ID, holdForAttribution)
		if err != nil {
			return err
		}
		if updated != nil {
			e.log.Infof("Supply %s: %s after 1Click listed NEAR transactions; attributing from receipts", op.ID, op.Leg.Status)
			e.notifyOp(updated)
			return e.backoffOnError(ctx, updated, e.pollAttributing(ctx, updated))
		}
		return nil
	}
	ieng, err := e.oneClick()
	if err != nil {
		return err
	}
	// The status is read before an inferred state is made final, so a
	// supply that spent its correction window offline gets one more look.
	status, err := e.legStatus(ctx, ieng, op)
	if err != nil && !errors.Is(err, intents.ErrSwapNotFound) {
		return err
	}
	reported := err == nil && status.Status != intents.StatusPendingDeposit
	if (!reported || !opLeg(op).canAdopt(status.Status)) && opLeg(op).retireDue(e.now()) {
		updated, err := e.updateOp(op.ID, retireSupply)
		if err == nil && updated != nil {
			e.log.Infof("Supply %s retired: no service status superseded the inferred state", op.ID)
			e.notifyOp(updated)
		}
		return err
	}
	if !reported {
		if !e.applyOpRejection(ctx, op) {
			e.applyOpTimeout(op.ID)
		}
		return nil
	}
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		l := opLeg(o)
		if supplyAttributing(o) || !l.canAdopt(status.Status) {
			return false
		}
		hashes, intentHashes := status.SwapDetails.NearTxHashes, status.SwapDetails.IntentHashes
		changed := l.State != status.Status || l.Inferred || !sameStrings(hashes, o.Leg.NearTxHashes) ||
			!sameStrings(intentHashes, o.Leg.IntentHashes)
		if !changed {
			return false
		}
		prev := o.State
		// Recorded before the list is replaced, so a later empty list
		// cannot erase that 1Click once named NEAR transactions. A refund
		// reported with NEAR transactions may follow a delivery the
		// recipient kept, and once 1Click has named NEAR transactions a
		// delivery may have run, so setOpLeg sends a FAILED or REFUNDED
		// status to receipt attribution: the operation ends REFUNDED only
		// on the evidence pollAttributing and attributeOp require (the
		// delivery returned to the verifier in full, or no transaction
		// 1Click ever listed carrying it), and never ends FAILED there.
		recordListed(o.Leg, hashes)
		l.adopt(status.Status)
		if r := status.SwapDetails.RefundReason; r != "" {
			l.RefundReason = r
		}
		setOpLeg(o, l)
		o.Leg.NearTxHashes, o.Leg.IntentHashes = hashes, intentHashes
		if status.Status == intents.StatusRefunded {
			o.Leg.RefundTxIDs = refundTxHashes(status.SwapDetails.OriginChainTxs, o.Leg.DepositTxID)
		}
		if o.State != prev {
			e.log.Infof("Supply %s: %s → %s", o.ID, prev, o.State)
		}
		return true
	})
	if err != nil {
		return err
	}
	if updated != nil {
		e.notifyOp(updated)
		if updated.State == intents.StatusRefunded && e.c != nil {
			e.c.updateAssetBalance(updated.WalletAssetID)
			e.recordLegPayout(updated)
		}
		if updated.State == db.RheaStateDelivered {
			if status.Status != intents.StatusSuccess {
				return e.backoffOnError(ctx, updated, e.pollAttributing(ctx, updated))
			}
			return e.attributeOp(ctx, updated, status)
		}
	}
	if fresh, err := e.db.RheaOp(op.ID); err == nil && !legTerminal(fresh.State) && !supplyAttributing(fresh) {
		e.applyOpTimeout(op.ID)
	}
	return nil
}

// notifyOp announces a supply's new state. A supply whose expiry was
// inferred with no deposit seen is still followed, so it is announced as
// being checked; when it ends unconfirmed, that is announced.
func (e *rheaEngine) notifyOp(op *RheaOp) {
	if op.State == IntentsStateExpired && op.Leg != nil {
		switch {
		case op.Leg.Unconfirmed:
			e.notify(newRheaOpNote(op, "Supply couldn't be confirmed",
				fmt.Sprintf("Supply %s: no sign of the deposit arriving", op.ID), db.WarningLevel))
			return
		case op.Leg.Inferred && op.Leg.InferredFrom == IntentsStateQuoted:
			e.notify(newRheaOpNote(op, "Checking on supply",
				fmt.Sprintf("Supply %s: checking whether its deposit was sent", op.ID), db.Data))
			return
		}
	}
	subject := "Supply update"
	severity := db.Data
	switch op.State {
	case db.RheaStateSupplied:
		subject, severity = "Supplied", db.Success
	case db.RheaStatePartial, db.RheaStateStranded:
		subject, severity = "Supply needs attention", db.WarningLevel
	case db.RheaStateDeliveryUnresolved, intents.StatusFailed:
		subject, severity = "Supply needs attention", db.ErrorLevel
	case intents.StatusRefunded:
		subject, severity = "Supply refunded", db.WarningLevel
	case IntentsStateExpired:
		subject, severity = "Supply expired", db.WarningLevel
	}
	e.notify(newRheaOpNote(op, subject, fmt.Sprintf("Supply %s: %s", op.ID,
		strings.ToLower(strings.ReplaceAll(op.State, "_", " "))), severity))
}

// applyOpRejection fails a supply whose deposit the origin chain rejected.
func (e *rheaEngine) applyOpRejection(ctx context.Context, op *RheaOp) bool {
	if e.c == nil || !e.c.depositRejected(ctx, opLeg(op), op.WalletAssetID) {
		return false
	}
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		l := opLeg(o)
		if !l.applyRejection() {
			return false
		}
		setOpLeg(o, l)
		return true
	})
	if err != nil || updated == nil {
		return false
	}
	e.log.Warnf("Supply %s marked DEPOSIT_FAILED: deposit tx %s was rejected on-chain", op.ID, op.Leg.DepositTxID)
	e.notifyOp(updated)
	e.c.updateAssetBalance(op.WalletAssetID)
	return true
}

// applyOpTimeout applies the shared deadline timeout to a supply's leg.
func (e *rheaEngine) applyOpTimeout(id string) {
	var outcome legTimeout
	updated, err := e.updateOp(id, func(o *RheaOp) bool {
		if supplyAttributing(o) {
			return false
		}
		l := opLeg(o)
		if outcome = l.applyTimeout(e.now()); outcome == legTimeoutNone {
			return false
		}
		if outcome == legTimeoutExpired {
			// A supply is stored before its deposit is sent, so one with
			// no transaction ID may still have been sent. Its expiry is
			// inferred, and the leg is followed until the service reports
			// or the correction window closes (retireSupply).
			l.Inferred, l.InferredFrom = true, IntentsStateQuoted
			l.RefundReason = ""
		}
		setOpLeg(o, l)
		return true
	})
	if err != nil {
		e.log.Errorf("Error applying the timeout to supply %s: %v", id, err)
		return
	}
	if updated == nil {
		return
	}
	if updated.State == db.RheaStateDelivered {
		// Held by setOpLeg: 1Click listed NEAR transactions earlier, so
		// the next pass attributes the receipts instead.
		e.log.Warnf("Supply %s timed out as %s after 1Click listed NEAR transactions; attributing from receipts (%s)",
			id, updated.Leg.Status, updated.Leg.RefundReason)
	} else {
		e.log.Warnf("Supply %s timed out: %s (%s)", id, updated.State, updated.Leg.RefundReason)
	}
	e.notifyOp(updated)
}

// pollAttributing keeps a delivered supply's 1Click view current while its
// outcome is attributed: the reported status is recorded on the leg, and a
// corrected list of NEAR transactions replaces the old one and restarts
// attribution, which otherwise backs off while it stays unresolved. A
// reported REFUNDED with no listed transaction carrying the delivery ends
// the operation REFUNDED; a reported FAILED with that evidence leaves it
// unresolved with final evidence (see attributeOp). A 1Click
// refund reported after a located delivery (the recipient rejected it and
// the verifier refunded the deposit, U3) ends the operation as REFUNDED
// only on positive evidence: a unique, final, fully readable delivery
// transaction whose verifier → recipient transfer was returned in full
// (RheaLeg.VerifierRefunded) and no receipts showing the recipient kept
// tokens (RheaLeg.Received). Every listed transaction is examined before
// either ending is considered; missing or unreadable evidence is never
// taken as proof nothing was received.
//
// The attribution backoff is checked before any network read, the 1Click
// status included, so an operation that stays unresolved costs a few reads
// per backoff interval.
func (e *rheaEngine) pollAttributing(ctx context.Context, op *RheaOp) error {
	if !e.attributionDue(op.ID) {
		return nil
	}
	ieng, err := e.oneClick()
	if err != nil {
		return err
	}
	status, err := e.legStatus(ctx, ieng, op)
	if err != nil {
		e.log.Meter("attr-status:"+op.ID, 10*time.Minute).Warnf("1Click status for supply %s unavailable: %v", op.ID, err)
		status = nil
	}
	if status != nil {
		hs, ihs := status.SwapDetails.NearTxHashes, status.SwapDetails.IntentHashes
		updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			if !supplyAttributing(o) {
				return false
			}
			// The reported status is recorded, so an ending on it is
			// checked against the latest report under opMtx.
			statusChanged := o.Leg.Status != status.Status || o.Leg.Inferred
			if statusChanged {
				o.Leg.Status = status.Status
				o.Leg.Inferred, o.Leg.InferredFrom = false, ""
				if r := status.SwapDetails.RefundReason; r != "" {
					o.Leg.RefundReason = r
				}
			}
			if sameStrings(hs, o.Leg.NearTxHashes) && sameStrings(ihs, o.Leg.IntentHashes) {
				return statusChanged
			}
			// A change to either list replaces both, an empty list
			// included: evidence 1Click withdrew is never kept, and an old
			// intent list never authorizes a new transaction list. The
			// refund proof, the received mark, the final-evidence mark,
			// and the no-account proof hold only for the lists they were
			// established on.
			recordListed(o.Leg, hs)
			o.Leg.NearTxHashes, o.Leg.IntentHashes = hs, ihs
			o.Leg.VerifierRefunded = false
			o.Leg.Received = false
			o.EvidenceFinal = false
			o.NoAccountProof = nil
			return true
		})
		if err != nil {
			return err
		}
		if updated != nil {
			op = updated
		}
	}
	// Without a status read in this pass the stored list may be stale: it
	// is attributed, but establishes no new no-account proof.
	if err := e.attributeOp(ctx, op, status); err != nil {
		return err
	}
	if status == nil || status.Status != intents.StatusRefunded {
		return nil
	}
	var refunded bool
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !supplyAttributing(o) || !o.Leg.VerifierRefunded || o.Leg.Received {
			return false
		}
		o.State = intents.StatusRefunded
		o.Leg.Status = intents.StatusRefunded
		if r := status.SwapDetails.RefundReason; r != "" {
			o.Leg.RefundReason = r
		}
		o.Notes = "the delivery was returned to the verifier and 1Click refunded the deposit"
		refunded = true
		return true
	})
	if err != nil {
		return err
	}
	if !refunded {
		if fresh, err := e.db.RheaOp(op.ID); err == nil && supplyAttributing(fresh) {
			e.log.Meter("attr-refund:"+op.ID, 30*time.Minute).Warnf(
				"1Click reports supply %s refunded, but no attributable receipts show the delivery returned to the verifier; keeping it unresolved", op.ID)
		}
		return nil
	}
	e.clearAttributionBackoff(updated.ID)
	e.log.Infof("Supply %s refunded: the verifier took the delivery back and 1Click refunded the deposit", updated.ID)
	e.notifyOp(updated)
	if e.c != nil {
		e.c.updateAssetBalance(updated.WalletAssetID)
	}
	return nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Attribution backoff: an unresolved operation is retried after a delay
// that doubles from rheaAttrMinDelay to rheaAttrMaxDelay. The delay covers
// every network read of the retry, so an operation that never resolves
// costs a few reads every two hours. A state change restarts it
// (updateOp).
const (
	rheaAttrMinDelay = 30 * time.Second
	rheaAttrMaxDelay = 2 * time.Hour
)

func (e *rheaEngine) attributionDue(id string) bool {
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	next, ok := e.attrNext[id]
	return !ok || !e.now().Before(next)
}

// backoff doubles an operation's attribution delay, bounded by
// rheaAttrMinDelay and the cap maxDelay returns for the operation, and
// schedules the next attempt. The stored operation is reloaded under opMtx
// and the schedule written under attrMtx (the engine's lock order), and
// nothing is scheduled for an operation that is missing, dismissed, or no
// longer on a path that reads the schedule (usesAttributionBackoff): a pass
// that finishes after a dismissal or a state change, holding an operation
// read before it, leaves no key behind.
// It returns the new delay and whether one was scheduled.
func (e *rheaEngine) backoff(id string, maxDelay func(*RheaOp) time.Duration) (time.Duration, bool) {
	e.opMtx.Lock()
	defer e.opMtx.Unlock()
	op, err := e.db.RheaOp(id)
	if err != nil || !usesAttributionBackoff(op) {
		return 0, false
	}
	limit := maxDelay(op)
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	d := e.attrDelay[id] * 2
	if d < rheaAttrMinDelay {
		d = rheaAttrMinDelay
	}
	if d > limit {
		d = limit
	}
	e.attrDelay[id] = d
	e.attrNext[id] = e.now().Add(d)
	return d, true
}

// deferAttribution backs off an operation whose evidence is inconclusive.
func (e *rheaEngine) deferAttribution(id, reason string) {
	if d, ok := e.backoff(id, func(*RheaOp) time.Duration { return rheaAttrMaxDelay }); ok {
		e.log.Debugf("Lending operation %s: next attempt in %s: %s", id, d, reason)
	}
}

// backoffOnError backs off an operation after a due pass failed, and
// returns the error. A business that may still be admitted (judged from
// the stored operation, not op, which may predate a state change) backs
// off at most rheaResubmitInterval, so its submission is followed promptly
// once the failure clears. A canceled pass is not a failure.
func (e *rheaEngine) backoffOnError(ctx context.Context, op *RheaOp, err error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	d, ok := e.backoff(op.ID, func(o *RheaOp) time.Duration {
		if db.RheaPendingBusinessStates[o.State] {
			return rheaResubmitInterval
		}
		return rheaAttrMaxDelay
	})
	if ok {
		e.log.Warnf("Lending operation %s: next attempt in %s after an error: %v", op.ID, d, err)
	} else {
		e.log.Warnf("Lending operation %s: pass failed after it left the active set: %v", op.ID, err)
	}
	return err
}

// usesAttributionBackoff reports whether an operation is in a state whose
// pass reads its attribution backoff (attributionDue): a supply being
// attributed, a withdrawal or sweep resolving its submission, a sweep in
// EXECUTED, and a withdrawal or sweep leg in REFUNDED. Other active states
// (a 1Click leg in flight, for one) never read it.
func usesAttributionBackoff(op *RheaOp) bool {
	if op.Dismissal != nil {
		return false
	}
	if op.Kind == db.RheaOpSupply {
		return supplyAttributing(op)
	}
	return resolvingSubmission(op) || (op.Kind == db.RheaOpSweep && op.State == db.RheaStateExecuted) ||
		op.State == intents.StatusRefunded
}

// retryAt returns when an operation's next attribution attempt is
// scheduled, if it is backing off.
func (e *rheaEngine) retryAt(id string) (time.Time, bool) {
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	next, ok := e.attrNext[id]
	if !ok || !e.now().Before(next) {
		return time.Time{}, false
	}
	return next, true
}

// stampRetryAt sets RetryAt on the operations that are backing off, only
// in a state whose pass reads the schedule (usesAttributionBackoff).
func (e *rheaEngine) stampRetryAt(ops []*RheaOp) {
	for _, op := range ops {
		op.RetryAt = nil
		if !usesAttributionBackoff(op) {
			continue
		}
		if t, ok := e.retryAt(op.ID); ok {
			op.RetryAt = &t
		}
	}
}

func (e *rheaEngine) clearAttributionBackoff(id string) {
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	delete(e.attrDelay, id)
	delete(e.attrNext, id)
}

// clearResubmitInterval drops an operation's resubmission interval once it
// can no longer be resubmitted.
func (e *rheaEngine) clearResubmitInterval(id string) {
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	delete(e.attrNext, rheaResubmitKey(id))
}

// supplyAttribution is the outcome of a delivery read from receipts.
type supplyAttribution struct {
	State     string
	MCA       string
	Delivered *big.Int
	Fees      *big.Int
	Supplied  *big.Int
	Stranded  *big.Int
	Refunds   []db.RheaRefund
	Reason    string
	// Received is set when the receipts show the recipient kept some of
	// the delivery, which a later 1Click refund would contradict.
	Received bool
	// VerifierRefunded is set when the receipts show the verifier →
	// recipient transfer returned in full, the evidence a later 1Click
	// refund needs.
	VerifierRefunded bool
	// final is set when the outcome rests on a final, fully reported tree
	// whose events were all readable, so rereading it cannot change the
	// outcome.
	final bool
	// unreadable marks an outcome left unresolved because the tree's
	// events could not be decoded.
	unreadable bool
	// feeExcess describes account manager fees above the previewed
	// creation fee.
	feeExcess string
	// tx and intent identify the delivery attributed, when one was
	// selected.
	tx, intent string
}

// supplyAttributionParams names what a delivery must show.
type supplyAttributionParams struct {
	dep           *rhea.Deployment
	verifier      string
	recipient     string // the MCA, or the account manager for a creation
	mca           string // the existing MCA, empty for a creation
	tokenID       string
	msg           string
	extraDecimals uint8
	// intents are the intent hashes 1Click reported for the swap. When
	// set, the delivery's verifier withdrawal must carry one of them.
	intents map[string]bool
	// minDelivered is the delivery floor the user accepted; nil for none.
	minDelivered *big.Int
	// creationFee is the creation fee previewed for a creating supply; nil
	// for none.
	creationFee *big.Int
}

func unresolved(reason string, args ...any) *supplyAttribution {
	return &supplyAttribution{State: db.RheaStateDeliveryUnresolved, Reason: fmt.Sprintf(reason, args...)}
}

// unreadableEvents is an unresolved outcome caused by events that could not
// be decoded.
func unreadableEvents(reason string, args ...any) *supplyAttribution {
	x := unresolved(reason, args...)
	x.unreadable = true
	return x
}

// attributeSupply reads a delivery's outcome from the receipt tree of the
// NEAR transaction that carried it. The tree must be final and fully
// reported. Every hop the delivery must have made has to show its
// ft_transfer_call resolution; a missing one is missing evidence, never
// full use. Outcomes:
//
//   - SUPPLIED: everything that reached the MCA was supplied, and Burrow's
//     deposit event for the MCA matches.
//   - PARTIAL: part was supplied and the rest refunded into the MCA.
//   - STRANDED: nothing was supplied and everything that reached the MCA
//     was refunded into it.
//   - DELIVERY_UNRESOLVED: anything else, including refunds that went to
//     the verifier or the account manager rather than the MCA.
func attributeSupply(tree *rhea.TxTree, p *supplyAttributionParams) *supplyAttribution {
	if err := tree.Complete(); err != nil {
		return unresolved("delivery receipts not final: %v", err)
	}
	if err := tree.EvidenceAvailable(); err != nil {
		return unresolved("delivery receipts not fully reported: %v", err)
	}
	x := attributeFinalTree(tree, p)
	x.final = !x.unreadable
	return x
}

// attributeFinalTree is attributeSupply for a tree already known to be
// final and fully reported.
func attributeFinalTree(tree *rhea.TxTree, p *supplyAttributionParams) *supplyAttribution {
	ws, err := tree.VerifierWithdrawals(p.verifier)
	if err != nil {
		return unreadableEvents("verifier events unreadable: %v", err)
	}
	var w *rhea.VerifierWithdrawal
	for _, x := range ws {
		if x.ReceiverID == p.recipient && x.Token == p.tokenID && x.Msg == p.msg {
			if w != nil {
				return unresolved("more than one delivery to %s in %s", p.recipient, tree.Hash)
			}
			w = x
		}
	}
	if w == nil {
		return unresolved("no delivery to %s with this operation's message in %s", p.recipient, tree.Hash)
	}
	// The selected withdrawal itself must belong to this swap: its intent
	// hash on the list 1Click reported for it.
	if p.intents != nil && (w.IntentHash == "" || !p.intents[w.IntentHash]) {
		return unresolved("the delivery in %s belongs to intent %q, not one reported for this swap", tree.Hash, w.IntentHash)
	}
	if p.minDelivered != nil && w.Amount.Cmp(p.minDelivered) < 0 {
		return unresolved("the delivery of %s in %s is below the accepted floor of %s", w.Amount, tree.Hash, p.minDelivered)
	}
	res, err := tree.ResolvedTransfers()
	if err != nil {
		return unreadableEvents("transfer resolutions unavailable: %v", err)
	}
	find := func(sender, receiver string) (*rhea.ResolvedTransfer, error) {
		var hit *rhea.ResolvedTransfer
		for _, r := range res {
			if r.Token == p.tokenID && r.SenderID == sender && r.ReceiverID == receiver {
				if hit != nil {
					return nil, fmt.Errorf("more than one %s → %s transfer", sender, receiver)
				}
				hit = r
			}
		}
		if hit == nil {
			return nil, fmt.Errorf("missing evidence: no resolution for the %s → %s transfer", sender, receiver)
		}
		return hit, nil
	}
	out := &supplyAttribution{Delivered: w.Amount, Fees: new(big.Int), tx: tree.Hash, intent: w.IntentHash}

	hop1, err := find(p.verifier, p.recipient)
	if err != nil {
		return unresolved("%v", err)
	}
	if hop1.Amount.Cmp(w.Amount) != 0 {
		return unresolved("delivery transfer of %s does not match the withdrawal of %s", hop1.Amount, w.Amount)
	}
	received := hop1.Used.Sign() > 0
	if r := hop1.Refunded(); r.Sign() > 0 {
		x := unresolved("%s refunded to the verifier", r)
		x.Refunds = []db.RheaRefund{{Account: p.verifier, Amount: r.String()}}
		x.Received = received
		x.VerifierRefunded = !received
		return x
	}
	out.Received = received
	// Every outcome past this point has the recipient keeping tokens.
	unresolvedReceived := func(reason string, args ...any) *supplyAttribution {
		x := unresolved(reason, args...)
		x.Received = true
		return x
	}

	mca, reached := p.mca, hop1.Used
	if p.mca == "" {
		fees, err := tree.AccountManagerFees(p.dep.AccountManager)
		if err != nil {
			x := unresolvedReceived("account manager events unreadable: %v", err)
			x.unreadable = true
			return x
		}
		for _, f := range fees {
			if f.TokenID != p.tokenID {
				return unresolvedReceived("account manager fee in %s", f.TokenID)
			}
			out.Fees.Add(out.Fees, f.Amount)
		}
		var hop2 *rhea.ResolvedTransfer
		for _, r := range res {
			if r.Token == p.tokenID && r.SenderID == p.dep.AccountManager && p.dep.IsMCA(r.ReceiverID) {
				if hop2 != nil {
					return unresolvedReceived("more than one transfer from the account manager to an MCA")
				}
				hop2 = r
			}
		}
		if hop2 == nil {
			return unresolvedReceived("missing evidence: no resolution for the transfer to the new account")
		}
		mca = hop2.ReceiverID
		want := new(big.Int).Sub(hop1.Used, out.Fees)
		if hop2.Amount.Cmp(want) != 0 {
			return unresolvedReceived("transfer to the new account of %s does not match the delivery net of fees, %s", hop2.Amount, want)
		}
		if r := hop2.Refunded(); r.Sign() > 0 {
			x := unresolvedReceived("%s returned to the account manager", r)
			x.Refunds = []db.RheaRefund{{Account: p.dep.AccountManager, Amount: r.String()}}
			x.MCA = mca
			return x
		}
		reached = hop2.Used
	}
	out.MCA = mca
	if reached.Sign() == 0 {
		return unresolvedReceived("nothing reached the account")
	}
	hop3, err := find(mca, p.dep.Burrow)
	if err != nil {
		x := unresolvedReceived("%v", err)
		x.MCA = mca
		return x
	}
	if hop3.Amount.Cmp(reached) != 0 {
		x := unresolvedReceived("supply transfer of %s does not match the %s that reached the account", hop3.Amount, reached)
		x.MCA = mca
		return x
	}
	evs, err := tree.BurrowEvents(p.dep.Burrow)
	if err != nil {
		x := unresolvedReceived("Burrow events unreadable: %v", err)
		x.unreadable = true
		return x
	}
	deposited := new(big.Int)
	for _, ev := range evs {
		if ev.Event == rhea.BurrowEventDeposit && ev.AccountID == mca && ev.TokenID == p.tokenID {
			deposited.Add(deposited, ev.Amount)
		}
	}
	if deposited.Cmp(rhea.ToInternal(hop3.Used, p.extraDecimals)) != 0 {
		x := unresolvedReceived("Burrow recorded a deposit of %s internal units for %s supplied", deposited, hop3.Used)
		x.MCA = mca
		return x
	}
	out.Supplied = new(big.Int).Set(hop3.Used)
	out.Stranded = hop3.Refunded()
	switch {
	case out.Stranded.Sign() == 0:
		out.State = db.RheaStateSupplied
	case out.Supplied.Sign() > 0:
		out.State = db.RheaStatePartial
		out.Refunds = []db.RheaRefund{{Account: mca, Amount: out.Stranded.String()}}
		out.Reason = fmt.Sprintf("%s supplied, %s refunded into the account", out.Supplied, out.Stranded)
	default:
		out.State = db.RheaStateStranded
		out.Refunds = []db.RheaRefund{{Account: mca, Amount: out.Stranded.String()}}
		out.Reason = fmt.Sprintf("%s refunded into the account", out.Stranded)
	}
	// The account manager takes its fees on chain; one above the previewed
	// creation fee does not change what reached Burrow, and is noted.
	if p.creationFee != nil && out.Fees.Cmp(p.creationFee) > 0 {
		out.feeExcess = fmt.Sprintf("the account manager took %s in fees, more than the previewed creation fee of %s", out.Fees, p.creationFee)
		out.Reason = strings.TrimPrefix(out.Reason+"; "+out.feeExcess, "; ")
	}
	return out
}

// deliveryReceipt returns the receipt of the one verifier withdrawal in
// tree that delivers the operation's token to its recipient with its
// message, under an intent reported for the swap, or "" when there is not
// exactly one.
func deliveryReceipt(tree *rhea.TxTree, p *supplyAttributionParams) string {
	ws, err := tree.VerifierWithdrawals(p.verifier)
	if err != nil {
		return ""
	}
	var root string
	for _, w := range ws {
		if w.ReceiverID != p.recipient || w.Token != p.tokenID || w.Msg != p.msg || (p.intents != nil && !p.intents[w.IntentHash]) {
			continue
		}
		if root != "" {
			return ""
		}
		root = w.ReceiptID
	}
	return root
}

// attributeOp attributes a delivered supply from the receipt trees of every
// NEAR transaction 1Click has listed for it (RheaLeg.ListedNearTxHashes and
// the current list), refreshing the current list from 1Click when it is
// empty. A delivery is credited only from a transaction and an intent on
// the same current pair of lists. A transaction 1Click listed earlier but
// no longer lists can only block: it must read final and fully reported
// and carry no delivery to the recipient with this operation's message,
// or be recorded unknown on every endpoint past the quote deadline
// (RheaLeg.UnknownNearTxs), or the supply stays unresolved. A union over
// the bound with a current list within it reads the current list only: a
// final delivery there makes the supply dismissible (EvidenceFinal), and is
// not credited.
//
// status is the 1Click status read in the current pass, already recorded on
// the operation, or nil when none was read. Only a list from a status read
// in the pass establishes a no-account proof. When the status is a
// reported REFUNDED or FAILED, the union is complete
// (RheaLeg.ListedComplete), every transaction in it, the operation's own
// deposit included, reads final and fully reported or is excluded as
// unknown, and none carries a delivery to the recipient with this
// operation's token and message under any intent: a REFUNDED then ends the
// operation (RheaOp.ReportedEnd), with no ledger events, and a FAILED
// leaves it unresolved with final evidence, still polled in case 1Click
// recovers the swap. The REFUNDED ending trusts 1Click's report, as
// adopting a terminal status for a supply with no listed transactions
// does. Every outcome is stored only if the current lists, the union and
// the exclusions still match the ones read, and an outcome resting on the
// reported status only if the recorded status does too.
func (e *rheaEngine) attributeOp(ctx context.Context, op *RheaOp, status *intents.StatusResponse) error {
	hashes, intentHashes := op.Leg.NearTxHashes, op.Leg.IntentHashes
	if len(hashes) == 0 && status == nil {
		ieng, err := e.oneClick()
		if err != nil {
			return err
		}
		if status, err = e.legStatus(ctx, ieng, op); err != nil {
			return err
		}
		hashes, intentHashes = status.SwapDetails.NearTxHashes, status.SwapDetails.IntentHashes
		if len(hashes) > 0 {
			if _, err := e.updateOp(op.ID, func(o *RheaOp) bool {
				recordListed(o.Leg, hashes)
				o.Leg.NearTxHashes, o.Leg.IntentHashes = hashes, intentHashes
				return true
			}); err != nil {
				return err
			}
		}
	}
	fresh := status != nil
	current := hashes
	union := listedHashes(op.Leg, current)
	hashes = union
	listed := make(map[string]bool, len(current))
	for _, h := range current {
		listed[h] = true
	}
	// A union over the bound with a current list within it reads the
	// current list only: its delivery can make the supply dismissible, but
	// is never credited, since a dropped transaction is not read.
	overBound := len(union) > rheaMaxReportedHashes && len(current) <= rheaMaxReportedHashes &&
		len(intentHashes) <= rheaMaxReportedHashes
	if overBound {
		hashes = current
	}
	if !overBound && (len(hashes) > rheaMaxReportedHashes || len(intentHashes) > rheaMaxReportedHashes) {
		reason := fmt.Sprintf("1Click listed more than %d NEAR transactions or intents; not read", rheaMaxReportedHashes)
		if _, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			if !supplyAttributing(o) || (o.State == db.RheaStateDeliveryUnresolved && o.Notes == reason) {
				return false
			}
			o.State, o.Notes, o.EvidenceFinal = db.RheaStateDeliveryUnresolved, reason, false
			o.Leg.VerifierRefunded = false
			return true
		}); err != nil {
			return err
		}
		e.deferAttribution(op.ID, reason)
		return nil
	}
	intentSet := make(map[string]bool, len(intentHashes))
	for _, h := range intentHashes {
		intentSet[h] = true
	}
	extra := uint8(0)
	if a, _, err := e.reader.Asset(ctx, op.TokenID, ""); err == nil {
		extra = a.Config.ExtraDecimals
	} else {
		return fmt.Errorf("market %s: %w", op.TokenID, err)
	}
	params := &supplyAttributionParams{
		dep:           e.dep,
		verifier:      rheaVerifier,
		recipient:     op.Leg.Recipient,
		mca:           op.MCA,
		tokenID:       op.TokenID,
		msg:           op.Leg.CustomRecipientMsg,
		extraDecimals: extra,
	}
	if op.Creation {
		params.mca = ""
	}
	params.intents = intentSet
	var err error
	if op.MinDelivered != "" {
		if params.minDelivered, err = parseTokenAmount(op.MinDelivered); err != nil {
			return fmt.Errorf("bad persisted delivery floor: %w", err)
		}
	}
	if op.Creation && op.CreationFee != "" {
		if params.creationFee, err = parseTokenAmount(op.CreationFee); err != nil {
			return fmt.Errorf("bad persisted creation fee: %w", err)
		}
	}
	// Every reported transaction is read, strictly: the delivery must be
	// carried by exactly one of them, as a delivery of this operation's
	// token to its recipient with its message, and every other reported
	// transaction must be established as something else by a final, fully
	// reported tree. A transaction of
	// unknown role (unreadable, malformed, or a status naming a different
	// transaction than the one asked for) keeps the attribution unresolved.
	// The operation's own deposit, which the wallet sent, is not read for a
	// delivery. Before a reported REFUNDED or FAILED can end the operation
	// or make its evidence final, it is read too (depositNoDelivery), and
	// must be established like any other transaction. Evidence
	// that the recipient kept tokens is taken from every candidate, even
	// when the selection is ambiguous.
	//
	// A dropped transaction (no longer on the current list) that every
	// regular and archival endpoint reports unknown after the quote
	// deadline is recorded (RheaLeg.UnknownNearTxs) and no longer read or
	// counted while it stays dropped. Any other dropped transaction blocks
	// as before: one that carries a delivery, and one that cannot yet be
	// established.
	negative := status != nil && (status.Status == intents.StatusRefunded || status.Status == intents.StatusFailed)
	statusName := op.Leg.Status
	if status != nil {
		statusName = status.Status
	}
	excluded := excludedHashes(op.Leg, current)
	isExcluded := make(map[string]bool, len(excluded))
	for _, h := range excluded {
		isExcluded[h] = true
	}
	var matches []*rhea.TxTree
	var errs []string
	var depositErr string
	var observed []db.RheaUnknownTx
	seen := make(map[string]bool, len(hashes))
	for _, h := range hashes {
		if seen[h] || isExcluded[h] {
			continue
		}
		seen[h] = true
		if op.Leg.DepositTxID != "" && h == op.Leg.DepositTxID {
			if negative {
				if err := e.depositNoDelivery(ctx, op, params, h); err != nil {
					depositErr = fmt.Sprintf("%s: %v", h, err)
				}
			}
			continue
		}
		tree, err := e.listedTree(ctx, h, rheaVerifier)
		if err != nil {
			if !listed[h] && nearrpc.IsUnknownTransaction(err) && e.now().After(op.Leg.Deadline) &&
				e.chain.TxUnknownEverywhere(ctx, h, rheaVerifier) {
				observed = append(observed, db.RheaUnknownTx{
					Hash: h, CheckedAt: e.now(), Status: statusName,
					NearTxHashes: slices.Clone(current), IntentHashes: slices.Clone(intentHashes),
				})
				continue
			}
			errs = append(errs, fmt.Sprintf("%s: %v", h, err))
			continue
		}
		ws, err := tree.VerifierWithdrawals(rheaVerifier)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", h, err))
			continue
		}
		// A withdrawal to the recipient with this operation's message
		// counts as this swap's delivery only when its intent hash is on
		// the reported list. One with any other intent hash is another
		// swap's delivery, which keeps the attribution unresolved.
		carries, foreign, dropped := false, false, false
		var foreignIntent string
		for _, w := range ws {
			if w.ReceiverID != params.recipient || w.Token != params.tokenID || w.Msg != params.msg {
				continue
			}
			switch {
			case !listed[h]:
				// The tree and the intent were not reported together, so
				// the delivery is not credited from this snapshot.
				dropped = true
			case w.IntentHash != "" && intentSet[w.IntentHash]:
				carries = true
			default:
				foreign, foreignIntent = true, w.IntentHash
			}
		}
		if dropped {
			errs = append(errs, fmt.Sprintf("%s: carries a delivery, but 1Click no longer lists the transaction", h))
			continue
		}
		if foreign {
			errs = append(errs, fmt.Sprintf("%s: carries a delivery for intent %q, not one reported for this swap", h, foreignIntent))
			continue
		}
		if carries {
			matches = append(matches, tree)
			continue
		}
		// Only a final, fully reported tree establishes that a transaction
		// is not the delivery: a pending one may yet log it.
		if err := tree.Complete(); err != nil {
			errs = append(errs, fmt.Sprintf("%s: not final: %v", h, err))
			continue
		}
		if err := tree.EvidenceAvailable(); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", h, err))
			continue
		}
	}
	candidates := make([]*supplyAttribution, len(matches))
	received := false
	for i, m := range matches {
		candidates[i] = attributeSupply(m, params)
		received = received || candidates[i].Received
	}
	var result *supplyAttribution
	switch {
	case len(errs) > 0:
		result = unresolved("%d reported NEAR transactions could not be established (first: %s)", len(errs), errs[0])
	case len(matches) == 0 && depositErr != "":
		result = unresolved("1Click reports %s, but the operation's deposit could not be established: %s", status.Status, depositErr)
	case len(matches) == 0:
		reason := "no reported NEAR transaction shows the delivery"
		if len(hashes) == 0 {
			reason = "1Click reported no NEAR transactions for the delivery"
		}
		result = unresolved("%s", reason)
	case len(matches) > 1:
		result = unresolved("%d reported NEAR transactions carry this delivery", len(matches))
	default:
		result = candidates[0]
	}
	result.Received = result.Received || received
	if len(matches) != 1 || len(errs) > 0 {
		result.VerifierRefunded = false
	}
	deliveryFinal := len(errs) == 0 && len(matches) == 1 && result.final
	// Every transaction ever listed, the deposit included, was established
	// as carrying no delivery (or excluded as unknown everywhere), and the
	// union is known to hold every list observed.
	noDelivery := negative && op.Leg.ListedComplete && !overBound && len(errs) == 0 && depositErr == "" &&
		len(matches) == 0 && len(union) > 0 &&
		sameStrings(status.SwapDetails.NearTxHashes, current) && sameStrings(status.SwapDetails.IntentHashes, intentHashes)
	// A reported REFUNDED then ends the operation. New observations are
	// stored first, by this pass; the ending follows on the next.
	if noDelivery && status.Status == intents.StatusRefunded && len(observed) == 0 {
		return e.endReported(op, status, current, intentHashes, union, excluded)
	}
	// A reported FAILED does not: the deposit reached 1Click, and FAILED
	// does not say it was returned, so 1Click may still recover the swap.
	// The operation stays unresolved and polled, its evidence final.
	failedFinal := noDelivery && status.Status == intents.StatusFailed
	if failedFinal {
		result = unresolved("1Click reports FAILED, and none of the %d NEAR transactions it listed carries the delivery; "+
			"still followed in case 1Click recovers the swap", len(union))
	}
	if overBound {
		mca := result.MCA
		result = unresolved("1Click listed more than %d NEAR transactions; only the current list was read, "+
			"and its delivery is not credited", rheaMaxReportedHashes)
		result.MCA = mca
		result.Received = received
	}
	unresolvedState := result.State == db.RheaStateDeliveryUnresolved
	evidenceFinal := (unresolvedState && deliveryFinal) || failedFinal
	// Once the one reported tree carrying the delivery is final and fully
	// reported, the delivery's transfers through the MCA are ledger
	// events, whatever the outcome: the delivery in, the supply transfer
	// out, and Burrow's return. Their heights are read here, outside
	// opMtx; until every one resolves nothing is stored and the pass is
	// retried.
	var ledger []db.RheaLedgerEvent
	var flows []db.RheaPoolFlow
	ledgerMCA := result.MCA
	if ledgerMCA == "" && !op.Creation {
		ledgerMCA = op.MCA
	}
	if deliveryFinal && ledgerMCA != "" {
		if root := deliveryReceipt(matches[0], params); root != "" {
			var lerr error
			if ledger, lerr = e.ledgerEvents(ctx, matches[0], matches[0].Subtree(root), op.TokenID, ledgerMCA); lerr != nil {
				return fmt.Errorf("supply %s delivery %s: %w", op.ID, matches[0].Hash, lerr)
			}
			// The delivery's Burrow deposit is the supply's pool flow.
			if flows, lerr = e.poolFlows(ctx, matches[0], matches[0].Subtree(root), op.TokenID, ledgerMCA); lerr != nil {
				return fmt.Errorf("supply %s delivery %s: %w", op.ID, matches[0].Hash, lerr)
			}
		}
	}
	// The delivery is the supply's only phase in the pool: once it is
	// settled the flows are known.
	flowsFinal := deliveryFinal && !overBound && (result.State == db.RheaStateSupplied || result.State == db.RheaStatePartial ||
		result.State == db.RheaStateStranded)
	var ledgerErr error
	var proof *db.RheaNoAccountProof
	if fresh && evidenceFinal && !overBound && len(matches) == 1 && op.Creation && op.NoAccountProof == nil && result.MCA == "" {
		var perr error
		if proof, perr = e.noAccountProof(ctx, op, matches[0]); perr != nil {
			e.log.Meter("no-account:"+op.ID, 30*time.Minute).Infof("Creation supply %s still holds the creation guard: %v", op.ID, perr)
		}
	}
	// The outcome is stored only for the lists and exclusions it was read
	// from: if a concurrent pass changed the current transaction or intent
	// list, the union, or the recorded exclusions, or the reported status
	// a FAILED outcome rests on, nothing is stored and the next pass reads
	// again.
	var stale bool
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !supplyAttributing(o) {
			return false
		}
		if !sameStrings(o.Leg.NearTxHashes, current) || !sameStrings(o.Leg.IntentHashes, intentHashes) ||
			!sameStrings(listedHashes(o.Leg, current), union) || !sameStrings(excludedHashes(o.Leg, current), excluded) ||
			(failedFinal && (o.Leg.Status != intents.StatusFailed || o.Leg.Inferred)) {
			stale = true
			return false
		}
		observedAdded := addUnknownTxs(o.Leg, observed)
		// Crediting a delivery claims its transaction and intent, checked
		// and stored under opMtx with the attribution: a delivery already
		// credited to another operation leaves this one unresolved,
		// whichever operation is attributed first.
		if !unresolvedState && result.tx != "" {
			if holder := e.creditHolder(o.ID, result.tx, result.intent); holder != "" {
				reason := fmt.Sprintf("the delivery in %s is already credited to operation %s", result.tx, holder)
				unresolvedState = true
				changed := observedAdded || o.State != db.RheaStateDeliveryUnresolved || o.Notes != reason || o.EvidenceFinal
				o.State, o.Notes, o.EvidenceFinal = db.RheaStateDeliveryUnresolved, reason, false
				o.Leg.VerifierRefunded = false
				return changed
			}
			o.Leg.CreditedTx, o.Leg.CreditedIntent = result.tx, result.intent
		}
		had, hadFlows, knew := len(o.Ledger), len(o.PoolFlows), o.PoolFlowsKnown
		if err := e.storePhase(o, ledger, flows, flowsFinal && !unresolvedState); err != nil {
			ledgerErr = err
			return false
		}
		added := len(o.Ledger) != had || len(o.PoolFlows) != hadFlows || o.PoolFlowsKnown != knew
		changed := observedAdded || added || o.State != result.State || o.Notes != result.Reason || o.EvidenceFinal != evidenceFinal
		o.State = result.State
		o.Notes = result.Reason
		o.EvidenceFinal = evidenceFinal
		if proof != nil && o.NoAccountProof == nil {
			o.NoAccountProof = proof
			changed = true
		}
		if result.MCA != "" && o.MCA == "" {
			o.MCA = result.MCA
		}
		if result.Delivered != nil {
			o.Delivered = result.Delivered.String()
		}
		if result.Fees != nil {
			o.Fees = result.Fees.String()
		}
		if result.Supplied != nil {
			o.Supplied = result.Supplied.String()
		}
		if result.Stranded != nil && result.Stranded.Sign() > 0 {
			o.Stranded = result.Stranded.String()
		}
		// The received mark and the refund proof are recomputed from the
		// current lists by every attribution. An unresolved or ambiguous
		// one clears the refund proof, so a received mark lost to an
		// unreadable transaction never lets a refund through on its own.
		if o.Leg.Received != result.Received {
			o.Leg.Received = result.Received
			changed = true
		}
		if o.Leg.VerifierRefunded != result.VerifierRefunded {
			o.Leg.VerifierRefunded = result.VerifierRefunded
			changed = true
		}
		o.Refunds = result.Refunds
		return changed
	})
	// The backoff is set after the update, which restarts it on a state
	// change.
	if err != nil {
		return err
	}
	if ledgerErr != nil {
		return fmt.Errorf("supply %s: %w", op.ID, ledgerErr)
	}
	if stale {
		e.log.Infof("Supply %s: 1Click's lists, the recorded exclusions, or the status changed while it was attributed; reading again", op.ID)
		return nil
	}
	for _, u := range observed {
		e.log.Warnf("Supply %s: dropped NEAR transaction %s is unknown on every endpoint past the quote deadline; it no longer blocks attribution",
			op.ID, u.Hash)
	}
	switch {
	case unresolvedState && len(observed) == 0:
		e.deferAttribution(op.ID, result.Reason)
	default:
		// A new exclusion can change the outcome: the next pass reads
		// again without waiting.
		e.clearAttributionBackoff(op.ID)
	}
	if updated != nil && updated.NoAccountProof != nil && op.NoAccountProof == nil {
		e.log.Infof("Creation supply %s can no longer create the account: delivery %s is final and created none, and a quorum of endpoints reports no account at block %d",
			updated.ID, updated.NoAccountProof.DeliveryTx, updated.NoAccountProof.BlockHeight)
	}
	if updated != nil {
		if updated.State == db.RheaStateDeliveryUnresolved {
			e.log.Warnf("Supply %s delivery unresolved: %s", updated.ID, updated.Notes)
		} else {
			e.log.Infof("Supply %s %s: delivered %s, fees %s, supplied %s to %s",
				updated.ID, updated.State, updated.Delivered, updated.Fees, updated.Supplied, updated.MCA)
		}
		e.notifyOp(updated)
		// Fees above the preview are raised once, when first recorded.
		if x := result.feeExcess; x != "" && strings.Contains(updated.Notes, x) && !strings.Contains(op.Notes, x) {
			e.log.Warnf("Supply %s: %s", updated.ID, x)
			e.notify(newRheaOpNote(updated, "Account creation cost more than previewed",
				fmt.Sprintf("Supply %s: %s", updated.ID, x), db.WarningLevel))
		}
	}
	return nil
}

// listedTree reads and decodes the receipt tree of a listed transaction
// sent by sender, and checks that it describes that transaction.
func (e *rheaEngine) listedTree(ctx context.Context, h, sender string) (*rhea.TxTree, error) {
	raw, err := e.chain.TxStatus(ctx, h, sender, nearrpc.TxWaitNone)
	if err != nil {
		return nil, err
	}
	tree, err := rhea.DecodeTxTree(raw)
	if err != nil {
		return nil, err
	}
	if tree.Hash != h {
		return nil, fmt.Errorf("status describes %s", tree.Hash)
	}
	return tree, nil
}

// depositNoDelivery establishes that a supply's own deposit transaction h,
// listed by 1Click, carries no delivery: its tree, read with the refund
// address as the sender (the wallet account that sent it), is final and
// fully reported and holds no verifier withdrawal to the recipient with the
// operation's token and message, under any intent. Having sent the deposit
// does not establish that its receipts are final or complete.
func (e *rheaEngine) depositNoDelivery(ctx context.Context, op *RheaOp, p *supplyAttributionParams, h string) error {
	if op.Leg.RefundTo == "" {
		return errors.New("no sender recorded to read it with")
	}
	tree, err := e.listedTree(ctx, h, op.Leg.RefundTo)
	if err != nil {
		return err
	}
	ws, err := tree.VerifierWithdrawals(rheaVerifier)
	if err != nil {
		return err
	}
	for _, w := range ws {
		if w.ReceiverID == p.recipient && w.Token == p.tokenID && w.Msg == p.msg {
			return fmt.Errorf("carries a delivery for intent %q", w.IntentHash)
		}
	}
	if err := tree.Complete(); err != nil {
		return fmt.Errorf("not final: %w", err)
	}
	return tree.EvidenceAvailable()
}

// endReported ends a supply REFUNDED on 1Click's report, once attributeOp
// has established that none of the transactions 1Click has listed (listed,
// less the dropped ones excluded as unknown on every endpoint) carries the
// delivery. It is stored only if the operation is still attributed, its
// union is still marked complete, its recorded status is the reported one,
// and its current lists (current, intentHashes), the union, and the
// exclusions are still the ones read; otherwise nothing is stored and the
// next pass reads again. The ending records no ledger events, and a
// creation supply ending this way no longer holds the creation guard or
// blocks sweeps of its token.
func (e *rheaEngine) endReported(op *RheaOp, status *intents.StatusResponse, current, intentHashes, listed, excluded []string) error {
	reason := fmt.Sprintf("1Click reports %s, and none of the %d NEAR transactions it listed carries the delivery",
		status.Status, len(listed))
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !supplyAttributing(o) || !o.Leg.ListedComplete || o.Leg.Status != status.Status || o.Leg.Inferred ||
			!sameStrings(o.Leg.NearTxHashes, current) || !sameStrings(o.Leg.IntentHashes, intentHashes) ||
			!sameStrings(listedHashes(o.Leg, current), listed) || !sameStrings(excludedHashes(o.Leg, current), excluded) {
			return false
		}
		o.State, o.Notes = status.Status, reason
		o.EvidenceFinal = false
		o.Leg.Received, o.Leg.VerifierRefunded = false, false
		o.Refunds = nil
		o.ReportedEnd = &db.RheaReportedEnd{
			Status:              status.Status,
			At:                  e.now(),
			NearTxHashes:        slices.Clone(listed),
			IntentHashes:        slices.Clone(intentHashes),
			UnknownNearTxHashes: slices.Clone(excluded),
		}
		return true
	})
	if err != nil {
		return err
	}
	if updated == nil {
		e.log.Infof("Supply %s: 1Click's status or lists changed while its %s was checked; reading again", op.ID, status.Status)
		return nil
	}
	e.clearAttributionBackoff(updated.ID)
	e.log.Warnf("Supply %s ended %s on 1Click's report: %s", updated.ID, updated.State, reason)
	e.notifyOp(updated)
	if e.c != nil {
		e.c.updateAssetBalance(updated.WalletAssetID)
	}
	return nil
}
