// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// RHEA lending withdrawal: a business, signed by the lending identity and
// submitted through RHEA's relayer, that pays the relayer fee out of the
// plain supplied balance, withdraws the net amount, and transfers it to a
// 1Click deposit address that pays the wallet. Execution is attributed only
// to an exec carrying this operation's exact canonical business under a
// signature that recovers to its identity; the 1Click leg then follows the
// shared leg rules (intents-leg.go).

package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/util/encrypt"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

const (
	// rheaFeeCapMicroUSD is the absolute relayer fee cap: 2 USD at the
	// fee token's price (see feeCapPrice).
	rheaFeeCapMicroUSD = 2_000_000
	// rheaResubmitInterval spaces resubmissions of an identical signed
	// request whose submission outcome is unknown.
	rheaResubmitInterval = time.Minute
	// rheaNotExecutedMargin is how far past a business deadline the final
	// chain time must be before an unconsumed nonce concludes NOT_EXECUTED.
	rheaNotExecutedMargin = 2 * time.Minute
	// rheaExecSearchRecords bounds the relayer history records one search
	// for an operation's exec reads.
	rheaExecSearchRecords = 500
	// rheaNEARChainID selects the deadline for a leg that starts on NEAR.
	rheaNEARChainID = 397
)

// rheaSubmitter is the relayer submission API.
type rheaSubmitter interface {
	Config(ctx context.Context) (*rhea.LendingConfig, error)
	Submit(ctx context.Context, mcaID string, req *rhea.SignedRequest) (string, error)
	BatchStatus(ctx context.Context, batchID string) ([]*rhea.BatchRequest, error)
}

// RheaWithdrawPreview is a preview of a withdrawal. Token amounts are
// market-token base units; atoms are destination wallet atoms.
type RheaWithdrawPreview struct {
	TokenID     string `json:"tokenID"`
	Symbol      string `json:"symbol"`
	Decimals    uint8  `json:"decimals"`
	DestAssetID uint32 `json:"destAssetID"`
	// Amount is the net amount withdrawn and sent; MaxAmount the largest
	// net amount withdrawable now.
	Amount    string `json:"amount"`
	MaxAmount string `json:"maxAmount"`
	// Gross is what leaves the lent balance, Amount plus Fee, and MaxGross
	// its largest value now. IncludesFee is set when the request gave the
	// gross amount (see RheaWithdrawGross).
	Gross       string `json:"gross"`
	MaxGross    string `json:"maxGross"`
	IncludesFee bool   `json:"includesFee,omitempty"`
	// Remaining is the lent balance the preview's reading leaves after
	// Gross.
	Remaining string `json:"remaining"`
	// Fee is the relayer fee, paid out of the supplied balance first;
	// FeeCap the most Caribou signs, 2 USD at the price FeeCapSource names
	// (RheaFeeCapFiatRate or RheaFeeCapCatalog), and FeeUSD the fee at
	// that price.
	Fee                string  `json:"fee"`
	FeeUSD             float64 `json:"feeUSD"`
	FeeCap             string  `json:"feeCap"`
	FeeCapSource       string  `json:"feeCapSource"`
	Supplied           string  `json:"supplied"`
	AvailableLiquidity string  `json:"availableLiquidity"`
	RegisterMCA        bool    `json:"registerMCA"`
	// AtomsOut is the quoted delivery to the wallet; MinAtomsOut the least
	// a solver may deliver, the floor execute is bound to.
	// AmountInUSD and AmountOutUSD are the quote's own dollar values of
	// what goes into the swap and what comes out. A cost is figured from
	// one price source: these two, or coins on both sides.
	AtomsOut     uint64 `json:"atomsOut"`
	MinAtomsOut  uint64 `json:"minAtomsOut"`
	AmountInUSD  string `json:"amountInUSD"`
	AmountOutUSD string `json:"amountOutUSD"`
	// CaribouFee is Caribou's part of the swap, in token base units; nil
	// when the quote has no entry for Caribou's recipient.
	CaribouFee   *RheaAppFee `json:"caribouFee,omitempty"`
	TimeEstimate int64       `json:"timeEstimate"`
	Block        RheaBlock   `json:"block"`
	// Lowered is set when the amount asked was more than can be
	// withdrawn now, and Gross was lowered to it. LoweredBy says what
	// limited it: RheaLoweredByBalance or RheaLoweredByPool.
	Lowered   bool   `json:"lowered,omitempty"`
	LoweredBy string `json:"loweredBy,omitempty"`
	// PreviewID is the approval execute takes (see rhea-approval.go): the
	// Gross amount, at most Fee, and at least MinAtomsOut. RheaRecentOps
	// are the operations under way or just ended.
	PreviewID string `json:"previewID"`
	RheaRecentOps
}

// rheaWithdrawPlan is a withdrawal resolved against chain state, the relayer
// configuration, the catalog, and a quote.
type rheaWithdrawPlan struct {
	eng         *rheaEngine
	ieng        *intentsEngine
	market      *rhea.Market
	block       *nearrpc.BlockHeader
	identity    rheaIdentity
	mca         string
	nonce       uint64
	asset       *rhea.Asset
	decimals    uint8
	registerMCA bool
	// lowered is set on a dry plan whose gross amount was lowered to what
	// can be withdrawn now.
	lowered      bool
	loweredBy    string
	nearAvail    *big.Int // the MCA's unlocked NEAR, yoctoNEAR
	fee          *big.Int
	feeCap       *big.Int
	feeCapSource string
	feeCapPrice  float64 // USD per whole token, from feeCapSource
	feeUSD       float64
	supplied     *big.Int // plain supplied, internal units
	available    *big.Int // liquidity estimate, internal units
	net          *big.Int
	netMax       *big.Int
	wallet       *xcWallet
	dest         *intents.Token
	req          *intents.QuoteRequest
	resp         *intents.QuoteResponse
	atomsOut     uint64
	minAtomsOut  uint64
	params       *rhea.WithdrawParams
	business     *rhea.Business
}

// Fee cap price sources.
const (
	// RheaFeeCapFiatRate is Caribou's fiat rate for the fee token's
	// ticker.
	RheaFeeCapFiatRate = "fiatRate"
	// RheaFeeCapCatalog is the fee token's price in a fresh 1Click
	// catalog, used when no current fiat rate is known.
	RheaFeeCapCatalog = "catalog"
)

// feeCapPrice chooses the USD price (per whole token) that sets a 2 USD
// fee cap: Caribou's fiat rate for ticker when current, otherwise the
// price catalogPrice reads from the 1Click catalog. A withdrawal or sweep
// is refused only when neither is usable; symbol names the token in that
// refusal.
func (e *rheaEngine) feeCapPrice(ticker, symbol string, catalogPrice func() (float64, error)) (float64, string, error) {
	if rate, ok := e.tickerRate(ticker); ok {
		return rate, RheaFeeCapFiatRate, nil
	}
	price, err := catalogPrice()
	if err != nil {
		return 0, "", fmt.Errorf("no current USD rate for %s, and %v; the 2 USD fee cap cannot be set", symbol, err)
	}
	return price, RheaFeeCapCatalog, nil
}

// catalogPrice returns tok's price from a 1Click catalog that is within its
// freshness window. tok is the catalog entry for the fee token, matched by
// asset ID (nil when absent); symbol names the token in an error.
func catalogPrice(cat *intents.Catalog, tok *intents.Token, symbol string) (float64, error) {
	if tok == nil {
		return 0, fmt.Errorf("%s is not in the 1Click catalog", symbol)
	}
	if time.Since(cat.FetchedAt) >= intentsCatalogTTL {
		return 0, fmt.Errorf("the 1Click price of %s is not fresh", symbol)
	}
	if _, ok := rheaPrice(tok.Price); !ok {
		return 0, fmt.Errorf("the 1Click price of %s (%v) is not usable", symbol, tok.Price)
	}
	return tok.Price, nil
}

// withdrawFeePrices returns the USD prices of one whole market token and of
// one NEAR from one source: Caribou's fiat rates when both are current,
// otherwise the fresh 1Click catalog for both. For the wNEAR market the two
// are the same price.
func (e *rheaEngine) withdrawFeePrices(m *rhea.Market, cat *intents.Catalog, mtok *intents.Token) (token, near float64, source string, err error) {
	isNEAR := m.TokenID == e.dep.WrappedNEAR
	tr, tok := e.tickerRate(m.FiatTicker)
	nr, nok := e.tickerRate(rheaGasFiatTicker)
	if isNEAR {
		nr, nok = tr, tok
	}
	if tok && nok {
		return tr, nr, RheaFeeCapFiatRate, nil
	}
	missing := m.Symbol + " and NEAR"
	if isNEAR {
		missing = m.Symbol
	}
	if token, err = catalogPrice(cat, mtok, m.Symbol); err != nil {
		return 0, 0, "", fmt.Errorf("no current USD rate for %s, and %v; the relayer fee cannot be priced", missing, err)
	}
	near = token
	if !isNEAR {
		if near, err = catalogPrice(cat, cat.ByAssetID("nep141:"+e.dep.WrappedNEAR), "wNEAR"); err != nil {
			return 0, 0, "", fmt.Errorf("no current USD rate for %s, and %v; the relayer fee cannot be priced", missing, err)
		}
	}
	return token, near, RheaFeeCapCatalog, nil
}

// rheaTokenPerNEAR is the value of one NEAR in base units of a token with
// decimals, at USD prices per whole NEAR and per whole token, rounded up.
// For wNEAR it is exactly one NEAR.
func rheaTokenPerNEAR(isNEAR bool, nearPrice, tokenPrice float64, decimals uint8) (*big.Int, error) {
	if isNEAR {
		return pow10Big(int(decimals)), nil
	}
	if _, ok := rheaPrice(nearPrice); !ok {
		return nil, fmt.Errorf("no usable NEAR price (%v)", nearPrice)
	}
	if _, ok := rheaPrice(tokenPrice); !ok {
		return nil, fmt.Errorf("no usable token price (%v)", tokenPrice)
	}
	// The prices are taken at their shortest decimal form, so that 2.168
	// is 2.168 and not the binary float just above it, which would round
	// the result up by a unit.
	nr, _ := new(big.Rat).SetString(strconv.FormatFloat(nearPrice, 'g', -1, 64))
	tr, _ := new(big.Rat).SetString(strconv.FormatFloat(tokenPrice, 'g', -1, 64))
	// nearPrice × 10^decimals / tokenPrice
	v := new(big.Rat).Quo(nr, tr)
	v.Mul(v, new(big.Rat).SetInt(pow10Big(int(decimals))))
	return ceilDivBig(v.Num(), v.Denom()), nil
}

// rheaFeeCap converts the 2 USD cap to token base units at price (USD per
// whole token), rounding down so the cap is never worth more than 2 USD at
// the price.
func rheaFeeCap(price float64, decimals uint8) (*big.Int, error) {
	rate, ok := rheaPrice(price)
	if !ok {
		return nil, fmt.Errorf("no usable price for the fee cap (%v)", price)
	}
	return rheaUSDToUnits(rheaFeeCapMicroUSD, int(decimals), rate, false), nil
}

// RheaWithdrawGross marks a withdrawal amount as the most that may leave the
// lent balance, the relayer fee included, rather than the net amount sent.
// The net amount is then the gross less the fee, reduced to the largest
// withdrawable now when the gross exceeds what can leave.
const RheaWithdrawGross = true

// planWithdraw resolves a withdrawal of amount (token base units; empty for
// the most available) from a market's plain supplied balance to the
// destination wallet. amount is net of the relayer fee unless gross is set
// (RheaWithdrawGross). maxFee is the fee the preview showed, for an
// execute; nil for a preview. The admission gate must be open. The fee is
// reserved first and capped; the business is built only for a committed
// quote.
func (c *Core) planWithdraw(ctx context.Context, tokenID string, destAssetID uint32, amount string, gross bool, maxFee *big.Int, dry bool) (*rheaWithdrawPlan, error) {
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	if eng.submitter == nil {
		return nil, errors.New("the RHEA relayer is not available")
	}
	ieng, err := eng.oneClick()
	if err != nil {
		return nil, err
	}
	p := &rheaWithdrawPlan{eng: eng, ieng: ieng}
	if p.market = eng.dep.Market(tokenID); p.market == nil {
		return nil, fmt.Errorf("%s is not a supported lending market", tokenID)
	}
	ids := eng.identities()
	if len(ids) == 0 {
		return nil, errors.New("log in to withdraw")
	}
	eng.viewed.Store(true)
	if p.block, err = eng.chain.FinalBlock(ctx); err != nil {
		return nil, fmt.Errorf("error reading the final block: %w", err)
	}
	B := p.block.Hash
	disc := eng.discover(ctx, ids, B)
	if disc.Status != RheaFound {
		return nil, fmt.Errorf("lending account discovery is %s", disc.Status)
	}
	p.mca = disc.found.MCA
	p.identity = rheaIdentity{Version: rhea.DerivationVersion(disc.found.Version), Identity: rhea.Identity(disc.found.Identity)}

	active, err := eng.db.ActiveRheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	acct, err := eng.recordAccount(disc.found, p.block)
	if err != nil {
		return nil, fmt.Errorf("error recording the lending account: %w", err)
	}
	if p.nonce, _, err = eng.reader.Nonce(ctx, p.mca, B); err != nil {
		return nil, err
	}
	admIn, err := eng.admissionInput(disc.Status, p.mca, acct, p.nonce, p.block.Timestamp, active)
	if err != nil {
		return nil, err
	}
	adm := rheaAdmission(admIn)
	if !adm.Open {
		if adm.RecoveryUnresolved {
			eng.poke()
		}
		eng.log.Infof("Withdrawal not admitted now: %s", strings.Join(adm.Reasons, "; "))
		return nil, rheaNotAdmitted(adm)
	}

	if p.asset, _, err = eng.reader.Asset(ctx, tokenID, B); err != nil {
		return nil, err
	}
	if !p.asset.Config.CanWithdraw {
		return nil, rheaUnavailable(RheaPoolClosed, "the %s market is not allowing withdrawals", p.market.Symbol)
	}
	md, _, err := eng.reader.FTMetadata(ctx, tokenID, B)
	if err != nil {
		return nil, err
	}
	p.decimals = md.Decimals
	pos, _, err := eng.reader.AccountPositions(ctx, p.mca, B)
	if err != nil {
		return nil, err
	}
	p.supplied = new(big.Int)
	if pos != nil {
		p.supplied = pos.SuppliedBalance(tokenID)
	}
	// A settled reading at the plan's block is the one the withdrawal's
	// split rests on (splitAtSigning).
	eng.takeReadings(ctx, acct, rheaBlock(p.block), p.nonce, tokenID)
	p.available = p.asset.AvailableLiquidity()
	sb, _, err := eng.reader.StorageBalanceOf(ctx, tokenID, p.mca, B)
	if err != nil {
		return nil, err
	}
	p.registerMCA = sb == nil

	cfg, err := eng.submitter.Config(ctx)
	if err != nil {
		return nil, fmt.Errorf("relayer configuration: %w", err)
	}
	if cfg.CollectFeeAccountID != eng.dep.Relayer {
		return nil, fmt.Errorf("the relayer collects fees to %q, not %s", cfg.CollectFeeAccountID, eng.dep.Relayer)
	}
	gasFee := cfg.GasFee[tokenID]
	if gasFee == nil {
		return nil, fmt.Errorf("the relayer publishes no fee for %s", p.market.Symbol)
	}
	storage := 1
	if p.registerMCA {
		storage = 2
	}
	// The business's storage deposits (0.00125 NEAR each) and its three
	// one-yocto deposits (simple_withdraw, execute, ft_transfer) are paid
	// from the MCA's own NEAR. The deposit the relayer attaches to exec is
	// not counted: the signature does not bind it.
	deposits, _ := new(big.Int).SetString(rhea.AttachDeposit(storage), 10)
	deposits.Add(deposits, big.NewInt(3))
	// The account's NEAR is checked last in a preview, so that an amount
	// that can't be moved is never answered with a request for NEAR, and
	// before the binding quote in an execute.
	checkNEAR := func() error {
		if p.nearAvail, err = eng.readUnlockedNEAR(ctx, p.mca, B); err != nil {
			return err
		}
		if p.nearAvail.Cmp(deposits) < 0 {
			return rheaFundNEAR(p.mca, p.nearAvail, deposits)
		}
		return nil
	}

	cat, err := ieng.freshCatalog(ctx)
	if err != nil {
		return nil, err
	}
	mtok := cat.ByAssetID(p.market.OneClickAssetID)
	if mtok == nil {
		return nil, rheaUnavailable(RheaNoRoute, "the %s market token is not in the swap catalog", p.market.Symbol)
	}
	if err := verifyMarketAsset(cat, mtok.AssetID, p.market); err != nil {
		return nil, err
	}
	// The relayer fee's NEAR part is priced as RHEA's frontend and SDK
	// price it, from the USD prices of NEAR and the token, both from one
	// source; the same token price sets the 2 USD cap.
	price, nearPrice, source, err := eng.withdrawFeePrices(p.market, cat, mtok)
	if err != nil {
		return nil, err
	}
	perNEAR, err := rheaTokenPerNEAR(p.market.TokenID == eng.dep.WrappedNEAR, nearPrice, price, p.decimals)
	if err != nil {
		return nil, err
	}
	if p.fee, err = rhea.RelayerFee(gasFee, perNEAR, storage); err != nil {
		return nil, err
	}
	// The NEAR part moves with the prices between the preview and the
	// execute. A fee up to 5% of that part above the previewed one is
	// signed at the previewed amount, so a small move doesn't refuse the
	// withdrawal and the fee signed is never more than the one shown.
	if maxFee != nil && p.fee.Cmp(maxFee) > 0 {
		nearPart := new(big.Int).Sub(p.fee, gasFee)
		slack := ceilDivBig(nearPart, big.NewInt(20))
		if new(big.Int).Sub(p.fee, maxFee).Cmp(slack) > 0 {
			return nil, newError(rheaPreviewAgainErr, "the relayer fee rose to %s since the preview; preview again", p.fee)
		}
		p.fee = new(big.Int).Set(maxFee)
	}
	if p.feeCap, err = rheaFeeCap(price, p.decimals); err != nil {
		return nil, err
	}
	p.feeCapSource, p.feeCapPrice = source, price
	feeFloat, _ := new(big.Rat).SetFrac(p.fee, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(p.decimals)), nil)).Float64()
	p.feeUSD = feeFloat * price
	if p.fee.Cmp(p.feeCap) > 0 {
		return nil, rheaUnavailable(RheaFeeAboveCap, "the relayer fee of %s exceeds the 2 USD cap (%s)", p.fee, p.feeCap)
	}

	// Fee first: the fee comes out of the plain supplied balance before the
	// net amount is sized, and the gross debit must fit both the balance
	// and the market's liquidity. Collateral is never touched.
	x := p.asset.Config.ExtraDecimals
	feeInternal := rhea.ToInternal(p.fee, x)
	limit, limitedBy := p.supplied, RheaLeastAboveBalance
	if p.available.Cmp(limit) < 0 {
		limit, limitedBy = p.available, RheaLeastAbovePool
	}
	// One token unit of slack: a Burrow withdrawal of the whole supplied
	// balance can deliver one unit less than requested (share rounding,
	// observed on mainnet), and the exact transfer that follows would then
	// draw on the MCA's plain balance or fail. The RHEA frontend leaves the
	// same unit.
	p.netMax = new(big.Int)
	if room := new(big.Int).Sub(limit, feeInternal); room.Sign() > 0 {
		p.netMax = rhea.FromInternal(room, x)
		p.netMax.Sub(p.netMax, big.NewInt(1))
		if p.netMax.Sign() < 0 {
			p.netMax.SetInt64(0)
		}
	}
	// Amounts are compared gross, as they leave the lent balance. Nothing
	// can leave when the fee takes all of it.
	maxGross := new(big.Int)
	if p.netMax.Sign() > 0 {
		maxGross.Add(p.netMax, p.fee)
	}
	least, leastBy := rheaLeastAmount(p.fee, true, nil)
	if err := rheaCheckLeast(nil, least, leastBy, maxGross, limitedBy); err != nil {
		eng.log.Infof("Withdrawal from %s refused: %v (relayer fee %s)", p.market.Symbol, err, p.fee)
		return nil, err
	}
	switch {
	case amount == "":
		p.net = new(big.Int).Set(p.netMax)
	case gross:
		g, err := parseTokenAmount(amount)
		if err != nil {
			return nil, err
		}
		if err := rheaCheckLeast(g, least, leastBy, maxGross, limitedBy); err != nil {
			return nil, err
		}
		p.net = g.Sub(g, p.fee)
		if p.net.Cmp(p.netMax) > 0 {
			// A preview lowers the amount and says so (Lowered); an
			// execute never sends less than the amount shown.
			if !dry {
				return nil, newError(rheaPreviewAgainErr, "at most %s can be withdrawn now; preview again", p.netMax)
			}
			p.net.Set(p.netMax)
			p.lowered = true
			p.loweredBy = RheaLoweredByBalance
			if limitedBy == RheaLeastAbovePool {
				p.loweredBy = RheaLoweredByPool
			}
		}
	default:
		if p.net, err = parseTokenAmount(amount); err != nil {
			return nil, err
		}
		if err := rheaCheckLeast(new(big.Int).Add(p.net, p.fee), least, leastBy, maxGross, limitedBy); err != nil {
			return nil, err
		}
	}
	if p.net.Cmp(p.netMax) > 0 {
		if !dry {
			return nil, newError(rheaPreviewAgainErr, "at most %s can be withdrawn now; preview again", p.netMax)
		}
		return nil, fmt.Errorf("at most %s can be withdrawn now", p.netMax)
	}

	var found bool
	if p.wallet, found = c.wallet(destAssetID); !found {
		return nil, newError(missingWalletErr, "no wallet found for %s", unbip(destAssetID))
	}
	if p.dest = resolveIntentsAsset(cat, destAssetID); p.dest == nil {
		return nil, rheaUnavailable(RheaNoRoute, "%s is not supported for cross-chain swaps", unbip(destAssetID))
	}
	recipient, err := intentsWalletAddress(p.wallet, false)
	if err != nil {
		return nil, fmt.Errorf("error getting the recipient address: %w", err)
	}
	// Withdrawal quotes carry no Caribou application fee (D2). The refund
	// goes back to the MCA, the only account the deposit can come from.
	p.req = &intents.QuoteRequest{
		Dry:               dry,
		SwapType:          intents.SwapTypeExactInput,
		SlippageTolerance: intentsDefaultSlippageBps,
		OriginAsset:       mtok.AssetID,
		DepositType:       intents.LocationOriginChain,
		DestinationAsset:  p.dest.AssetID,
		Amount:            p.net.String(),
		RefundTo:          p.mca,
		RefundType:        intents.LocationOriginChain,
		Recipient:         recipient,
		RecipientType:     intents.LocationDestinationChain,
		Deadline:          time.Now().Add(intentsDeadline(rheaNEARChainID)).UTC().Format("2006-01-02T15:04:05.000Z"),
		NoAppFee:          true,
	}
	if !dry {
		if err := checkNEAR(); err != nil {
			return nil, err
		}
	}
	if p.resp, err = ieng.client.Quote(ctx, p.req); err != nil {
		if min := rheaSwapMinimum(err); min != nil {
			least, by := rheaLeastAmount(p.fee, true, min)
			if err := rheaCheckLeast(new(big.Int).Add(p.net, p.fee), least, by, maxGross, limitedBy); err != nil {
				return nil, err
			}
		}
		return nil, err
	}
	if err := verifyMarketAsset(cat, p.resp.Request.OriginAsset, p.market); err != nil {
		return nil, fmt.Errorf("quote origin asset: %w", err)
	}
	if err := verifyQuoteAsset(cat, p.resp.Request.DestinationAsset, destAssetID); err != nil {
		return nil, fmt.Errorf("quote destination asset: %w", err)
	}
	q := &p.resp.Quote
	in, err := parseTokenAmount(q.AmountIn)
	if err != nil || in.Cmp(p.net) != 0 {
		return nil, fmt.Errorf("the quote prices %s, not the %s withdrawn", q.AmountIn, p.net)
	}
	units := &p.wallet.Info().UnitInfo
	if p.atomsOut, err = fromIntentsAmount(q.AmountOut, units, p.dest.Decimals); err != nil {
		return nil, err
	}
	if p.minAtomsOut, err = fromIntentsAmount(q.MinAmountOut, units, p.dest.Decimals); err != nil {
		return nil, err
	}
	if err := rheaCheckPayout(p.atomsOut, p.minAtomsOut); err != nil {
		return nil, err
	}
	if dry {
		if err := checkNEAR(); err != nil {
			return nil, err
		}
		return p, nil
	}
	if q.DepositAddress == "" {
		return nil, errors.New("committed quote carries no deposit address")
	}
	if q.DepositMemo != "" {
		return nil, errors.New("memo-mode deposits are not supported")
	}
	p.params = &rhea.WithdrawParams{
		MCA:            p.mca,
		TokenID:        tokenID,
		ExtraDecimals:  x,
		Nonce:          p.nonce,
		BlockTime:      p.block.Timestamp,
		Deadline:       rhea.DeadlineFrom(p.block.Timestamp),
		Fee:            p.fee,
		FeeCap:         p.feeCap,
		Amount:         p.net,
		RegisterMCA:    p.registerMCA,
		DepositAddress: q.DepositAddress,
	}
	if p.business, err = rhea.BuildWithdraw(eng.dep, p.params); err != nil {
		return nil, err
	}
	return p, nil
}

// RheaWithdrawPreview previews a withdrawal of amount (token base units, or
// empty for the most available) from a market to a wallet.
func (c *Core) RheaWithdrawPreview(ctx context.Context, tokenID string, destAssetID uint32, amount string) (*RheaWithdrawPreview, error) {
	return c.rheaWithdrawPreview(ctx, tokenID, destAssetID, amount, false)
}

// RheaWithdrawGrossPreview previews a withdrawal in which amount is the
// most that may leave the lent balance, the relayer fee included (see
// RheaWithdrawGross).
func (c *Core) RheaWithdrawGrossPreview(ctx context.Context, tokenID string, destAssetID uint32, amount string) (*RheaWithdrawPreview, error) {
	return c.rheaWithdrawPreview(ctx, tokenID, destAssetID, amount, RheaWithdrawGross)
}

func (c *Core) rheaWithdrawPreview(ctx context.Context, tokenID string, destAssetID uint32, amount string, gross bool) (*RheaWithdrawPreview, error) {
	p, err := c.planWithdraw(ctx, tokenID, destAssetID, amount, gross, nil, true)
	if err != nil {
		return nil, err
	}
	x := p.asset.Config.ExtraDecimals
	supplied := rhea.FromInternal(p.supplied, x)
	out := new(big.Int).Add(p.net, p.fee)
	remaining := new(big.Int).Sub(supplied, out)
	if remaining.Sign() < 0 {
		remaining.SetInt64(0)
	}
	if p.atomsOut > maxSafeJSInt {
		return nil, errors.New("amount too large")
	}
	id, recent, err := c.approve(p.eng, db.RheaOpWithdraw, db.RheaToWallet, func(ap *rheaApproval) {
		ap.withdraw = &rheaWithdrawArgs{
			tokenID:     tokenID,
			destAssetID: destAssetID,
			amount:      out.String(),
			gross:       true,
			minAtomsOut: p.minAtomsOut,
			maxFee:      p.fee.String(),
		}
	})
	if err != nil {
		return nil, err
	}
	return &RheaWithdrawPreview{
		Lowered:            p.lowered,
		LoweredBy:          p.loweredBy,
		PreviewID:          id,
		RheaRecentOps:      *recent,
		TokenID:            tokenID,
		Symbol:             p.market.Symbol,
		Decimals:           p.decimals,
		DestAssetID:        destAssetID,
		Amount:             p.net.String(),
		MaxAmount:          p.netMax.String(),
		Gross:              out.String(),
		MaxGross:           new(big.Int).Add(p.netMax, p.fee).String(),
		IncludesFee:        gross,
		Remaining:          remaining.String(),
		Fee:                p.fee.String(),
		FeeUSD:             p.feeUSD,
		FeeCap:             p.feeCap.String(),
		FeeCapSource:       p.feeCapSource,
		Supplied:           supplied.String(),
		AvailableLiquidity: rhea.FromInternal(p.available, x).String(),
		RegisterMCA:        p.registerMCA,
		AtomsOut:           p.atomsOut,
		MinAtomsOut:        p.minAtomsOut,
		AmountInUSD:        p.resp.Quote.AmountInUsd,
		AmountOutUSD:       p.resp.Quote.AmountOutUsd,
		CaribouFee:         caribouAppFee(p.resp.Request.AppFees, p.net, p.resp.Quote.AmountInUsd),
		TimeEstimate:       p.resp.Quote.TimeEstimate,
		Block:              rheaBlock(p.block),
	}, nil
}

// withRheaKey derives an identity's key from the password-unlocked app seed,
// runs f with it, and zeroes the seed and key.
func (c *Core) withRheaKey(crypter encrypt.Crypter, id rheaIdentity, f func(*rhea.Key) error) error {
	if crypter == nil {
		return errors.New("the app password is required to sign for the lending account")
	}
	creds := c.creds()
	if creds == nil {
		return errors.New("no credentials stored")
	}
	appSeed, err := crypter.Decrypt(creds.EncSeed)
	if err != nil {
		return fmt.Errorf("app seed decryption error: %w", err)
	}
	evmSeed, evmPass := AssetSeedAndPass(rheaEVMSeedAssetID, appSeed)
	encode.ClearBytes(evmPass)
	encode.ClearBytes(appSeed)
	defer encode.ClearBytes(evmSeed)
	key, err := rhea.DeriveKey(id.Version, evmSeed)
	if err != nil {
		return err
	}
	defer key.Zero()
	if key.Identity() != id.Identity {
		return fmt.Errorf("derived identity %s differs from %s", key.Identity(), id.Identity)
	}
	return f(key)
}

// checkPendingBusiness refuses a business for an MCA that already has one
// that may still be admitted, or whose nonce another operation already
// used: a business signed for a nonce an earlier operation consumed can
// never execute. Operations that are NOT_EXECUTED left their nonce unused.
// Checked under opMtx immediately before the operation is persisted.
func (e *rheaEngine) checkPendingBusiness(mca string, nonce uint64) error {
	ops, err := e.db.RheaOps()
	if err != nil {
		return fmt.Errorf("error loading lending operations: %w", err)
	}
	for _, op := range ops {
		if op.MCA != mca || op.Relayer == nil {
			continue
		}
		if op.Dismissal == nil && db.RheaPendingBusinessStates[op.State] {
			return newError(rheaBusyErr, "operation %s may still be admitted (%s)", op.ID, op.State)
		}
		if op.State != db.RheaStateNotExecuted && op.Relayer.Nonce >= nonce {
			return newError(rheaPreviewAgainErr, "operation %s already used nonce %d; preview again", op.ID, op.Relayer.Nonce)
		}
	}
	return nil
}

// RheaWithdrawExecute executes the withdrawal the preview previewID
// approved (see rhea-approval.go for the answers it gives). Signing uses
// the lending identity, so the app password is always required.
func (c *Core) RheaWithdrawExecute(previewID string, password RheaPassword) (*RheaOp, error) {
	return c.rheaExecute(previewID, db.RheaOpWithdraw, password, func(_ *rheaEngine, ap *rheaApproval, pw []byte) (*RheaOp, error) {
		return c.rheaWithdrawExecute(pw, ap, ap.withdraw)
	})
}

// rheaWithdrawExecute signs and submits a withdrawal, bound to the approved
// preview: the amount (gross, from a preview) must leave the lent balance
// exactly, the committed quote must guarantee at least minAtomsOut, and
// the relayer fee may not exceed maxFee. The signed request is persisted
// before it is submitted.
//
// An error means no operation was stored and nothing was given to the
// relay; a request signed and then refused before it is stored is dropped
// unsent. A refusal for bounds the fresh quote or fee moved past carries
// the code rheaPreviewAgainErr, and one for an amount that doesn't cover
// the relayer fee rheaAmountTooSmallErr.
func (c *Core) rheaWithdrawExecute(pw []byte, ap *rheaApproval, a *rheaWithdrawArgs) (*RheaOp, error) {
	tokenID, destAssetID, amount, gross, minAtomsOut, maxFee := a.tokenID, a.destAssetID, a.amount, a.gross, a.minAtomsOut, a.maxFee
	if amount == "" {
		return nil, errors.New("no amount to withdraw")
	}
	if minAtomsOut == 0 {
		return nil, errors.New("no previewed minimum output supplied")
	}
	feeBound, err := parseTokenAmount(maxFee)
	if err != nil {
		return nil, errors.New("no previewed fee supplied")
	}
	if len(pw) == 0 {
		return nil, errors.New("the app password is required to sign for the lending account")
	}
	crypter, err := c.encryptionKey(pw)
	if err != nil {
		return nil, fmt.Errorf("password error: %w", err)
	}
	defer crypter.Close()

	ctx := c.ctx
	p, err := c.planWithdraw(ctx, tokenID, destAssetID, amount, gross, feeBound, false)
	if err != nil {
		return nil, err
	}
	if p.minAtomsOut < minAtomsOut {
		units := &p.wallet.Info().UnitInfo
		return nil, newError(rheaPreviewAgainErr, "the rate moved: the committed quote guarantees only %s, below the previewed minimum of %s; preview again",
			units.FormatAtoms(p.minAtomsOut), units.FormatAtoms(minAtomsOut))
	}
	eng := p.eng
	// The split is taken before anything is signed: a stored record that
	// can't be read fails the withdrawal, which can be tried again.
	split, err := eng.splitAtSigning(p.identity, p.mca, tokenID)
	if err != nil {
		return nil, err
	}
	opID := hex.EncodeToString(encode.RandomBytes(16))
	eng.log.Infof("Fee cap for %s %s in the %s market: relayer fee %s, cap %s, priced by %s at %v USD per %s",
		db.RheaOpWithdraw, opID, p.market.Symbol, p.fee, p.feeCap, p.feeCapSource, p.feeCapPrice, p.market.Symbol)
	var req *rhea.SignedRequest
	if err := c.withRheaKey(crypter, p.identity, func(k *rhea.Key) error {
		var err error
		req, err = k.SignWithdraw(eng.dep, p.business, p.params, eng.now())
		return err
	}); err != nil {
		return nil, err
	}
	reqJSON, err := req.MarshalJSON()
	if err != nil {
		return nil, err
	}
	envelope, err := p.resp.Envelope()
	if err != nil {
		return nil, fmt.Errorf("error persisting quote envelope: %w", err)
	}
	q := &p.resp.Quote
	legDeadline, err := time.Parse(time.RFC3339, q.Deadline)
	if err != nil {
		legDeadline = time.Now().Add(intentsDeadline(rheaNEARChainID))
	}
	op := &RheaOp{
		ID:                opID,
		PreviewID:         ap.id,
		Kind:              db.RheaOpWithdraw,
		State:             db.RheaStateSigned,
		AccountManager:    eng.dep.AccountManager,
		MCA:               p.mca,
		Identity:          string(p.identity.Identity),
		DerivationVersion: uint32(p.identity.Version),
		TokenID:           tokenID,
		WalletAssetID:     destAssetID,
		Amount:            p.net.String(),
		Fee:               p.fee.String(),
		GrossInternal:     rhea.ToInternal(new(big.Int).Add(p.net, p.fee), p.asset.Config.ExtraDecimals).String(),
		ExtraDecimals:     &p.asset.Config.ExtraDecimals,
		ServiceDecimals:   decimalsOf(p.dest.Decimals),
		TokenDecimals:     &p.decimals,
		Leg: &db.RheaLeg{
			DepositAddress: q.DepositAddress,
			OriginAsset:    p.req.OriginAsset,
			DestAsset:      p.dest.AssetID,
			AmountIn:       q.AmountIn,
			AmountOut:      q.AmountOut,
			MinAmountOut:   q.MinAmountOut,
			Recipient:      p.req.Recipient,
			RefundTo:       p.mca,
			Deadline:       legDeadline,
			QuoteEnvelope:  envelope,
			Status:         IntentsStateQuoted,
		},
		Relayer: &db.RheaRelayerLeg{
			SignedRequest: reqJSON,
			Nonce:         p.nonce,
			Deadline:      p.params.Deadline,
		},
		USDOut:    parseUSD(q.AmountOutUsd),
		CreatedAt: time.Now(),
		// The split rests on the last settled reading before signing,
		// normally the one this withdrawal's plan took.
		Split: split,
	}
	// One business per MCA in flight: recheck under opMtx, which every
	// operation write holds, so two concurrent withdrawals cannot both be
	// persisted and submitted. The approval is claimed first: a previewID
	// stored meanwhile is answered with that operation, before the pending
	// business it made would refuse this one.
	eng.opMtx.Lock()
	if err := eng.claimApproval(ap); err != nil {
		eng.opMtx.Unlock()
		return nil, err
	}
	if err := eng.checkPendingBusiness(p.mca, p.nonce); err != nil {
		eng.opMtx.Unlock()
		return nil, err
	}
	// The submission is claimed before the SIGNED operation becomes visible
	// to the poller, which would otherwise resubmit it during the first
	// submission.
	eng.claimSubmit(op.ID, true)
	if err := eng.storeNewOp(op); err != nil {
		eng.opMtx.Unlock()
		eng.abandonSubmit(op.ID)
		return nil, fmt.Errorf("error persisting lending operation: %w", err)
	}
	eng.opMtx.Unlock()
	eng.log.Infof("Signed withdrawal %s: %s %s to %s (fee %s, nonce %d, deadline %s)",
		op.ID, p.net, p.market.Symbol, unbip(destAssetID), p.fee, p.nonce, p.params.Deadline.UTC().Format(time.RFC3339))

	op = eng.submit(ctx, op, req)
	c.notify(newRheaOpNote(op, "Withdrawal submitted",
		fmt.Sprintf("Withdrawing %s from the %s lending market to %s.", p.net, p.market.Symbol, strings.ToUpper(unbip(destAssetID))), db.Poke))
	eng.pokeOps()
	return op, nil
}

// submit sends a persisted signed request to the relayer and records the
// outcome: SUBMITTED with the batch ID, or SUBMIT_UNKNOWN with the error,
// which is not evidence that nothing reached the chain.
//
// The caller holds the operation's submission claim (claimSubmit); submit
// releases it.
func (e *rheaEngine) submit(ctx context.Context, op *RheaOp, req *rhea.SignedRequest) *RheaOp {
	defer e.releaseSubmit(op.ID)
	batch, err := e.submitter.Submit(ctx, op.MCA, req)
	updated, uerr := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !db.RheaPendingBusinessStates[o.State] {
			return false
		}
		if err != nil {
			o.State = db.RheaStateSubmitUnknown
			o.Relayer.RelayerError = rhea.ErrorText(err.Error())
			return true
		}
		o.State = db.RheaStateSubmitted
		o.Relayer.BatchID = batch
		o.Relayer.RelayerError = ""
		return true
	})
	if uerr != nil {
		e.log.Errorf("Error recording the submission of %s: %v", op.ID, uerr)
	}
	// The relay's status code and message are in err: an HTTP status and
	// body from the relay client, or a rhea.RelayerError with the relay's
	// own code. The same text is kept on the operation (RelayerError).
	if err != nil {
		e.log.Warnf("Submission of %s %s to the relay has an unknown outcome: %v", op.Kind, op.ID, err)
	} else {
		e.log.Infof("%s %s submitted to the relay: batch %s", op.Kind, op.ID, batch)
	}
	if updated != nil {
		return updated
	}
	return op
}

// rheaOurExec is an exec that carries an operation's exact signed business.
type rheaOurExec struct {
	txHash string
	tree   *rhea.TxTree
	call   *rhea.ExecCall
}

// failed reports whether the exec's own receipt failed: the MCA rejected the
// business, which consumed no nonce. An outcome not yet known is not a
// failure.
func (x *rheaOurExec) failed() bool {
	return x.call.Outcome != nil && x.call.Outcome.Status.Kind == rhea.StatusFailure
}

// rheaAdmitted is a business an exec transaction executed on an MCA: its
// exec receipt succeeded, so it consumed its nonce.
type rheaAdmitted struct {
	txHash string
	nonce  uint64
	// business is the canonical encoding, nil when the business could not
	// be canonicalized.
	business []byte
	signer   rhea.Identity // empty when the signature does not recover
	// wallet is the exec's signer_wallet as the transaction carries it.
	wallet rhea.Wallet
}

// rheaExecScan is what one exec transaction shows about an operation's MCA.
type rheaExecScan struct {
	// ours is the exec carrying the operation's business, nil if none.
	ours *rheaOurExec
	// admitted are the businesses the transaction executed on the MCA.
	admitted []*rheaAdmitted
	// incomplete is nil when the receipt tree is final and fully reported.
	incomplete error
}

// findOurExec reads a transaction and returns what it shows about the
// operation's MCA: the exec carrying the operation's business, if any, and
// every business it executed there. An exec is the operation's when its
// business is canonically identical to the signed one, its signer wallet
// names the signing wallet (rhea.Wallet.Same), and its signature, in
// whatever encoding the relayer re-emitted it, recovers to the signing
// identity. A status that describes another transaction than the one asked
// for is an error.
func (e *rheaEngine) findOurExec(ctx context.Context, txHash string, op *RheaOp, sr *rhea.SignedRequest) (*rheaExecScan, error) {
	raw, err := e.chain.TxStatus(ctx, txHash, e.dep.Relayer, nearrpc.TxWaitNone)
	if err != nil {
		return nil, err
	}
	tree, err := rhea.DecodeTxTree(raw)
	if err != nil {
		return nil, err
	}
	if tree.Hash != txHash {
		return nil, fmt.Errorf("status for %s describes %s", txHash, tree.Hash)
	}
	calls, err := tree.ExecCalls(e.dep)
	if err != nil {
		return nil, err
	}
	want, err := sr.Business.Canonical()
	if err != nil {
		return nil, err
	}
	scan := &rheaExecScan{}
	if scan.incomplete = tree.Complete(); scan.incomplete == nil {
		scan.incomplete = tree.EvidenceAvailable()
	}
	for _, c := range calls {
		if c.MCA != op.MCA {
			continue
		}
		got, cerr := c.Args.Business.Canonical()
		signer, serr := c.Args.Business.EncodedSigner(c.Args.Signature)
		if serr != nil {
			signer = ""
		}
		if c.Outcome != nil && c.Outcome.Status.OK() {
			if n, err := c.Args.Business.NonceValue(); err == nil {
				a := &rheaAdmitted{txHash: txHash, nonce: n, signer: signer, wallet: c.Args.SignerWallet}
				if cerr == nil {
					a.business = got
				}
				scan.admitted = append(scan.admitted, a)
			}
		}
		if cerr != nil || !bytes.Equal(got, want) || !c.Args.SignerWallet.Same(sr.SignerWallet) || signer != rhea.Identity(op.Identity) {
			continue
		}
		if scan.ours != nil {
			return nil, fmt.Errorf("transaction %s carries the business twice", txHash)
		}
		scan.ours = &rheaOurExec{txHash: txHash, tree: tree, call: c}
	}
	return scan, nil
}

// superseding returns a business the scan shows admitted at the operation's
// nonce that provably is not the operation's, provided the transaction is
// final and fully reported: it canonicalizes, differs from the operation's
// canonical bytes, and its signature recovers, over its own canonical
// bytes, to the exec's own signer wallet (rhea.Wallet.Same). That wallet
// may be the operation's identity or another wallet registered on the
// MCA. The nonce only rises, so the operation's business can then never be
// admitted. Any other exec admitted at the nonce proves nothing: one that
// cannot be canonicalized, one whose signature recovers to no identity or
// to a key other than its signer wallet (the operation's own business
// re-encoded with an extra member recovers to an unrelated key), one
// signed for a wallet kind whose signatures are not recovered here (only
// EVM is), or one carrying the operation's bytes under a signer wallet
// that does not match.
func (s *rheaExecScan) superseding(op *RheaOp, want []byte) *rheaAdmitted {
	if s.incomplete != nil || (s.ours != nil && !s.ours.failed()) {
		return nil
	}
	for _, a := range s.admitted {
		if a.nonce == op.Relayer.Nonce && a.business != nil && !bytes.Equal(a.business, want) &&
			a.signer != "" && a.signer.Wallet().Same(a.wallet) {
			return a
		}
	}
	return nil
}

// rheaSearch is the outcome of a relayer history search for an operation's
// exec. With neither set, the search was inconclusive: the nonce is
// positively accounted for only by a superseding business (see
// rheaExecScan.superseding). Reaching the end of the relayer history
// without one proves nothing, since the nonce may have been consumed
// outside the relayer (on_auth, for example) or by work the history does
// not index, and an exec at the nonce that is neither the operation's nor
// a superseding business may still be the operation's business re-encoded.
type rheaSearch struct {
	ours        *rheaOurExec
	superseding *rheaAdmitted
}

// searchExec looks through the MCA's relayer history for an exec carrying
// the operation's signed business, or a different business admitted at its
// nonce. History is newest first, so the search stops at an admitted exec
// older than the operation's nonce. A relayer transaction that cannot be
// read may be the one sought, so a search that finds nothing after a read
// failure is an error, not an absence.
func (e *rheaEngine) searchExec(ctx context.Context, op *RheaOp, sr *rhea.SignedRequest) (*rheaSearch, error) {
	want, err := sr.Business.Canonical()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	received := 0
	var readErrs []string
	finish := func() (*rheaSearch, error) {
		if len(readErrs) > 0 {
			return nil, fmt.Errorf("%d relayer transactions could not be read (first: %s)", len(readErrs), readErrs[0])
		}
		return &rheaSearch{}, nil
	}
	for page := 1; page <= rheaExecSearchRecords/rheaHistoryPageSize; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hp, err := e.history.History(ctx, op.MCA, page, rheaHistoryPageSize)
		if err != nil {
			return nil, fmt.Errorf("relayer history unavailable: %w", err)
		}
		if len(hp.Records) > rheaHistoryPageSize {
			return nil, fmt.Errorf("history page %d has %d records, more than requested", page, len(hp.Records))
		}
		fresh := 0
		for _, rec := range hp.Records {
			if received++; received > rheaExecSearchRecords {
				return finish()
			}
			key := rheaHistoryKey(rec)
			if seen[key] {
				continue
			}
			seen[key] = true
			fresh++
			if rec.Type != rhea.HistoryTypeRelayer {
				continue
			}
			scan, err := e.findOurExec(ctx, rec.RequestHash, op, sr)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				readErrs = append(readErrs, fmt.Sprintf("%s: %v", rec.RequestHash, err))
				continue
			}
			// A failed exec of the same business (an identical resubmission
			// rejected after the original executed) was not admitted; keep
			// looking for the admitted one.
			if scan.ours != nil && !scan.ours.failed() {
				return &rheaSearch{ours: scan.ours}, nil
			}
			if a := scan.superseding(op, want); a != nil {
				return &rheaSearch{superseding: a}, nil
			}
			for _, a := range scan.admitted {
				if a.nonce < op.Relayer.Nonce {
					return finish()
				}
			}
		}
		if len(hp.Records) == 0 || page >= hp.TotalPage || fresh == 0 {
			return finish()
		}
	}
	return finish()
}

// pollWithdraw advances a withdrawal or sweep: submission until an exec
// carrying its business is attributed, then its 1Click leg. A sweep into
// supply has no leg and ends with its exec attribution.
func (e *rheaEngine) pollWithdraw(ctx context.Context, op *RheaOp) error {
	if op.Relayer == nil || (op.Leg == nil && op.Kind != db.RheaOpSweep) {
		return errors.New("withdrawal without a signed request or 1Click leg")
	}
	switch op.State {
	case db.RheaStateSigned, db.RheaStateSubmitted, db.RheaStateSubmitUnknown, db.RheaStateNonceConsumedUnattributed:
		return e.backoffOnError(ctx, op, e.resolveSubmission(ctx, op))
	}
	if op.Kind == db.RheaOpSweep && op.State == db.RheaStateExecuted {
		return e.backoffOnError(ctx, op, e.reattributeSweep(ctx, op))
	}
	if op.Leg == nil {
		return fmt.Errorf("sweep into supply in state %s", op.State)
	}
	if op.State == intents.StatusRefunded {
		return e.backoffOnError(ctx, op, e.attributeWithdrawRefund(ctx, op))
	}
	return e.pollWithdrawLeg(ctx, op)
}

// resolveSubmission determines what became of a signed withdrawal. An exec
// carrying the exact signed business, found through the relayer's batch or
// history and read from the chain, is attributed. A different business
// admitted at the signed nonce, in a final and fully reported transaction,
// supersedes it: NOT_EXECUTED. Otherwise the final chain state decides: a
// consumed nonce with no attributable exec is NONCE_CONSUMED_UNATTRIBUTED;
// an unconsumed nonce at a final block past the deadline plus a margin is
// NOT_EXECUTED (flagged unconfirmed pending the funded U5 check); before the
// deadline an unknown submission is resubmitted identically, which cannot
// execute twice. A pass that ends inconclusive backs off, and the backoff is
// checked before any network read.
func (e *rheaEngine) resolveSubmission(ctx context.Context, op *RheaOp) error {
	if !e.attributionDue(op.ID) {
		return nil
	}
	sr, err := rhea.ParseSignedRequest(op.Relayer.SignedRequest)
	if err != nil {
		return fmt.Errorf("persisted signed request: %w", err)
	}
	want, err := sr.Business.Canonical()
	if err != nil {
		return fmt.Errorf("persisted signed request: %w", err)
	}
	candidates := []string{}
	if op.Relayer.TxHash != "" {
		candidates = append(candidates, op.Relayer.TxHash)
	}
	batchDone := false
	if op.Relayer.BatchID != "" {
		reqs, err := e.submitter.BatchStatus(ctx, op.Relayer.BatchID)
		if err != nil {
			e.log.Meter("batch:"+op.ID, 10*time.Minute).Warnf("Relayer batch status for %s unavailable: %v", op.ID, err)
		}
		for _, r := range reqs {
			if r.Result != nil && r.Result.TxHash != "" && r.Result.TxHash != op.Relayer.TxHash {
				candidates = append(candidates, r.Result.TxHash)
			}
			if r.BatchStatus == rhea.BatchComplete {
				batchDone = true
				if r.Result != nil && r.Result.TxHash == "" && (r.Result.TxErrMsg != "" || r.Result.OtherErrMsg != "") {
					msg := strings.TrimSpace(r.Result.TxErrMsg + " " + r.Result.OtherErrMsg)
					updated, _ := e.updateOp(op.ID, func(o *RheaOp) bool {
						if o.State != db.RheaStateSubmitted {
							return false
						}
						o.State = db.RheaStateSubmitUnknown
						o.Relayer.RelayerError = rhea.ErrorText(msg)
						return true
					})
					if updated != nil {
						e.log.Warnf("Relay batch %s reports %s %s not broadcast: tx error %q, other error %q",
							op.Relayer.BatchID, op.Kind, op.ID, rhea.ErrorText(r.Result.TxErrMsg), rhea.ErrorText(r.Result.OtherErrMsg))
					}
				}
			}
		}
	}
	if fresh, err := e.db.RheaOp(op.ID); err == nil {
		op = fresh
	}
	if !resolvingSubmission(op) {
		return nil
	}
	for _, h := range candidates {
		scan, err := e.findOurExec(ctx, h, op, sr)
		if err != nil {
			e.log.Meter("exec:"+op.ID+h, 10*time.Minute).Warnf("Exec %s for withdrawal %s unreadable: %v", h, op.ID, err)
			continue
		}
		if scan.ours != nil && !scan.ours.failed() {
			return e.attributeExec(ctx, op, scan.ours)
		}
		if a := scan.superseding(op, want); a != nil {
			return e.supersede(ctx, op, a)
		}
	}

	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		return err
	}
	nonce, _, err := e.reader.Nonce(ctx, op.MCA, block.Hash)
	if err != nil {
		return err
	}
	switch {
	case nonce > op.Relayer.Nonce:
		search, err := e.searchExec(ctx, op, sr)
		if err != nil {
			return err
		}
		if search.ours != nil {
			return e.attributeExec(ctx, op, search.ours)
		}
		if search.superseding != nil {
			return e.supersede(ctx, op, search.superseding)
		}
		// An unattributed nonce never rests on final evidence: the
		// operation's own exec, once found, is attributed, and a
		// superseding business ends it NOT_EXECUTED. The
		// unattributed-nonce override (RheaOverrideOp), which
		// observeUnattributed dates, acknowledges the condition and
		// resolves nothing: this search keeps running.
		updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			if !resolvingSubmission(o) {
				return false
			}
			if o.State == db.RheaStateNonceConsumedUnattributed && !o.EvidenceFinal {
				return false
			}
			o.State = db.RheaStateNonceConsumedUnattributed
			o.EvidenceFinal = false
			o.Notes = fmt.Sprintf("nonce %d was consumed by an exec that does not carry this business, or one not yet found", o.Relayer.Nonce)
			return true
		})
		if err != nil {
			return err
		}
		e.deferAttribution(op.ID, fmt.Sprintf("nonce %d consumed, no attributable exec", op.Relayer.Nonce))
		if updated != nil && op.State != db.RheaStateNonceConsumedUnattributed {
			e.log.Warnf("Withdrawal %s: %s", updated.ID, updated.Notes)
			e.notifyWithdraw(updated)
		}
		if fresh, err := e.db.RheaOp(op.ID); err == nil && fresh.State == db.RheaStateNonceConsumedUnattributed && fresh.Active() {
			e.observeUnattributed(ctx, fresh)
		}
		return nil
	case nonce < op.Relayer.Nonce:
		return fmt.Errorf("the MCA's nonce %d is below the signed nonce %d", nonce, op.Relayer.Nonce)
	}
	// The nonce is unconsumed at the final block.
	if block.Timestamp.After(op.Relayer.Deadline.Add(rheaNotExecutedMargin)) {
		// NOT_EXECUTED is terminal and frees the nonce's funds for reuse,
		// so one endpoint's view does not decide it: a quorum of endpoints
		// must know the block and report the nonce unconsumed there.
		if err := e.corroborateUnconsumed(ctx, op.MCA, block, op.Relayer.Nonce); err != nil {
			e.deferAttribution(op.ID, err.Error())
			return nil
		}
		updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			if !resolvingSubmission(o) || o.State == db.RheaStateNonceConsumedUnattributed {
				return false
			}
			o.State = db.RheaStateNotExecuted
			o.Relayer.Unconfirmed = true
			o.Notes = fmt.Sprintf("nonce %d unconsumed at final block %d, past the deadline", o.Relayer.Nonce, block.Height)
			return true
		})
		if err != nil {
			return err
		}
		if updated != nil {
			e.log.Infof("Withdrawal %s not executed: %s", updated.ID, updated.Notes)
			e.notifyWithdraw(updated)
		}
		return nil
	}
	if !block.Timestamp.Before(op.Relayer.Deadline) {
		return nil // past the deadline, inside the margin: wait
	}
	resubmit := op.State == db.RheaStateSigned || op.State == db.RheaStateSubmitUnknown ||
		(op.State == db.RheaStateSubmitted && batchDone && len(candidates) == 0)
	if !resubmit || !e.claimSubmit(op.ID, false) {
		return nil
	}
	e.log.Infof("Resubmitting withdrawal %s (identical signed request)", op.ID)
	e.submit(ctx, op, sr)
	return nil
}

// corroborateUnconsumed checks with a quorum of endpoints (see
// nearrpc.Client.CallQuorum) that the final block has the height and time
// the decision used, and that the MCA's nonce at it is still the signed
// nonce. An endpoint that does not know the block or cannot be reached
// abstains; too few answers, or any answer reporting another height, time,
// or nonce, leaves the outcome uncorroborated.
func (e *rheaEngine) corroborateUnconsumed(ctx context.Context, mca string, block *nearrpc.BlockHeader, nonce uint64) error {
	hdrs, err := e.chain.BlockByHashQuorum(ctx, block.Hash)
	if err != nil {
		return fmt.Errorf("final block %d not corroborated: %v", block.Height, err)
	}
	if len(hdrs) == 0 {
		return fmt.Errorf("final block %d not corroborated: no endpoints", block.Height)
	}
	for _, h := range hdrs {
		if h.Hash != block.Hash || h.Height != block.Height || !h.Timestamp.Equal(block.Timestamp) {
			err := fmt.Errorf("final block %d not corroborated: %s reports block %s at height %d, time %s",
				block.Height, h.Endpoint, h.Hash, h.Height, h.Timestamp.UTC().Format(time.RFC3339))
			e.log.Meter("disagree:"+mca, 10*time.Minute).Warnf("RPC endpoints disagree: %v", err)
			return err
		}
	}
	return e.corroborateNonce(ctx, mca, block, nonce, false)
}

// corroborateConsumed checks with a quorum of endpoints that the MCA's
// nonce at the latest final block is above nonce: some business was
// admitted at it, and no business signed for it can be admitted again.
func (e *rheaEngine) corroborateConsumed(ctx context.Context, mca string, nonce uint64) error {
	block, err := e.chain.FinalBlock(ctx)
	if err != nil {
		return fmt.Errorf("consumed nonce %d not corroborated: %w", nonce, err)
	}
	return e.corroborateNonce(ctx, mca, block, nonce, true)
}

// corroborateNonce reads the MCA's nonce at block from a quorum of
// endpoints and requires every answer to report it above nonce (consumed)
// or equal to it (not consumed).
func (e *rheaEngine) corroborateNonce(ctx context.Context, mca string, block *nearrpc.BlockHeader, nonce uint64, consumed bool) error {
	claim := "unconsumed"
	if consumed {
		claim = "consumed"
	}
	res, err := e.chain.CallFunctionQuorum(ctx, mca, "get_nonce", []byte("{}"), block.Hash)
	if err != nil {
		return fmt.Errorf("%s nonce %d not corroborated: %v", claim, nonce, err)
	}
	if len(res) == 0 {
		return fmt.Errorf("%s nonce %d not corroborated: no endpoints", claim, nonce)
	}
	for _, r := range res {
		var s string
		if r.BlockHash != block.Hash || r.BlockHeight != block.Height || json.Unmarshal(r.Result, &s) != nil {
			return fmt.Errorf("%s nonce %d not corroborated: %s answered for another block or unreadably", claim, nonce, r.Endpoint)
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err == nil && ((consumed && n > nonce) || (!consumed && n == nonce)) {
			continue
		}
		err = fmt.Errorf("%s nonce %d not corroborated: %s reports nonce %s at block %d", claim, nonce, r.Endpoint, s, block.Height)
		e.log.Meter("disagree:"+mca, 10*time.Minute).Warnf("RPC endpoints disagree: %v", err)
		return err
	}
	return nil
}

// supersede ends an operation whose nonce a different business consumed,
// once a quorum of endpoints corroborates that the nonce is consumed at a
// final block. Until then the operation stays as it is and backs off.
func (e *rheaEngine) supersede(ctx context.Context, op *RheaOp, a *rheaAdmitted) error {
	if err := e.corroborateConsumed(ctx, op.MCA, op.Relayer.Nonce); err != nil {
		e.deferAttribution(op.ID, fmt.Sprintf("superseding exec %s: %v", a.txHash, err))
		return nil
	}
	return e.markSuperseded(op, a)
}

// markSuperseded ends an operation whose signed nonce a different business
// consumed, recording that exec and the business's hash.
func (e *rheaEngine) markSuperseded(op *RheaOp, a *rheaAdmitted) error {
	sum := sha256.Sum256(a.business)
	bizHash := hex.EncodeToString(sum[:])
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !resolvingSubmission(o) {
			return false
		}
		o.State = db.RheaStateNotExecuted
		o.Relayer.Unconfirmed = false
		o.Relayer.SupersededBy = a.txHash
		o.Relayer.SupersedingBusiness = bizHash
		o.EvidenceFinal = false
		o.Notes = fmt.Sprintf("nonce %d was consumed by a different business (SHA-256 %s) in exec %s; this business can never be admitted",
			a.nonce, bizHash, a.txHash)
		return true
	})
	if err != nil {
		return err
	}
	if updated != nil {
		e.log.Warnf("Withdrawal %s superseded: %s", updated.ID, updated.Notes)
		e.notifyWithdraw(updated)
	}
	return nil
}

// resolvingSubmission reports whether an operation is still waiting for its
// business's outcome.
func resolvingSubmission(op *RheaOp) bool {
	return db.RheaPendingBusinessStates[op.State] || op.State == db.RheaStateNonceConsumedUnattributed
}

// claimSubmit claims the right to send an operation's signed request to the
// relayer. Execute claims before the SIGNED operation is stored, and the
// poller before every resubmission, so no two submissions of one operation
// are ever in flight together. A claim fails while another is held and,
// except for the first submission, within rheaResubmitInterval of the last
// one.
func (e *rheaEngine) claimSubmit(id string, first bool) bool {
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	if e.submitting[id] {
		return false
	}
	if next, ok := e.attrNext[rheaResubmitKey(id)]; !first && ok && e.now().Before(next) {
		return false
	}
	e.submitting[id] = true
	return true
}

// releaseSubmit ends a submission claim and starts the resubmission
// interval. The stored operation is reloaded under opMtx, then attrMtx
// (the engine's lock order), and the interval starts only while it is
// still in a pending-business state and not dismissed: a slow Submit that
// returns after the poller moved the operation on leaves no key behind.
func (e *rheaEngine) releaseSubmit(id string) {
	e.opMtx.Lock()
	defer e.opMtx.Unlock()
	op, err := e.db.RheaOp(id)
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	delete(e.submitting, id)
	if err == nil && op.Dismissal == nil && db.RheaPendingBusinessStates[op.State] {
		e.attrNext[rheaResubmitKey(id)] = e.now().Add(rheaResubmitInterval)
	}
}

// abandonSubmit drops a claim for a submission that never happened.
func (e *rheaEngine) abandonSubmit(id string) {
	e.attrMtx.Lock()
	defer e.attrMtx.Unlock()
	delete(e.submitting, id)
}

func rheaResubmitKey(id string) string {
	return "resubmit:" + id
}

// attributeExec records the outcome of an exec that carries the operation's
// business. The tree must be final and fully reported; until it is, the
// exec is recorded and the operation waits. Evidence is read only from the
// exec's own receipt subtree, so sibling work in the same transaction is
// never credited to it:
//
//   - sent: NEP-141 transfers from the MCA to the deposit address. Any sent
//     amount funds the 1Click leg, which is then tracked whatever else
//     failed (DELIVERING); with nothing sent the operation is EXEC_FAILED.
//   - the fee: a transfer from Burrow to the relayer of the fee, credited
//     only with Burrow's withdraw_succeeded for the MCA of the fee in
//     internal units.
//   - tokens left in the MCA: transfers from Burrow into the MCA (the
//     withdrawal may withdraw less than its maximum) less what was sent,
//     recorded as STRANDED funds. Burrow's withdraw_succeeded events must
//     account for the fee and everything transferred into the MCA;
//     otherwise the discrepancy is noted.
func (e *rheaEngine) attributeExec(ctx context.Context, op *RheaOp, x *rheaOurExec) error {
	complete := x.tree.Complete()
	if complete == nil {
		complete = x.tree.EvidenceAvailable()
	}
	if complete != nil || x.call.Outcome == nil || !x.call.Outcome.Status.OK() {
		if complete == nil {
			complete = errors.New("the exec outcome is not known")
		}
		_, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			if !resolvingSubmission(o) || o.Relayer.TxHash == x.txHash {
				return false
			}
			o.Relayer.TxHash = x.txHash
			o.Notes = fmt.Sprintf("exec %s found; receipts pending: %v", x.txHash, complete)
			return true
		})
		if err != nil {
			return err
		}
		e.deferAttribution(op.ID, fmt.Sprintf("exec %s receipts pending: %v", x.txHash, complete))
		return nil
	}
	// The exec is admitted, final, and fully reported: the business at its
	// nonce is verified complete.
	e.advanceCheckpointPast(op, op.Relayer.Nonce)
	if op.Kind == db.RheaOpSweep {
		return e.attributeSweepExec(ctx, op, x)
	}
	sub := x.tree.Subtree(x.call.ReceiptID)
	xfers, err := x.tree.FTTransfers()
	if err != nil {
		return err
	}
	// The exec's transfers through the MCA (Burrow's transfer in, the
	// transfer to the deposit address out) are ledger events, read before
	// opMtx; nothing is stored until every height resolves.
	ledger, err := e.ledgerEvents(ctx, x.tree, sub, op.TokenID, op.MCA)
	if err != nil {
		return fmt.Errorf("exec %s: %w", x.txHash, err)
	}
	// The exec is the withdrawal's only phase in the pool: its releases,
	// the relayer fee's included, are its pool flows.
	flows, err := e.poolFlows(ctx, x.tree, sub, op.TokenID, op.MCA)
	if err != nil {
		return fmt.Errorf("exec %s: %w", x.txHash, err)
	}
	evs, err := x.tree.BurrowEvents(e.dep.Burrow)
	if err != nil {
		return err
	}
	fee, err := parseTokenAmount(op.Fee)
	if err != nil {
		return fmt.Errorf("bad persisted fee: %w", err)
	}
	asset, _, err := e.reader.Asset(ctx, op.TokenID, "")
	if err != nil {
		return fmt.Errorf("market %s: %w", op.TokenID, err)
	}
	xd := asset.Config.ExtraDecimals
	sum := func(from, to string) (*big.Int, int) {
		v, n := new(big.Int), 0
		for _, t := range xfers {
			if sub[t.ReceiptID] && t.Token == op.TokenID && t.From == from && t.To == to {
				v.Add(v, t.Amount)
				n++
			}
		}
		return v, n
	}
	sent, _ := sum(op.MCA, op.Leg.DepositAddress)
	inMCA, _ := sum(e.dep.Burrow, op.MCA)
	feeMoved, feeTransfers := sum(e.dep.Burrow, e.dep.Relayer)
	succeeded := new(big.Int)
	feeSucceeded := false
	for _, ev := range evs {
		if !sub[ev.ReceiptID] || ev.Event != rhea.BurrowEventWithdrawSucceeded || ev.AccountID != op.MCA || ev.TokenID != op.TokenID {
			continue
		}
		succeeded.Add(succeeded, ev.Amount)
		if ev.Amount.Cmp(rhea.ToInternal(fee, xd)) == 0 {
			feeSucceeded = true
		}
	}
	feePaid := feeTransfers == 1 && feeMoved.Cmp(fee) == 0 && feeSucceeded
	var notes []string
	notes = append(notes, fmt.Sprintf("fee paid %t, withdrawn into the account %s, sent %s", feePaid, inMCA, sent))
	accounted := rhea.ToInternal(inMCA, xd)
	if feePaid {
		accounted.Add(accounted, rhea.ToInternal(fee, xd))
	}
	if succeeded.Cmp(accounted) != 0 {
		notes = append(notes, fmt.Sprintf("Burrow recorded %s internal units withdrawn, transfers account for %s", succeeded, accounted))
	}
	left := new(big.Int).Sub(inMCA, sent)
	var drawn *big.Int
	if left.Sign() < 0 {
		// The transfer drew on the MCA's plain balance: Burrow's
		// withdrawal failed or delivered less. That much stayed supplied,
		// and the plain balance it came from may be other operations'
		// STRANDED tokens, which it uses up.
		drawn = new(big.Int).Neg(left)
		left.SetInt64(0)
		notes = append(notes, fmt.Sprintf("%s more was sent than withdrawn, from the account's own balance; that much is still supplied", drawn))
	}
	if signed, err := parseTokenAmount(op.Amount); err == nil && sent.Sign() > 0 && sent.Cmp(signed) < 0 {
		notes = append(notes, fmt.Sprintf("the signed amount was %s", op.Amount))
	}
	var ledgerErr error
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if !resolvingSubmission(o) {
			return false
		}
		if err := e.storePhase(o, ledger, flows, true); err != nil {
			ledgerErr = err
			return false
		}
		e.recordSplit(o)
		if drawn != nil {
			// A summary: the ledger applies the exec's transfers.
			o.DrawnFromAccount = drawn.String()
		}
		o.Relayer.TxHash = x.txHash
		if feePaid {
			o.Fees = fee.String()
		}
		if left.Sign() > 0 {
			o.Refunds = append(o.Refunds, db.RheaRefund{Account: o.MCA, Amount: left.String()})
			o.Stranded = sumRefunds(o.Refunds, o.MCA).String()
			notes = append(notes, fmt.Sprintf("%s left in the account", left))
		}
		o.Notes = strings.Join(notes, "; ")
		if sent.Sign() > 0 {
			o.State = db.RheaStateDelivering
			o.Leg.Status = IntentsStateDepositSent
			o.Leg.DepositTxID = x.txHash
			return true
		}
		o.State = db.RheaStateExecFailed
		return true
	})
	if err != nil {
		return err
	}
	if ledgerErr != nil {
		return fmt.Errorf("withdrawal %s exec %s: %w", op.ID, x.txHash, ledgerErr)
	}
	if updated != nil {
		e.log.Infof("Withdrawal %s exec %s: %s (%s)", updated.ID, x.txHash, updated.State, updated.Notes)
		e.notifyWithdraw(updated)
		if updated.State == db.RheaStateDelivering {
			return e.pollWithdrawLeg(ctx, updated)
		}
	}
	return nil
}

// sumRefunds totals the refunds recorded into an account.
func sumRefunds(refunds []db.RheaRefund, account string) *big.Int {
	v := new(big.Int)
	for _, r := range refunds {
		if r.Account != account {
			continue
		}
		if a, err := parseTokenAmount(r.Amount); err == nil {
			v.Add(v, a)
		}
	}
	return v
}

// withdrawLeg returns a withdrawal's 1Click leg. Its state is the leg
// status, separate from the operation state.
func withdrawLeg(op *RheaOp) *intentsLeg {
	return &intentsLeg{
		State:        op.Leg.Status,
		Inferred:     op.Leg.Inferred,
		InferredFrom: op.Leg.InferredFrom,
		Deadline:     op.Leg.Deadline,
		DepositTxID:  op.Leg.DepositTxID,
		RefundReason: op.Leg.RefundReason,
	}
}

// setWithdrawLeg copies a leg back to its withdrawal and derives the
// operation state: SUCCESS is WITHDRAWN, a refund is REFUNDED until the
// refund into the MCA is attributed, FAILED is FAILED, and anything else is
// DELIVERING.
func setWithdrawLeg(op *RheaOp, l *intentsLeg) {
	op.Leg.Status = l.State
	op.Leg.Inferred = l.Inferred
	op.Leg.InferredFrom = l.InferredFrom
	op.Leg.RefundReason = l.RefundReason
	switch l.State {
	case intents.StatusSuccess:
		op.State = db.RheaStateWithdrawn
		if op.DrawnFromAccount != "" {
			op.State = db.RheaStateWithdrawnFromAccount
		}
	case intents.StatusRefunded:
		op.State = intents.StatusRefunded
	case intents.StatusFailed:
		op.State = intents.StatusFailed
	default:
		op.State = db.RheaStateDelivering
	}
}

// pollWithdrawLeg advances a withdrawal's 1Click leg under the shared leg
// rules. The deposit was made by the MCA, so there is no wallet deposit to
// check for rejection.
func (e *rheaEngine) pollWithdrawLeg(ctx context.Context, op *RheaOp) error {
	if withdrawLeg(op).retireDue(e.now()) {
		_, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			l := withdrawLeg(o)
			if !l.retire() {
				return false
			}
			setWithdrawLeg(o, l)
			return true
		})
		return err
	}
	ieng, err := e.oneClick()
	if err != nil {
		return err
	}
	status, err := e.legStatus(ctx, ieng, op)
	if err != nil && !errors.Is(err, intents.ErrSwapNotFound) {
		return err
	}
	if err == nil && status.Status != intents.StatusPendingDeposit {
		updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			l := withdrawLeg(o)
			if !l.canAdopt(status.Status) {
				return false
			}
			hashes := status.SwapDetails.NearTxHashes
			destTxs := txHashes(status.SwapDetails.DestinationChainTxs)
			if l.State == status.Status && !l.Inferred && sameStrings(hashes, o.Leg.NearTxHashes) &&
				sameStrings(destTxs, o.Leg.DestTxIDs) {
				return false
			}
			l.adopt(status.Status)
			if r := status.SwapDetails.RefundReason; r != "" {
				l.RefundReason = r
			}
			setWithdrawLeg(o, l)
			o.Leg.NearTxHashes = hashes
			if status.Status == intents.StatusSuccess {
				o.Leg.DestTxIDs = destTxs
				o.Leg.Delivered = status.SwapDetails.AmountOut
			}
			return true
		})
		if err != nil {
			return err
		}
		if updated != nil {
			e.notifyWithdraw(updated)
			switch updated.State {
			case db.RheaStateWithdrawn, db.RheaStateWithdrawnFromAccount:
				if e.c != nil {
					e.c.updateAssetBalance(updated.WalletAssetID)
					e.recordLegPayout(updated)
				}
				return nil
			case intents.StatusRefunded:
				return e.attributeWithdrawRefund(ctx, updated)
			}
		}
	}
	var outcome legTimeout
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if o.State != db.RheaStateDelivering {
			return false
		}
		l := withdrawLeg(o)
		if outcome = l.applyTimeout(e.now()); outcome == legTimeoutNone {
			return false
		}
		setWithdrawLeg(o, l)
		return true
	})
	if err != nil {
		return err
	}
	if updated != nil {
		e.log.Warnf("Withdrawal %s leg timed out: %s (%s)", updated.ID, updated.State, updated.Leg.RefundReason)
		e.notifyWithdraw(updated)
	}
	return nil
}

// refundPayout is the receipt subtree of an attributed 1Click refund
// payout to the MCA.
type refundPayout struct {
	tree *rhea.TxTree
	sub  map[string]bool
}

// attributeWithdrawRefund attributes a refunded withdrawal leg. 1Click
// refunds to the MCA; the refund is STRANDED funds only on positive evidence
// that it was paid to the MCA and stayed there:
//
//   - 1Click reports the refunded amount;
//   - every reported transaction is established (hash-bound, final, fully
//     reported), except the withdrawal's own exec, whose role is known;
//   - exactly one verifier payout (dip4 ft_withdraw) of the token to the
//     MCA, for the refunded amount, made as a plain transfer (no message,
//     so no MCA code ran on receipt);
//   - the NEP-141 transfer from the verifier to the MCA for that amount in
//     the payout's own receipt subtree;
//   - no transfer of the token out of the MCA in any reported transaction.
//
// Until then the operation stays REFUNDED and active, retried with backoff.
func (e *rheaEngine) attributeWithdrawRefund(ctx context.Context, op *RheaOp) error {
	// The backoff is checked before any network read.
	if !e.attributionDue(op.ID) {
		return nil
	}
	ieng, err := e.oneClick()
	if err != nil {
		return err
	}
	status, err := e.legStatus(ctx, ieng, op)
	if err != nil {
		return err
	}
	hashes := status.SwapDetails.NearTxHashes
	if !sameStrings(hashes, op.Leg.NearTxHashes) {
		if updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
			o.Leg.NearTxHashes = hashes
			o.EvidenceFinal = false
			return true
		}); err == nil && updated != nil {
			op = updated
		}
	}
	reason, amount, final, payout := e.refundEvidence(ctx, op, hashes, status.SwapDetails.RefundedAmount)
	// The payout's transfer into the MCA is a ledger event at its own
	// receipt's block, read before opMtx; the refund is stored only with
	// it.
	var ledger []db.RheaLedgerEvent
	if reason == "" {
		if ledger, err = e.ledgerEvents(ctx, payout.tree, payout.sub, op.TokenID, op.MCA); err != nil {
			return fmt.Errorf("withdrawal %s refund: %w", op.ID, err)
		}
	}
	var ledgerErr error
	updated, err := e.updateOp(op.ID, func(o *RheaOp) bool {
		if o.State != intents.StatusRefunded {
			return false
		}
		if reason != "" {
			if o.Notes == reason && o.EvidenceFinal == final {
				return false
			}
			o.Notes = reason
			o.EvidenceFinal = final
			return true
		}
		if _, err := e.storeLedger(o, ledger); err != nil {
			ledgerErr = err
			return false
		}
		o.EvidenceFinal = false
		o.State = db.RheaStateStranded
		o.Refunds = append(o.Refunds, db.RheaRefund{Account: o.MCA, Amount: amount.String()})
		o.Stranded = sumRefunds(o.Refunds, o.MCA).String()
		o.Notes = fmt.Sprintf("1Click refunded %s into the account", amount)
		return true
	})
	if err != nil {
		return err
	}
	if ledgerErr != nil {
		return fmt.Errorf("withdrawal %s refund: %w", op.ID, ledgerErr)
	}
	if reason != "" {
		e.deferAttribution(op.ID, reason)
	} else {
		e.clearAttributionBackoff(op.ID)
	}
	if updated != nil && updated.State == db.RheaStateStranded {
		e.log.Infof("Withdrawal %s refund attributed: %s", updated.ID, updated.Notes)
		e.notifyWithdraw(updated)
	}
	return nil
}

// refundEvidence checks the refund evidence described at
// attributeWithdrawRefund. It returns the refunded amount, or the reason
// the refund cannot be attributed yet and whether that reason rests on
// final evidence: every reported transaction read, final, and fully
// reported.
func (e *rheaEngine) refundEvidence(ctx context.Context, op *RheaOp, hashes []string, refunded string) (string, *big.Int, bool, *refundPayout) {
	// A list over the bound was cut short by legStatus: its prefix is
	// never credited, and nothing is read.
	if len(hashes) > rheaMaxReportedHashes {
		return fmt.Sprintf("1Click reported more than %d NEAR transactions; not read", rheaMaxReportedHashes), nil, false, nil
	}
	amount, err := parseTokenAmount(refunded)
	if err != nil || amount.Sign() == 0 {
		return "1Click reported no refunded amount", nil, false, nil
	}
	type payout struct {
		tree *rhea.TxTree
		w    *rhea.VerifierWithdrawal
	}
	var payouts []payout
	var trees []*rhea.TxTree
	seen := map[string]bool{}
	for _, h := range hashes {
		if seen[h] || h == op.Relayer.TxHash {
			continue
		}
		seen[h] = true
		raw, err := e.chain.TxStatus(ctx, h, rheaVerifier, nearrpc.TxWaitNone)
		if err != nil {
			return fmt.Sprintf("reported NEAR transaction %s could not be read: %v", h, err), nil, false, nil
		}
		tree, err := rhea.DecodeTxTree(raw)
		if err != nil {
			return fmt.Sprintf("reported NEAR transaction %s is malformed: %v", h, err), nil, false, nil
		}
		if tree.Hash != h {
			return fmt.Sprintf("the status for %s describes %s", h, tree.Hash), nil, false, nil
		}
		if err := tree.Complete(); err != nil {
			return fmt.Sprintf("reported NEAR transaction %s is not final: %v", h, err), nil, false, nil
		}
		if err := tree.EvidenceAvailable(); err != nil {
			return fmt.Sprintf("reported NEAR transaction %s: %v", h, err), nil, false, nil
		}
		ws, err := tree.VerifierWithdrawals(rheaVerifier)
		if err != nil {
			return fmt.Sprintf("reported NEAR transaction %s: %v", h, err), nil, false, nil
		}
		for _, w := range ws {
			if w.ReceiverID == op.MCA && w.Token == op.TokenID {
				payouts = append(payouts, payout{tree: tree, w: w})
			}
		}
		trees = append(trees, tree)
	}
	switch {
	case len(payouts) == 0:
		return "no reported NEAR transaction shows the refund paid to the account", nil, len(trees) > 0, nil
	case len(payouts) > 1:
		return fmt.Sprintf("%d payouts to the account; the refund is ambiguous", len(payouts)), nil, true, nil
	}
	p := payouts[0]
	if p.w.Amount.Cmp(amount) != 0 {
		return fmt.Sprintf("the payout of %s does not match the refunded %s", p.w.Amount, amount), nil, true, nil
	}
	if p.w.Msg != "" {
		return "the refund was paid with a message, which runs the account's code; not attributed", nil, true, nil
	}
	sub := p.tree.Subtree(p.w.ReceiptID)
	xfers, err := p.tree.FTTransfers()
	if err != nil {
		return fmt.Sprintf("transfers unreadable: %v", err), nil, false, nil
	}
	in := 0
	for _, t := range xfers {
		if sub[t.ReceiptID] && t.Token == op.TokenID && t.From == rheaVerifier && t.To == op.MCA && t.Amount.Cmp(amount) == 0 {
			in++
		}
	}
	if in != 1 {
		return "the payout's transfer into the account is not in its receipts", nil, true, nil
	}
	for _, tree := range trees {
		xs, err := tree.FTTransfers()
		if err != nil {
			return fmt.Sprintf("transfers unreadable: %v", err), nil, false, nil
		}
		for _, t := range xs {
			if t.Token == op.TokenID && t.From == op.MCA {
				return fmt.Sprintf("the refund moved on from the account (%s to %s)", t.Amount, t.To), nil, true, nil
			}
		}
	}
	return "", amount, false, &refundPayout{tree: p.tree, sub: sub}
}

func (e *rheaEngine) notifyWithdraw(op *RheaOp) {
	kind := "Withdrawal"
	if op.Kind == db.RheaOpSweep {
		kind = "Sweep"
	}
	subject, severity := kind+" update", db.Data
	switch op.State {
	case db.RheaStateWithdrawn:
		subject, severity = "Withdrawn", db.Success
	case db.RheaStateWithdrawnFromAccount:
		subject, severity = "Withdrawn, partly from the account balance", db.WarningLevel
	case db.RheaStateSupplied:
		subject, severity = "Supplied", db.Success
	case db.RheaStatePartial:
		subject, severity = kind+" partly supplied", db.WarningLevel
	case db.RheaStateNotExecuted:
		subject, severity = kind+" not executed", db.WarningLevel
	case db.RheaStateExecFailed, db.RheaStateNonceConsumedUnattributed, intents.StatusFailed:
		subject, severity = kind+" needs attention", db.ErrorLevel
	case db.RheaStateStranded:
		subject, severity = kind+" refunded to the account", db.WarningLevel
	case intents.StatusRefunded:
		// The swap service's report of a refund is not proof that it
		// reached the account: only an attributed refund (STRANDED) is.
		subject, severity = kind+" refund reported, being checked", db.WarningLevel
	}
	e.notify(newRheaOpNote(op, subject, fmt.Sprintf("%s %s: %s", kind, op.ID,
		strings.ToLower(strings.ReplaceAll(op.State, "_", " "))), severity))
}
