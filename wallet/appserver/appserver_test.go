//go:build !live

package appserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/encode"
	pi "github.com/bisoncraft/caribou/util/politeia"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/core"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/mnemonic"
	"github.com/bisoncraft/caribou/wallet/txdb"
)

var (
	errTest        = fmt.Errorf("expected dummy error")
	tLogger        util.Logger
	tCtx           context.Context
	testAppVersion = "1.1.0-rc1+release.local"
)

type tCoin struct {
	id       []byte
	confs    uint32
	confsErr error
}

func (c *tCoin) ID() util.Bytes {
	return c.id
}

func (c *tCoin) String() string {
	return hex.EncodeToString(c.id)
}

func (c *tCoin) TxID() string {
	return hex.EncodeToString(c.id)
}

func (c *tCoin) Value() uint64 {
	return 0
}

func (c *tCoin) Confirmations(context.Context) (uint32, error) {
	return c.confs, c.confsErr
}

type TCore struct {
	clientCore // This is here so we don't have to implement core methods we're not testing
	tMasternodes
	receivers            *asset.AddressReceivers
	receiversErr         error
	receiversAsked       string
	rheaMarkets          *core.RheaMarketsView
	rheaRates            *core.RheaRates
	rheaAccount          *core.RheaAccountView
	rheaSupplyPreview    *core.RheaSupplyPreview
	rheaWithdrawPreview  *core.RheaWithdrawPreview
	rheaSweepPreview     *core.RheaSweepPreview
	rheaOps              []*core.RheaOp
	rheaDismissed        []string
	rheaOverridden       []string
	rheaErr              error
	rheaPreviewCalls     int
	rheaExecuteCalls     int
	rheaGrossCalls       int
	rheaExecutePass      string
	alerted              []uint32
	alertErr             error
	rheaExecuteRequest   string
	rheaAdmitErr         error
	rheaSettleCalls      int
	rheaSettleOp         *core.RheaOp
	rheaSettleErr        error
	rheaStoredOp         *core.RheaOp
	rheaLookupErr        error
	fiatRates            map[uint32]float64
	balanceErr           error
	loginErr             error
	logoutErr            error
	logoutCalls          int
	initErr              error
	isInited             bool
	acceptedTerms        string
	acceptedTermsErr     error
	setAcceptedTermsErr  error
	createWalletErr      error
	openWalletErr        error
	closeWalletErr       error
	rescanWalletErr      error
	sendErr              error
	sentDestTag          *uint32
	sendRequiresPW       bool
	sendRequiresPWErr    error
	autoLockMinutes      uint32
	setSendRequiresPWErr error
	verifyPasswordErr    error
	verifyPasswordDelay  time.Duration // stands in for the key derivation
	notHas               bool
	notRunning           bool
	notOpen              bool
	rateSourceErr        error
	estFee               uint64
	estFeeRate           uint64
	estFeeErr            error
	validAddr            bool
	walletDisabled       bool
	walletStatusErr      error
	notes                []*db.Notification
	notesErr             error
	resetAppPassErr      error
	bridgeErr            error
	bridgeCalls          int
	approveBridgeErr     error
	approveBridgeCalls   int
	approveBridgeAmt     uint64
	unapproveBridgeErr   error
	unapproveBridgeCalls int
	intentsExecuteErr    error
	intentsExecuteCalls  int
	intentsExecuteTarget uint64
	intentsPreviewCalls  int
	intentsSizedCalls    int
	intentsSizedTarget   uint64
	intentsSizedHint     uint64
}

func (c *TCore) Network() util.Network { return util.Mainnet }
func (c *TCore) ToggleRateSourceStatus(src string, disable bool) error {
	return c.rateSourceErr
}
func (c *TCore) FiatRateSources() map[string]bool {
	return nil
}
func (c *TCore) FiatRates() map[uint32]float64 {
	return c.fiatRates
}

func (c *TCore) InitializeClient(pw []byte, seed *string) (string, error) {
	var mnemonicSeed string
	if seed == nil {
		_, mnemonicSeed = mnemonic.New()
	}
	return mnemonicSeed, c.initErr
}
func (c *TCore) Login(pw []byte) error                                    { return c.loginErr }
func (c *TCore) IsInitialized() bool                                      { return c.isInited }
func (c *TCore) AssetBalance(assetID uint32) (*core.WalletBalance, error) { return nil, c.balanceErr }
func (c *TCore) WalletFeeState(assetID uint32) (*core.FeeState, error)    { return &core.FeeState{}, nil }
func (c *TCore) AlertWallet(assetID uint32) error {
	c.alerted = append(c.alerted, assetID)
	return c.alertErr
}
func (c *TCore) WalletState(assetID uint32) *core.WalletState {
	if c.notHas {
		return nil
	}
	return &core.WalletState{
		Symbol:  unbip(assetID),
		AssetID: assetID,
		Open:    !c.notOpen,
		Running: !c.notRunning,
	}
}
func (c *TCore) CreateWallet(appPW, walletPW []byte, form *core.WalletForm) error {
	return c.createWalletErr
}
func (c *TCore) RescanWallet(assetID uint32, force bool) error    { return c.rescanWalletErr }
func (c *TCore) OpenWallet(assetID uint32, pw []byte) error       { return c.openWalletErr }
func (c *TCore) CloseWallet(assetID uint32) error                 { return c.closeWalletErr }
func (c *TCore) ConnectWallet(assetID uint32) error               { return nil }
func (c *TCore) Wallets() []*core.WalletState                     { return nil }
func (c *TCore) WalletSettings(uint32) (map[string]string, error) { return nil, nil }
func (c *TCore) ReconfigureWallet(aPW, nPW []byte, form *core.WalletForm) error {
	return nil
}
func (c *TCore) ToggleWalletStatus(assetID uint32, disable bool) error {
	if c.walletStatusErr != nil {
		return c.walletStatusErr
	}
	c.walletDisabled = disable
	return c.walletStatusErr
}
func (c *TCore) ChangeAppPass(appPW, newAppPW []byte) error                         { return c.verifyPasswordErr }
func (c *TCore) ResetAppPass(newAppPW []byte, seed string) error                    { return c.resetAppPassErr }
func (c *TCore) SetWalletPassword(appPW []byte, assetID uint32, newPW []byte) error { return nil }
func (c *TCore) NewDepositAddress(assetID uint32) (string, error)                   { return "", nil }
func (c *TCore) AutoWalletConfig(assetID uint32, walletType string) (map[string]string, error) {
	return nil, nil
}
func (c *TCore) User() *core.User { return nil }
func (c *TCore) SupportedAssets() map[uint32]*core.SupportedAsset {
	return make(map[uint32]*core.SupportedAsset)
}
func (c *TCore) Send(pw []byte, assetID uint32, value uint64, address string, subtract bool, feeRate uint64, destTag *uint32) (asset.Coin, error) {
	c.sentDestTag = destTag
	return &tCoin{id: []byte{0xde, 0xc7, 0xed}}, c.sendErr
}
func (c *TCore) EstablishTrustline(pw []byte, assetID uint32) (string, error) {
	return "", nil
}
func (c *TCore) ValidateAddress(address string, assetID uint32) (bool, error) {
	return c.validAddr, nil
}
func (c *TCore) AddressReceivers(assetID uint32, address string) (*asset.AddressReceivers, error) {
	c.receiversAsked = address
	return c.receivers, c.receiversErr
}
func (c *TCore) EstimateSendTxFee(addr string, assetID uint32, value uint64, subtract, maxWithdraw bool) (*core.SendFeeEstimate, error) {
	if c.estFeeErr != nil {
		return nil, c.estFeeErr
	}
	return &core.SendFeeEstimate{Fee: c.estFee, FeeRate: c.estFeeRate, ValidAddress: true}, nil
}
func (c *TCore) NotificationFeed() *core.NoteFeed {
	return &core.NoteFeed{
		C: make(chan core.Notification, 1),
	}
}

func (c *TCore) AckNotes(ids []util.Bytes) {}

func (c *TCore) Logout() error { c.logoutCalls++; return c.logoutErr }

func (c *TCore) ExportSeed(pw []byte) (string, error) {
	if c.verifyPasswordErr != nil {
		return "", c.verifyPasswordErr
	}
	return "seed words here", nil
}
func (c *TCore) WalletLogFilePath(uint32) (string, error) {
	return "", nil
}
func (c *TCore) RecoverWallet(uint32, []byte, bool) error {
	return nil
}
func (c *TCore) WalletRestorationInfo(pw []byte, assetID uint32) ([]*asset.WalletRestoration, error) {
	return nil, c.verifyPasswordErr
}
func (c *TCore) WalletPeers(assetID uint32) ([]*asset.WalletPeer, error) {
	return nil, nil
}
func (c *TCore) AddWalletPeer(assetID uint32, address string) error {
	return nil
}
func (c *TCore) RemoveWalletPeer(assetID uint32, address string) error {
	return nil
}
func (c *TCore) Notifications(n int) (notes, pokes []*db.Notification, _ error) {
	return c.notes, []*db.Notification{}, c.notesErr
}
func (c *TCore) StakeStatus(assetID uint32) (*asset.TicketStakingStatus, error) {
	return nil, nil
}

func (c *TCore) SetVSP(assetID uint32, addr string) error {
	return nil
}

func (c *TCore) PurchaseTickets(assetID uint32, appPW []byte, n int) error {
	return nil
}

func (c *TCore) SetVotingPreferences(assetID uint32, choices, tSpendPolicy, treasuryPolicy map[string]string) error {
	return nil
}

func (c *TCore) ListVSPs(assetID uint32) ([]*asset.VotingServiceProvider, error) {
	return nil, nil
}

// masternode stubs
type tMasternodes struct {
	mns       []*asset.Masternode
	mnStatus  *asset.MasternodeStatus
	mnErr     error
	mnAssetID uint32
	mnHash    string
	// offers
	mnOffer  *asset.MasternodeOffer
	mnOffers []*asset.MasternodeOffer
	mnReview *asset.MasternodeRegReview
	mnSigned *asset.MasternodeRegSigned
	mnTxID   string
	mnArgs   []string
}

func (c *TCore) TicketPage(assetID uint32, scanStart int32, n, skipN int) ([]*asset.Ticket, error) {
	return nil, nil
}

func (c *TCore) Masternodes(ctx context.Context, assetID uint32) ([]*asset.Masternode, error) {
	c.mnAssetID = assetID
	return c.mns, c.mnErr
}

func (c *TCore) MasternodeStatus(ctx context.Context, assetID uint32, proTxHash string) (*asset.MasternodeStatus, error) {
	c.mnAssetID, c.mnHash = assetID, proTxHash
	return c.mnStatus, c.mnErr
}

func (c *TCore) CreateMasternodeOffer(ctx context.Context, assetID uint32, pw []byte, amount uint64) (*asset.MasternodeOffer, error) {
	c.mnAssetID = assetID
	c.mnArgs = []string{string(pw), fmt.Sprint(amount)}
	return c.mnOffer, c.mnErr
}

func (c *TCore) MasternodeOffers(ctx context.Context, assetID uint32) ([]*asset.MasternodeOffer, error) {
	c.mnAssetID = assetID
	return c.mnOffers, c.mnErr
}

func (c *TCore) CancelMasternodeOffer(ctx context.Context, assetID uint32, offerID string) error {
	c.mnAssetID, c.mnArgs = assetID, []string{offerID}
	return c.mnErr
}

func (c *TCore) ReviewMasternodeRegistration(ctx context.Context, assetID uint32, offerID, blob string) (*asset.MasternodeRegReview, error) {
	c.mnAssetID, c.mnArgs = assetID, []string{offerID, blob}
	return c.mnReview, c.mnErr
}

func (c *TCore) SignMasternodeRegistration(ctx context.Context, assetID uint32, pw []byte, offerID, blob, reviewID string) (*asset.MasternodeRegSigned, error) {
	c.mnAssetID, c.mnArgs = assetID, []string{string(pw), offerID, blob, reviewID}
	return c.mnSigned, c.mnErr
}

func (c *TCore) BroadcastMasternodeRegistration(ctx context.Context, assetID uint32, offerID, blob string) (string, error) {
	c.mnAssetID, c.mnArgs = assetID, []string{offerID, blob}
	return c.mnTxID, c.mnErr
}

func (c *TCore) TxHistory(assetID uint32, req *txdb.TxHistoryRequest) (*txdb.TxHistoryResponse, error) {
	return nil, nil
}

func (c *TCore) TxHistoryByTicker(ticker string, req *txdb.TxHistoryRequest) (*txdb.TxHistoryResponse, error) {
	return nil, nil
}

func (c *TCore) FundsMixingStats(assetID uint32) (*asset.FundsMixingStats, error) {
	return nil, nil
}

func (c *TCore) ConfigureFundsMixer(appPW []byte, assetID uint32, enabled bool) error {
	return nil
}

func (*TCore) SetLanguage(string) error              { return nil }
func (*TCore) Language() string                      { return "en-US" }
func (*TCore) SetCompanionToken(token string) error  { return nil }
func (*TCore) CompanionToken() (string, error)       { return "", nil }
func (*TCore) SetAPIToken(token string) error        { return nil }
func (*TCore) APIToken() (string, error)             { return "", nil }
func (c *TCore) SetSendRequiresPassword(bool) error  { return c.setSendRequiresPWErr }
func (c *TCore) SendRequiresPassword() (bool, error) { return c.sendRequiresPW, c.sendRequiresPWErr }
func (c *TCore) SetAutoLockMinutes(m uint32) error   { c.autoLockMinutes = m; return nil }
func (c *TCore) AutoLockMinutes() (uint32, error)    { return c.autoLockMinutes, nil }
func (c *TCore) SetAcceptedTermsVersion(v string) error {
	if c.setAcceptedTermsErr != nil {
		return c.setAcceptedTermsErr
	}
	c.acceptedTerms = v
	return nil
}
func (c *TCore) AcceptedTermsVersion() (string, error) { return c.acceptedTerms, c.acceptedTermsErr }
func (c *TCore) VerifyPassword(pw []byte) error {
	time.Sleep(c.verifyPasswordDelay)
	return c.verifyPasswordErr
}

func (c *TCore) Bridge(fromAssetID, toAssetID uint32, amt uint64, bridgeName string) (string, error) {
	c.bridgeCalls++
	return "txid", c.bridgeErr
}
func (c *TCore) ApproveBridgeContract(assetID uint32, bridgeName string, amt uint64) (string, error) {
	c.approveBridgeCalls++
	c.approveBridgeAmt = amt
	return "txid", c.approveBridgeErr
}
func (c *TCore) UnapproveBridgeContract(assetID uint32, bridgeName string) (string, error) {
	c.unapproveBridgeCalls++
	return "txid", c.unapproveBridgeErr
}
func (c *TCore) RheaMarkets(context.Context) (*core.RheaMarketsView, error) {
	return c.rheaMarkets, c.rheaErr
}

func (c *TCore) RheaRates(context.Context) (*core.RheaRates, error) {
	return c.rheaRates, c.rheaErr
}

func (c *TCore) RheaAccount(context.Context) (*core.RheaAccountView, error) {
	return c.rheaAccount, c.rheaErr
}

func (c *TCore) RheaOps() ([]*core.RheaOp, error) {
	return c.rheaOps, c.rheaErr
}

func (c *TCore) RheaPortfolio() (*core.RheaPortfolio, error) {
	return &core.RheaPortfolio{}, c.rheaErr
}

func (c *TCore) RheaDismissOp(_ context.Context, id string) (*core.RheaOp, error) {
	c.rheaDismissed = append(c.rheaDismissed, id)
	if c.rheaErr != nil {
		return nil, c.rheaErr
	}
	return &core.RheaOp{ID: id, Dismissal: &db.RheaDismissal{Note: "dismissed"}}, nil
}

func (c *TCore) RheaOverrideOp(_ context.Context, id, acknowledge string) (*core.RheaOp, error) {
	c.rheaOverridden = append(c.rheaOverridden, id+" "+acknowledge)
	if c.rheaErr != nil {
		return nil, c.rheaErr
	}
	return &core.RheaOp{ID: id, Override: &db.RheaOverride{Kind: db.RheaOverrideCreationGuard}}, nil
}

func (c *TCore) RheaSupplyPreview(context.Context, uint32, string, uint64) (*core.RheaSupplyPreview, error) {
	c.rheaPreviewCalls++
	if c.rheaSupplyPreview != nil {
		return c.rheaSupplyPreview, c.rheaErr
	}
	return &core.RheaSupplyPreview{MinDelivered: "1"}, c.rheaErr
}

func (c *TCore) RheaSupplyExecute(previewID string, password core.RheaPassword) (*core.RheaOp, error) {
	return c.rheaExec(previewID, password, "op")
}

// rheaExec is the lending execute of the test core: rheaAdmitErr is an
// answer given before the password is read, as core gives a refusal of an
// ended approval; rheaExecuteCalls counts the calls that got a password.
func (c *TCore) rheaExec(previewID string, password core.RheaPassword, id string) (*core.RheaOp, error) {
	c.rheaExecuteRequest = previewID
	if c.rheaAdmitErr != nil {
		return nil, c.rheaAdmitErr
	}
	pw, err := password()
	if err != nil {
		return nil, err
	}
	c.rheaExecuteCalls++
	c.rheaExecutePass = string(pw)
	return &core.RheaOp{ID: id}, c.rheaErr
}

func (c *TCore) RheaSettle(previewID string) (*core.RheaOp, error) {
	c.rheaSettleCalls++
	c.rheaExecuteRequest = previewID
	return c.rheaSettleOp, c.rheaSettleErr
}

func (c *TCore) RheaOpByPreview(previewID string) (*core.RheaOp, error) {
	return c.rheaStoredOp, c.rheaLookupErr
}

func (c *TCore) RheaWithdrawPreview(context.Context, string, uint32, string) (*core.RheaWithdrawPreview, error) {
	c.rheaPreviewCalls++
	if c.rheaWithdrawPreview != nil {
		return c.rheaWithdrawPreview, c.rheaErr
	}
	return &core.RheaWithdrawPreview{MinAtomsOut: 1}, c.rheaErr
}

func (c *TCore) RheaWithdrawExecute(previewID string, password core.RheaPassword) (*core.RheaOp, error) {
	return c.rheaExec(previewID, password, "wd")
}

func (c *TCore) RheaWithdrawGrossPreview(ctx context.Context, tokenID string, destAssetID uint32, amount string) (*core.RheaWithdrawPreview, error) {
	c.rheaGrossCalls++
	return c.RheaWithdrawPreview(ctx, tokenID, destAssetID, amount)
}

func (c *TCore) RheaWithdrawResult(id string) (*core.RheaWithdrawResult, error) {
	return &core.RheaWithdrawResult{OpID: id}, c.rheaErr
}

func (c *TCore) RheaSweepPreview(context.Context, string, *uint32, string) (*core.RheaSweepPreview, error) {
	c.rheaPreviewCalls++
	if c.rheaSweepPreview != nil {
		return c.rheaSweepPreview, c.rheaErr
	}
	return &core.RheaSweepPreview{}, c.rheaErr
}

func (c *TCore) RheaSweepExecute(previewID string, password core.RheaPassword) (*core.RheaOp, error) {
	return c.rheaExec(previewID, password, "sw")
}

func (c *TCore) IntentsExecute(pw []byte, originAssetID, destAssetID uint32, atoms uint64, slippageBps int, exactOutput bool, minAtomsOut, maxAtomsIn, targetMinAtomsOut uint64) (*core.IntentsSwap, error) {
	c.intentsExecuteCalls++
	c.intentsExecuteTarget = targetMinAtomsOut
	return &core.IntentsSwap{}, c.intentsExecuteErr
}
func (c *TCore) IntentsPreview(ctx context.Context, originAssetID, destAssetID uint32, atoms uint64, slippageBps int, exactOutput bool) (*core.IntentsPreview, error) {
	c.intentsPreviewCalls++
	return &core.IntentsPreview{}, nil
}
func (c *TCore) IntentsPreviewSized(ctx context.Context, originAssetID, destAssetID uint32, targetMinAtomsOut, hintAtomsIn uint64, slippageBps int) (*core.IntentsPreview, error) {
	c.intentsSizedCalls++
	c.intentsSizedTarget = targetMinAtomsOut
	c.intentsSizedHint = hintAtomsIn
	return &core.IntentsPreview{Sized: true}, nil
}

func (*TCore) TakeAction(assetID uint32, actionID string, actionB json.RawMessage) error { return nil }

func (*TCore) ProposalsAll(offset, rowsCount int, searchPhrase string, filterByVoteStatus ...int) ([]*pi.Proposal, int, error) {
	return nil, 0, nil
}

func (*TCore) Proposal(assetID uint32, token string) (*pi.Proposal, error) {
	return nil, nil
}

func (*TCore) ProposalsInProgress() ([]*pi.MiniProposal, error) {
	return nil, nil
}

func (*TCore) CastVote(assetID uint32, pw []byte, token, bit string) error {
	return nil
}

func (*TCore) PoliteiaDetails() (string, bool, int64) {
	return "", false, 0
}

type TWriter struct {
	b []byte
}

func (*TWriter) Header() http.Header {
	return http.Header{}
}

func (w *TWriter) Write(b []byte) (int, error) {
	w.b = b
	return len(b), nil
}

func (w *TWriter) WriteHeader(int) {}

type TReader struct {
	msg []byte
	err error
}

func (r *TReader) Read(p []byte) (n int, err error) {
	if r.err != nil {
		return 0, r.err
	}
	if len(r.msg) == 0 {
		return 0, io.EOF
	}
	copy(p, r.msg)
	if len(p) < len(r.msg) {
		r.msg = r.msg[:len(p)]
		return len(p), nil
	}
	l := len(r.msg)
	r.msg = nil
	return l, io.EOF
}

func (r *TReader) Close() error { return nil }

func newTServer(t *testing.T, start bool) (*AppServer, *TCore, func()) {
	t.Helper()
	c := &TCore{}
	var shutdown func()
	ctx, killCtx := context.WithCancel(tCtx)
	s, err := New(&Config{
		Core:       c,
		Addr:       "127.0.0.1:0",
		Logger:     tLogger,
		AppVersion: testAppVersion,
	})
	if err != nil {
		t.Fatalf("error creating server: %v", err)
	}

	if start {
		cm := util.NewConnectionMaster(s)
		err := cm.Connect(ctx)
		if err != nil {
			t.Fatalf("Error starting AppServer: %v", err)
		}
		shutdown = func() {
			killCtx()
			cm.Disconnect()
		}
	} else {
		shutdown = killCtx
	}
	return s, c, shutdown
}

func ensureResponse(t *testing.T, f func(w http.ResponseWriter, r *http.Request), want string, reader *TReader, writer *TWriter, body any, cookies map[string]string) {
	t.Helper()
	var err error
	reader.msg, err = json.Marshal(body)
	if err != nil {
		t.Fatalf("error marshalling request body: %v", err)
	}
	req, err := http.NewRequest("GET", "/", reader)
	if err != nil {
		t.Fatalf("error creating request: %v", err)
	}
	for name, value := range cookies {
		cookie := http.Cookie{
			Name:  name,
			Value: value,
		}
		req.AddCookie(&cookie)
	}
	f(writer, req)
	if len(writer.b) == 0 {
		t.Fatalf("no response")
	}
	// Drop the line feed.
	errMsg := string(writer.b[:len(writer.b)-1])
	if errMsg != want {
		t.Fatalf("wrong response. expected %s, got %s", want, errMsg)
	}
	writer.b = nil
}

func TestAPITokenAuth(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()

	const token = "f00dcafe"
	s.apiTokenHash = hashToken(token)

	newReq := func(remoteAddr, headerToken string) *http.Request {
		req, err := http.NewRequest("POST", "/api/balance", nil)
		if err != nil {
			t.Fatalf("error creating request: %v", err)
		}
		req.RemoteAddr = remoteAddr
		if headerToken != "" {
			req.Header.Set(apiTokenHeader, headerToken)
		}
		return req
	}

	tests := []struct {
		name       string
		remoteAddr string
		headerTok  string
		storedHash string
		want       bool
	}{
		{"valid token from loopback", "127.0.0.1:5555", token, s.apiTokenHash, true},
		{"valid token from loopback ipv6", "[::1]:5555", token, s.apiTokenHash, true},
		{"valid token from non-loopback", "10.0.0.5:5555", token, s.apiTokenHash, false},
		{"wrong token from loopback", "127.0.0.1:5555", "deadbeef", s.apiTokenHash, false},
		{"no header", "127.0.0.1:5555", "", s.apiTokenHash, false},
		{"no token configured", "127.0.0.1:5555", token, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s.apiTokenHash = tt.storedHash
			req := newReq(tt.remoteAddr, tt.headerTok)
			if got := s.apiTokenAuthorized(req); got != tt.want {
				t.Fatalf("apiTokenAuthorized = %v, want %v", got, tt.want)
			}
			// isAuthed must agree: a valid local token authorizes with no
			// cookie session present.
			if got := s.isAuthed(req); got != tt.want {
				t.Fatalf("isAuthed = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestAPITokenEndpoints exercises the generate/revoke handlers at the HTTP
// level and the full generate -> use -> revoke flow.
func TestAPITokenEndpoints(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()

	// call invokes a handler with the given remote address, optional
	// X-API-Token header, and JSON body, returning the response bytes.
	call := func(h http.HandlerFunc, remoteAddr, headerTok, body string) string {
		req, err := http.NewRequest("POST", "/", strings.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.RemoteAddr = remoteAddr
		if headerTok != "" {
			req.Header.Set(apiTokenHeader, headerTok)
		}
		w := new(TWriter)
		h(w, req)
		return string(w.b)
	}

	// Generation is rejected from a non-loopback peer and stores nothing.
	if resp := call(s.apiGenerateAPIToken, "10.0.0.5:5555", "", "{}"); !strings.Contains(resp, `"ok":false`) {
		t.Fatalf("non-loopback generation should be rejected, got %s", resp)
	}
	if s.apiTokenHash != "" {
		t.Fatalf("token hash must not be set after a rejected generation")
	}

	// Generation succeeds from loopback and returns a usable token whose
	// hash is what gets stored.
	var gen struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	resp := call(s.apiGenerateAPIToken, "127.0.0.1:5555", "", "{}")
	if err := json.Unmarshal([]byte(resp), &gen); err != nil {
		t.Fatalf("unmarshal generate response %q: %v", resp, err)
	}
	if !gen.OK || gen.Token == "" {
		t.Fatalf("expected ok response with a token, got %s", resp)
	}
	if s.apiTokenHash != hashToken(gen.Token) {
		t.Fatalf("stored hash does not match the generated token")
	}

	// The fresh token authorizes a request from loopback.
	useReq, _ := http.NewRequest("POST", "/", nil)
	useReq.RemoteAddr = "127.0.0.1:5555"
	useReq.Header.Set(apiTokenHeader, gen.Token)
	if !s.isAuthed(useReq) {
		t.Fatalf("freshly generated token should authorize")
	}

	// Logout does not revoke the API token: it survives deauth so in-flight
	// automation clients keep working until /revokeapitoken is called.
	s.deauth()
	if s.apiTokenHash == "" {
		t.Fatalf("API token hash must survive logout")
	}
	if !s.isAuthed(useReq) {
		t.Fatalf("API token should still authorize after logout")
	}

	// Revoke is rejected from a non-loopback peer and leaves the token intact.
	if resp := call(s.apiRevokeAPIToken, "10.0.0.5:5555", "", "{}"); !strings.Contains(resp, `"ok":false`) {
		t.Fatalf("non-loopback revoke should be rejected, got %s", resp)
	}
	if s.apiTokenHash == "" {
		t.Fatalf("token hash must survive a rejected revoke")
	}

	// Revoke succeeds from loopback and clears the token.
	if resp := call(s.apiRevokeAPIToken, "127.0.0.1:5555", "", "{}"); !strings.Contains(resp, `"ok":true`) {
		t.Fatalf("revoke should succeed, got %s", resp)
	}
	if s.apiTokenHash != "" {
		t.Fatalf("token hash should be cleared after revoke")
	}

	// The revoked token no longer authorizes.
	if s.isAuthed(useReq) {
		t.Fatalf("revoked token should not authorize")
	}
}

func TestMain(m *testing.M) {
	tLogger = util.StdOutLogger("TEST", util.LevelTrace)
	var shutdown func()
	tCtx, shutdown = context.WithCancel(context.Background())
	doIt := func() int {
		// Not counted as coverage, must test Archiver constructor explicitly.
		defer shutdown()
		return m.Run()
	}
	os.Exit(doIt())
}

func TestNew_siteError(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot get current directory: %v", err)
	}

	// Change to a directory with no UI bundle folder (e.g. "desktop") nearby.
	dir := t.TempDir()
	defer os.Chdir(cwd) // leave the temp dir before trying to delete it

	if err = os.Chdir(dir); err != nil {
		t.Fatalf("Cannot cd to %q", dir)
	}

	c := &TCore{}
	_, err = New(&Config{
		Core:    c,
		Addr:    "127.0.0.1:0",
		Logger:  tLogger,
		NoEmbed: true, // this tests locating on-disk files, not the embedded ones
	})
	if err == nil || !strings.HasPrefix(err.Error(), "no UI bundle found") {
		t.Errorf("Should have failed to start with no UI bundle folder.")
	}
}

func TestConnectStart(t *testing.T) {
	_, _, shutdown := newTServer(t, true)
	defer shutdown()
}

// TestShutdownBounded confirms that a handler wedged indefinitely (e.g. on a
// stuck chain RPC) cannot hang graceful shutdown forever: Shutdown is bounded
// by shutdownTimeout, after which the server is forced closed.
func TestShutdownBounded(t *testing.T) {
	origTimeout := shutdownTimeout
	shutdownTimeout = 200 * time.Millisecond
	defer func() { shutdownTimeout = origTimeout }()

	s, _, _ := newTServer(t, false)

	handlerStarted := make(chan struct{})
	s.mux.Get("/hang", func(w http.ResponseWriter, r *http.Request) {
		close(handlerStarted)
		<-r.Context().Done() // never returns on its own
	})

	cm := util.NewConnectionMaster(s)
	if err := cm.Connect(tCtx); err != nil {
		t.Fatalf("error starting AppServer: %v", err)
	}

	// Fire the wedged request and wait for the handler to actually be
	// in-flight before triggering shutdown.
	go func() {
		resp, err := http.Get(fmt.Sprintf("http://%s/hang", s.addr))
		if resp != nil {
			resp.Body.Close()
		}
		_ = err // the client just sees the connection close on forced shutdown
	}()
	select {
	case <-handlerStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("hanging handler never started")
	}

	start := time.Now()
	cm.Disconnect()
	elapsed := time.Since(start)
	if elapsed > 5*shutdownTimeout {
		t.Fatalf("shutdown took %v, want bounded by shutdownTimeout (%v)", elapsed, shutdownTimeout)
	}
}

func TestConnectBindError(t *testing.T) {
	s0, _, shutdown := newTServer(t, true)
	defer shutdown()

	tAddr := s0.addr
	s, err := New(&Config{
		Core: &TCore{},
		Addr: tAddr,
	})
	if err != nil {
		t.Fatalf("error creating server: %v", err)
	}

	cm := util.NewConnectionMaster(s)
	err = cm.Connect(tCtx)
	if err == nil {
		shutdown() // shutdown both servers with shared context
		cm.Disconnect()
		t.Fatalf("should have failed to bind")
	}
}

func TestAPILogin(t *testing.T) {
	writer := new(TWriter)
	var body any
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	ensure := func(want string) {
		t.Helper()
		ensureResponse(t, s.apiLogin, want, reader, writer, body, nil)
	}

	goodBody := &loginForm{
		Pass: encode.PassBytes("def"),
	}
	body = goodBody
	ensure(`{"ok":true,"notes":null,"pokes":[]}`)

	tCore.notes = []*db.Notification{{
		TopicID: core.TopicWalletUnlockError,
	}}
	ensure(`{"ok":true,"notes":[{"type":"","topic":"WalletUnlockError","subject":"","details":"","severity":0,"stamp":0,"acked":false,"id":""}],"pokes":[]}`)

	tCore.notes = nil
	tCore.notesErr = errors.New("")
	ensure(`{"ok":true,"notes":null,"pokes":[]}`)

	// Login error
	tCore.loginErr = errTest
	ensure(fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest))
	tCore.loginErr = nil
}

func TestSend(t *testing.T) {
	writer := new(TWriter)
	var body any
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	isOK := func() bool {
		reader.msg, _ = json.Marshal(body)
		req, err := http.NewRequest("GET", "/", reader)
		if err != nil {
			t.Fatalf("error creating request: %v", err)
		}
		s.apiSend(writer, req)
		if len(writer.b) == 0 {
			t.Fatalf("no response")
		}
		resp := &standardResponse{}
		err = json.Unmarshal(writer.b, resp)
		if err != nil {
			t.Fatalf("json unmarshal error: %v", err)
		}
		return resp.OK
	}

	body = &sendForm{
		Pass: encode.PassBytes("dummyAppPass"),
	}

	// initial success
	if !isOK() {
		t.Fatalf("not ok: %s", string(writer.b))
	}
	if tCore.sentDestTag != nil {
		t.Fatalf("sentDestTag = %v, want nil for a form with no destTag", tCore.sentDestTag)
	}

	// destTag round-trips through the JSON form to Core.Send. Pointer, not a
	// bare uint32, because 0 is a valid tag distinct from "no tag" — this
	// also exercises that a supplied 0 is not mistaken for absent.
	tag := uint32(0)
	body = &sendForm{
		Pass:    encode.PassBytes("dummyAppPass"),
		DestTag: &tag,
	}
	if !isOK() {
		t.Fatalf("not ok: %s", string(writer.b))
	}
	if tCore.sentDestTag == nil || *tCore.sentDestTag != 0 {
		t.Fatalf("sentDestTag = %v, want a pointer to 0", tCore.sentDestTag)
	}

	tag = 987654321
	body = &sendForm{
		Pass:    encode.PassBytes("dummyAppPass"),
		DestTag: &tag,
	}
	if !isOK() {
		t.Fatalf("not ok: %s", string(writer.b))
	}
	if tCore.sentDestTag == nil || *tCore.sentDestTag != tag {
		t.Fatalf("sentDestTag = %v, want %d", tCore.sentDestTag, tag)
	}
	body = &sendForm{Pass: encode.PassBytes("dummyAppPass")}

	// no wallet
	tCore.notHas = true
	if isOK() {
		t.Fatalf("no error for missing wallet")
	}
	tCore.notHas = false

	// Send/Withdraw error
	tCore.sendErr = errTest
	if isOK() {
		t.Fatalf("no error for Send/Withdraw error")
	}
	tCore.sendErr = nil

	// re-success
	if !isOK() {
		t.Fatalf("not ok afterwards: %s", string(writer.b))
	}

	// send-requires-password enabled, but no password supplied -> rejected.
	tCore.sendRequiresPW = true
	body = &sendForm{Pass: nil}
	if isOK() {
		t.Fatalf("no error when password required but none supplied")
	}

	// send-requires-password enabled, explicit password supplied -> ok.
	body = &sendForm{Pass: encode.PassBytes("dummyAppPass")}
	if !isOK() {
		t.Fatalf("not ok with explicit pass when password required: %s", string(writer.b))
	}

	// An error reading the setting is surfaced.
	tCore.sendRequiresPWErr = errTest
	if isOK() {
		t.Fatalf("no error for SendRequiresPassword error")
	}
	tCore.sendRequiresPWErr = nil
	tCore.sendRequiresPW = false
}

// TestDeferredPassClearClosure guards the fix in apiBridge,
// apiApproveBridgeContract and apiUnapproveBridgeContract: a bare
// "defer form.Pass.Clear()" captures encode.PassBytes.Clear's value receiver
// at the defer statement, which runs before readPost populates form.Pass, so
// it clears a copy of the pre-populate (nil) slice and leaves the real
// password unzeroed. Deferring a closure instead reads form.Pass at return
// time and clears the right backing array.
func TestDeferredPassClearClosure(t *testing.T) {
	form := &struct {
		Pass encode.PassBytes
	}{}
	func() {
		defer func() { form.Pass.Clear() }()
		form.Pass = encode.PassBytes("hunter2") // stands in for readPost
	}()
	for i, b := range form.Pass {
		if b != 0 {
			t.Fatalf("password byte %d not cleared: %q", i, form.Pass)
		}
	}
}

// TestAPIBridgeRequiresPassword confirms that '/bridge', '/approvebridgecontract',
// '/unapprovebridgecontract' and '/intents/execute' honor the
// send-requires-password setting the same way '/send' does: with the setting
// enabled and no password supplied, the request is rejected before the
// underlying Core method is ever called.
func TestAPIBridgeRequiresPassword(t *testing.T) {
	writer := new(TWriter)
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	isOK := func(f func(w http.ResponseWriter, r *http.Request), body any) bool {
		t.Helper()
		reader.msg, _ = json.Marshal(body)
		req, err := http.NewRequest("GET", "/", reader)
		if err != nil {
			t.Fatalf("error creating request: %v", err)
		}
		f(writer, req)
		if len(writer.b) == 0 {
			t.Fatalf("no response")
		}
		resp := &standardResponse{}
		if err := json.Unmarshal(writer.b, resp); err != nil {
			t.Fatalf("json unmarshal error: %v", err)
		}
		return resp.OK
	}

	tCore.sendRequiresPW = true

	// /bridge
	bridgeBody := &struct {
		FromAssetID uint32           `json:"fromAssetID"`
		ToAssetID   uint32           `json:"toAssetID"`
		Amount      uint64           `json:"amount"`
		BridgeName  string           `json:"bridgeName"`
		Pass        encode.PassBytes `json:"pass"`
	}{Amount: 1}
	if isOK(s.apiBridge, bridgeBody) {
		t.Fatalf("no error for /bridge when password required but none supplied")
	}
	if tCore.bridgeCalls != 0 {
		t.Fatalf("Core.Bridge called despite missing required password")
	}
	bridgeBody.Pass = encode.PassBytes("dummyAppPass")
	if !isOK(s.apiBridge, bridgeBody) {
		t.Fatalf("not ok for /bridge with explicit pass: %s", string(writer.b))
	}
	if tCore.bridgeCalls != 1 {
		t.Fatalf("Core.Bridge call count = %d, want 1", tCore.bridgeCalls)
	}

	// /approvebridgecontract
	approveBody := &struct {
		AssetID    uint32           `json:"assetID"`
		BridgeName string           `json:"bridgeName"`
		Amount     uint64           `json:"amount"`
		Pass       encode.PassBytes `json:"pass"`
	}{Amount: 5}
	if isOK(s.apiApproveBridgeContract, approveBody) {
		t.Fatalf("no error for /approvebridgecontract when password required but none supplied")
	}
	if tCore.approveBridgeCalls != 0 {
		t.Fatalf("Core.ApproveBridgeContract called despite missing required password")
	}
	approveBody.Pass = encode.PassBytes("dummyAppPass")
	if !isOK(s.apiApproveBridgeContract, approveBody) {
		t.Fatalf("not ok for /approvebridgecontract with explicit pass: %s", string(writer.b))
	}
	if tCore.approveBridgeCalls != 1 {
		t.Fatalf("Core.ApproveBridgeContract call count = %d, want 1", tCore.approveBridgeCalls)
	}
	if tCore.approveBridgeAmt != approveBody.Amount {
		t.Fatalf("Core.ApproveBridgeContract amount = %d, want %d", tCore.approveBridgeAmt, approveBody.Amount)
	}

	// /unapprovebridgecontract
	unapproveBody := &struct {
		AssetID    uint32           `json:"assetID"`
		BridgeName string           `json:"bridgeName"`
		Pass       encode.PassBytes `json:"pass"`
	}{}
	if isOK(s.apiUnapproveBridgeContract, unapproveBody) {
		t.Fatalf("no error for /unapprovebridgecontract when password required but none supplied")
	}
	if tCore.unapproveBridgeCalls != 0 {
		t.Fatalf("Core.UnapproveBridgeContract called despite missing required password")
	}
	unapproveBody.Pass = encode.PassBytes("dummyAppPass")
	if !isOK(s.apiUnapproveBridgeContract, unapproveBody) {
		t.Fatalf("not ok for /unapprovebridgecontract with explicit pass: %s", string(writer.b))
	}
	if tCore.unapproveBridgeCalls != 1 {
		t.Fatalf("Core.UnapproveBridgeContract call count = %d, want 1", tCore.unapproveBridgeCalls)
	}

	// A wrong password is rejected too, not just an empty one.
	tCore.verifyPasswordErr = errTest
	bridgeBody.Pass = encode.PassBytes("wrongPass")
	if isOK(s.apiBridge, bridgeBody) {
		t.Fatalf("no error for /bridge with an incorrect password")
	}
	if tCore.bridgeCalls != 1 {
		t.Fatalf("Core.Bridge called with an incorrect password")
	}
	tCore.verifyPasswordErr = nil

	// /intents/execute
	origin, dest := uint32(0), uint32(2)
	intentsBody := &struct {
		OriginAssetID *uint32          `json:"originAssetID"`
		DestAssetID   *uint32          `json:"destAssetID"`
		Value         uint64           `json:"value"`
		SlippageBps   int              `json:"slippageBps"`
		ExactOutput   bool             `json:"exactOutput"`
		MinAtomsOut   uint64           `json:"minAtomsOut"`
		MaxAtomsIn    uint64           `json:"maxAtomsIn"`
		Pass          encode.PassBytes `json:"pass"`
	}{OriginAssetID: &origin, DestAssetID: &dest, MinAtomsOut: 1}
	if isOK(s.apiIntentsExecute, intentsBody) {
		t.Fatalf("no error for /intents/execute when password required but none supplied")
	}
	if tCore.intentsExecuteCalls != 0 {
		t.Fatalf("Core.IntentsExecute called despite missing required password")
	}
	intentsBody.Pass = encode.PassBytes("dummyAppPass")
	if !isOK(s.apiIntentsExecute, intentsBody) {
		t.Fatalf("not ok for /intents/execute with explicit pass: %s", string(writer.b))
	}
	if tCore.intentsExecuteCalls != 1 {
		t.Fatalf("Core.IntentsExecute call count = %d, want 1", tCore.intentsExecuteCalls)
	}

	// A sized purchase's target reaches core.
	intentsTarget := &struct {
		OriginAssetID     *uint32          `json:"originAssetID"`
		DestAssetID       *uint32          `json:"destAssetID"`
		Value             uint64           `json:"value"`
		MinAtomsOut       uint64           `json:"minAtomsOut"`
		TargetMinAtomsOut uint64           `json:"targetMinAtomsOut"`
		Pass              encode.PassBytes `json:"pass"`
	}{OriginAssetID: &origin, DestAssetID: &dest, Value: 5, MinAtomsOut: 9, TargetMinAtomsOut: 10, Pass: encode.PassBytes("dummyAppPass")}
	if !isOK(s.apiIntentsExecute, intentsTarget) {
		t.Fatalf("not ok for a sized /intents/execute: %s", string(writer.b))
	}
	if tCore.intentsExecuteTarget != 10 {
		t.Fatalf("Core.IntentsExecute target = %d, want 10", tCore.intentsExecuteTarget)
	}

	tCore.sendRequiresPW = false
}

// TestAPIIntentsPreviewSized checks that '/intents/preview' routes a
// request with a target minimum output to the sized preview, refuses one
// that also carries a value or exactOutput, and leaves a plain request on
// the regular preview.
func TestAPIIntentsPreviewSized(t *testing.T) {
	writer := new(TWriter)
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	post := func(body any) bool {
		t.Helper()
		writer.b = nil
		reader.msg, _ = json.Marshal(body)
		req, err := http.NewRequest("POST", "/", reader)
		if err != nil {
			t.Fatalf("error creating request: %v", err)
		}
		s.apiIntentsPreview(writer, req)
		resp := &standardResponse{}
		if err := json.Unmarshal(writer.b, resp); err != nil {
			t.Fatalf("json unmarshal error: %v", err)
		}
		return resp.OK
	}
	type previewForm struct {
		OriginAssetID     *uint32 `json:"originAssetID"`
		DestAssetID       *uint32 `json:"destAssetID"`
		Value             uint64  `json:"value,omitempty"`
		ExactOutput       bool    `json:"exactOutput,omitempty"`
		TargetMinAtomsOut uint64  `json:"targetMinAtomsOut,omitempty"`
		HintAtomsIn       uint64  `json:"hintAtomsIn,omitempty"`
	}
	origin, dest := uint32(60), uint32(60001)

	if !post(&previewForm{OriginAssetID: &origin, DestAssetID: &dest, Value: 7}) {
		t.Fatalf("plain preview not ok: %s", string(writer.b))
	}
	if tCore.intentsPreviewCalls != 1 || tCore.intentsSizedCalls != 0 {
		t.Fatalf("plain preview calls: regular %d, sized %d", tCore.intentsPreviewCalls, tCore.intentsSizedCalls)
	}

	if !post(&previewForm{OriginAssetID: &origin, DestAssetID: &dest, TargetMinAtomsOut: 29361}) {
		t.Fatalf("sized preview not ok: %s", string(writer.b))
	}
	if tCore.intentsSizedCalls != 1 || tCore.intentsSizedTarget != 29361 || tCore.intentsPreviewCalls != 1 {
		t.Fatalf("sized preview calls: regular %d, sized %d (target %d)", tCore.intentsPreviewCalls, tCore.intentsSizedCalls, tCore.intentsSizedTarget)
	}

	if !post(&previewForm{OriginAssetID: &origin, DestAssetID: &dest, TargetMinAtomsOut: 29361, HintAtomsIn: 36_000_000}) {
		t.Fatalf("hinted sized preview not ok: %s", string(writer.b))
	}
	if tCore.intentsSizedCalls != 2 || tCore.intentsSizedHint != 36_000_000 {
		t.Fatalf("hinted sized preview: calls %d, hint %d", tCore.intentsSizedCalls, tCore.intentsSizedHint)
	}
	if post(&previewForm{OriginAssetID: &origin, DestAssetID: &dest, Value: 7, HintAtomsIn: 36_000_000}) {
		t.Fatal("a hint without a target was accepted")
	}

	if post(&previewForm{OriginAssetID: &origin, DestAssetID: &dest, Value: 7, TargetMinAtomsOut: 29361}) {
		t.Fatal("a target with a value was accepted")
	}
	if post(&previewForm{OriginAssetID: &origin, DestAssetID: &dest, ExactOutput: true, TargetMinAtomsOut: 29361}) {
		t.Fatal("a target with exactOutput was accepted")
	}
	if tCore.intentsSizedCalls != 2 || tCore.intentsPreviewCalls != 1 {
		t.Fatalf("refused requests reached core: regular %d, sized %d", tCore.intentsPreviewCalls, tCore.intentsSizedCalls)
	}
}

func TestAPISetSendRequirePassword(t *testing.T) {
	writer := new(TWriter)
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	body := &struct {
		Require bool `json:"require"`
	}{Require: true}

	// success
	ensureResponse(t, s.apiSetSendRequirePassword, `{"ok":true}`, reader, writer, body, nil)

	// core error is surfaced
	tCore.setSendRequiresPWErr = errTest
	ensureResponse(t, s.apiSetSendRequirePassword,
		fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest), reader, writer, body, nil)
	tCore.setSendRequiresPWErr = nil
}

func TestAPIInit(t *testing.T) {
	writer := new(TWriter)
	var body any
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	ensure := func(f func(http.ResponseWriter, *http.Request), want string) {
		t.Helper()
		ensureResponse(t, f, want, reader, writer, body, nil)
	}

	body = struct{}{}

	// Success but uninitialized
	ensure(s.apiIsInitialized, `{"ok":true,"initialized":false}`)

	// Now initialized
	tCore.isInited = true
	ensure(s.apiIsInitialized, `{"ok":true,"initialized":true}`)

	// Initialization is refused until the current terms are accepted, and the
	// core is never asked to initialize in that case.
	tCore.initErr = errTest
	ensure(s.apiInit, fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTermsNotAccepted))
	tCore.acceptedTerms = "an-older-version"
	ensure(s.apiInit, fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTermsNotAccepted))

	// Initialization error
	tCore.acceptedTerms = termsVersion
	ensure(s.apiInit, fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest))
	tCore.initErr = nil
}

func TestAPIAcceptTerms(t *testing.T) {
	writer := new(TWriter)
	var body any
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	ensure := func(want string) {
		t.Helper()
		ensureResponse(t, s.apiAcceptTerms, want, reader, writer, body, nil)
	}

	// A stale client cannot record acceptance of text it was not shown.
	body = map[string]string{"version": "an-older-version"}
	ensure(`{"ok":false,"msg":"terms version \"an-older-version\" is not the current version"}`)
	if tCore.acceptedTerms != "" {
		t.Fatalf("accepted a stale terms version: %q", tCore.acceptedTerms)
	}

	// A storage failure is surfaced and nothing is recorded.
	body = map[string]string{"version": termsVersion}
	tCore.setAcceptedTermsErr = errTest
	ensure(fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest))
	tCore.setAcceptedTermsErr = nil

	// Before the wallet exists there is no login to check.
	ensure(`{"ok":true}`)
	if tCore.acceptedTerms != termsVersion {
		t.Fatalf("acceptance not recorded, got %q", tCore.acceptedTerms)
	}

	// Once initialized, an unauthenticated caller cannot record acceptance.
	tCore.acceptedTerms = ""
	tCore.isInited = true
	ensure("not authorized - login first")
	if tCore.acceptedTerms != "" {
		t.Fatalf("unauthenticated caller recorded acceptance: %q", tCore.acceptedTerms)
	}
}

func TestAPIUserTermsAccepted(t *testing.T) {
	tests := []struct {
		name     string
		accepted string
		readErr  error
		want     bool
	}{
		{name: "nothing accepted", accepted: "", want: false},
		{name: "older version", accepted: "an-older-version", want: false},
		{name: "current version", accepted: termsVersion, want: true},
		// A read failure must not be reported as acceptance.
		{name: "read error", accepted: termsVersion, readErr: errTest, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A fresh server per case: a positive answer is cached for the
			// life of a server.
			s, tCore, shutdown := newTServer(t, false)
			defer shutdown()
			tCore.acceptedTerms = tt.accepted
			tCore.acceptedTermsErr = tt.readErr
			w := new(TWriter)
			req, err := http.NewRequest("GET", "/", nil)
			if err != nil {
				t.Fatalf("error creating request: %v", err)
			}
			s.apiUser(w, req)

			var resp struct {
				TermsVersion  string `json:"termsVersion"`
				TermsAccepted bool   `json:"termsAccepted"`
			}
			if err := json.Unmarshal(w.b, &resp); err != nil {
				t.Fatalf("error decoding response: %v", err)
			}
			if resp.TermsVersion != termsVersion {
				t.Fatalf("termsVersion = %q, wanted %q", resp.TermsVersion, termsVersion)
			}
			if resp.TermsAccepted != tt.want {
				t.Fatalf("termsAccepted = %t, wanted %t", resp.TermsAccepted, tt.want)
			}
		})
	}
}

// TestAPIUserAppVersion checks that /api/user reports the server's
// user-facing version, which the mobile Settings screen displays.
func TestAPIUserAppVersion(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()
	s.appVersion = "1.2.3-pre"
	w := new(TWriter)
	req, err := http.NewRequest("GET", "/", nil)
	if err != nil {
		t.Fatalf("error creating request: %v", err)
	}
	s.apiUser(w, req)

	var resp struct {
		AppVersion string `json:"appVersion"`
	}
	if err := json.Unmarshal(w.b, &resp); err != nil {
		t.Fatalf("error decoding response: %v", err)
	}
	if resp.AppVersion != s.appVersion {
		t.Fatalf("appVersion = %q, wanted %q", resp.AppVersion, s.appVersion)
	}
}

// TestTermsGateRouting sends requests through the real mux to confirm the
// gate is wired onto the authenticated routes while logout stays reachable.
func TestTermsGateRouting(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	const authToken = "00112233445566778899aabbccddeeff"
	s.authMtx.Lock()
	s.authTokens[authToken] = true
	s.authMtx.Unlock()

	post := func(path string, authed bool) int {
		t.Helper()
		// A loopback Host, which hostMiddleware allows. httptest's default,
		// example.com, would be refused.
		req := httptest.NewRequest("POST", "http://127.0.0.1"+path, nil)
		if authed {
			req.AddCookie(&http.Cookie{Name: authCK, Value: authToken})
		}
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec.Code
	}

	// Not accepted: authenticated APIs are locked, logout is not.
	if code := post("/api/send", true); code != http.StatusForbidden {
		t.Fatalf("/api/send before acceptance: code = %d, wanted 403", code)
	}
	// The terms check never replaces the login check.
	if code := post("/api/send", false); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/send: code = %d, wanted 401", code)
	}
	// The receivers of an address are behind both checks as well.
	if code := post("/api/addressreceivers", false); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/addressreceivers: code = %d, wanted 401", code)
	}
	if code := post("/api/addressreceivers", true); code != http.StatusForbidden {
		t.Fatalf("/api/addressreceivers before acceptance: code = %d, wanted 403", code)
	}

	tCore.acceptedTerms = termsVersion
	if code := post("/api/send", true); code == http.StatusForbidden || code == http.StatusUnauthorized {
		t.Fatalf("/api/send after acceptance: code = %d, wanted the handler to run", code)
	}

	// Logout last, as it ends the session. It is reachable without acceptance.
	tCore.acceptedTerms = ""
	if code := post("/api/logout", true); code == http.StatusForbidden || code == http.StatusUnauthorized {
		t.Fatalf("/api/logout before acceptance: code = %d, wanted the handler to run", code)
	}
}

func TestRejectUnaccepted(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	called := false
	h := s.rejectUnaccepted(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	serve := func() int {
		t.Helper()
		called = false
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/send", nil)
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// A version bump locks out authenticated handlers until accepted.
	for _, accepted := range []string{"", "an-older-version"} {
		tCore.acceptedTerms = accepted
		if code := serve(); code != http.StatusForbidden || called {
			t.Fatalf("accepted %q: code = %d, called = %t, wanted 403 and not called", accepted, code, called)
		}
	}

	// A read failure does not open the gate.
	tCore.acceptedTerms = termsVersion
	tCore.acceptedTermsErr = errTest
	if code := serve(); code != http.StatusInternalServerError || called {
		t.Fatalf("read error: code = %d, called = %t, wanted 500 and not called", code, called)
	}
	tCore.acceptedTermsErr = nil

	if code := serve(); code != http.StatusOK || !called {
		t.Fatalf("accepted: code = %d, called = %t, wanted 200 and called", code, called)
	}
}

func TestAPITerms(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()

	w := new(TWriter)
	req, err := http.NewRequest("GET", "/", nil)
	if err != nil {
		t.Fatalf("error creating request: %v", err)
	}
	s.apiTerms(w, req)

	var resp struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Terms   string `json:"terms"`
		Privacy string `json:"privacy"`
	}
	if err := json.Unmarshal(w.b, &resp); err != nil {
		t.Fatalf("error decoding response: %v", err)
	}
	if !resp.OK || resp.Version != termsVersion {
		t.Fatalf("unexpected response: ok=%t version=%q", resp.OK, resp.Version)
	}
	if !strings.Contains(resp.Terms, "Terms of Use") || !strings.Contains(resp.Privacy, "Privacy Policy") {
		t.Fatal("response is missing the embedded terms or privacy text")
	}
}

// TODO: TestAPIGetDEXInfo

func TestAPINewWallet(t *testing.T) {
	writer := new(TWriter)
	var body any
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	ensure := func(want string) {
		ensureResponse(t, s.apiNewWallet, want, reader, writer, body, nil)
	}

	body = &newWalletForm{
		Pass:  encode.PassBytes("abc"),
		AppPW: encode.PassBytes("dummyAppPass"),
	}
	tCore.notHas = true
	ensure(`{"ok":true}`)

	tCore.notHas = false
	ensure(`{"ok":false,"msg":"already have a wallet for btc"}`)
	tCore.notHas = true

	tCore.createWalletErr = errTest
	ensure(fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest))
	tCore.createWalletErr = nil

	tCore.notHas = false
}

func TestAPILogout(t *testing.T) {
	writer := new(TWriter)
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	ensure := func(want string) {
		ensureResponse(t, s.apiLogout, want, reader, writer, nil, nil)
	}
	ensure(`{"ok":true}`)

	// Logout error
	tCore.logoutErr = errTest
	ensure(fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest))
	tCore.logoutErr = nil
}

func TestApiGetBalance(t *testing.T) {
	writer := new(TWriter)
	reader := new(TReader)
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	ensure := func(want string) {
		ensureResponse(t, s.apiGetBalance, want, reader, writer, struct{}{}, nil)
	}
	ensure(`{"ok":true,"balance":null}`)

	// Logout error
	tCore.balanceErr = errTest
	ensure(fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest))
	tCore.balanceErr = nil
}

// TestAPIBridgeNeedsPasswordByDefault checks the bridge and approval routes
// with send-requires-password off (the default). Like '/send', they still need
// the app password: the session's cached one, or an explicit one. A caller with
// neither, such as an API token caller, is refused before core is reached.
func TestAPIBridgeNeedsPasswordByDefault(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()
	tCore.sendRequiresPW = false

	authToken, err := s.authorize()
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	pwKey, err := s.cacheAppPassword(encode.PassBytes("apppass"), authToken)
	if err != nil {
		t.Fatalf("cacheAppPassword: %v", err)
	}

	routes := []struct {
		name  string
		h     http.HandlerFunc
		calls func() int
	}{
		{"bridge", s.apiBridge, func() int { return tCore.bridgeCalls }},
		{"approvebridgecontract", s.apiApproveBridgeContract, func() int { return tCore.approveBridgeCalls }},
		{"unapprovebridgecontract", s.apiUnapproveBridgeContract, func() int { return tCore.unapproveBridgeCalls }},
	}
	for _, rt := range routes {
		post := func(body string, session bool) bool {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			if session {
				req.AddCookie(&http.Cookie{Name: authCK, Value: authToken})
				req.AddCookie(&http.Cookie{Name: pwKeyCK, Value: hex.EncodeToString(pwKey)})
			}
			rec := httptest.NewRecorder()
			rt.h(rec, req)
			resp := &standardResponse{}
			if err := json.Unmarshal(rec.Body.Bytes(), resp); err != nil {
				t.Fatalf("%s: decode response: %v (%s)", rt.name, err, rec.Body.String())
			}
			return resp.OK
		}

		// No password and no session: refused.
		before := rt.calls()
		if post(`{"amount":1}`, false) {
			t.Fatalf("%s: ok with no password and no session", rt.name)
		}
		if rt.calls() != before {
			t.Fatalf("%s: core called with no password and no session", rt.name)
		}

		// A wrong explicit password: refused.
		tCore.verifyPasswordErr = errTest
		if post(`{"amount":1,"pass":"wrong"}`, false) {
			t.Fatalf("%s: ok with a wrong password", rt.name)
		}
		tCore.verifyPasswordErr = nil
		if rt.calls() != before {
			t.Fatalf("%s: core called with a wrong password", rt.name)
		}

		// The session's cached password, or an explicit one: allowed.
		if !post(`{"amount":1}`, true) {
			t.Fatalf("%s: refused with the session's cached password", rt.name)
		}
		if !post(`{"amount":1,"pass":"apppass"}`, false) {
			t.Fatalf("%s: refused with an explicit password", rt.name)
		}
		if got := rt.calls() - before; got != 2 {
			t.Fatalf("%s: core called %d times, want 2", rt.name, got)
		}
	}
}

func TestPasswordCache(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	password := encode.PassBytes("def")
	authToken1, err := s.authorize()
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	authToken2, err := s.authorize()
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}

	key1, err := s.cacheAppPassword(password, authToken1)
	if err != nil {
		t.Fatalf("error caching password: %v", err)
	}

	key2, err := s.cacheAppPassword(password, authToken2)
	if err != nil {
		t.Fatalf("error caching password: %v", err)
	}

	retrievedPW, err := s.getCachedPassword(key1, authToken1)
	if err != nil {
		t.Fatalf("error getting password: %v", err)
	}
	if !bytes.Equal(password, retrievedPW) {
		t.Fatalf("retrieved PW not same: %v - %v", password, retrievedPW)
	}

	retrievedPW, err = s.getCachedPassword(key2, authToken2)
	if err != nil {
		t.Fatalf("error getting password: %v", err)
	}
	if !bytes.Equal(password, retrievedPW) {
		t.Fatalf("retrieved PW not same: %v - %v", password, retrievedPW)
	}

	// An unknown auth token must not be echoed into the error: it is a live
	// session credential and this error can reach the HTTP response and the
	// exportable app log.
	const unknownToken = "unknown-auth-token"
	_, err = s.getCachedPassword(key1, unknownToken)
	if !errors.Is(err, errNoCachedPW) {
		t.Fatalf("wrong error for unknown auth token: %v, want errNoCachedPW", err)
	}
	if strings.Contains(err.Error(), unknownToken) {
		t.Fatalf("auth token leaked into error: %v", err)
	}

	// test new wallet request first without the cookies populated, then with
	writer := new(TWriter)
	reader := new(TReader)
	body := &newWalletForm{
		Pass: encode.PassBytes(""),
	}
	want := `{"ok":false,"msg":"app pass cannot be empty"}`
	tCore.notHas = true
	ensureResponse(t, s.apiNewWallet, want, reader, writer, body, nil)

	want = `{"ok":true}`
	ensureResponse(t, s.apiNewWallet, want, reader, writer, body, map[string]string{
		authCK:  authToken1,
		pwKeyCK: hex.EncodeToString(key1),
	})

	s.apiLogout(writer, nil)

	if len(s.cachedPasswords) != 0 {
		t.Fatal("logout should clear all cached passwords")
	}
}

func TestAPI_ToggleRatesource(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	writer := new(TWriter)
	reader := new(TReader)

	type rateSourceForm struct {
		Disable bool             `json:"disable"`
		Source  string           `json:"source"`
		Pass    encode.PassBytes `json:"pass"`
	}

	// Test enabling fiat rate sources.
	enableTests := []struct {
		name, source, want string
		wantErr            error
	}{{
		name:    "Invalid rate source",
		source:  "binance",
		wantErr: errors.New("cannot enable unknown fiat rate source"),
		want:    `{"ok":false,"msg":"cannot enable unknown fiat rate source"}`,
	}, {
		name:   "ok valid source",
		source: "dcrdata",
		want:   `{"ok":true}`,
	}, {
		name:   "ok already initialized",
		source: "dcrdata",
		want:   `{"ok":true}`,
	}}

	for _, test := range enableTests {
		body := &rateSourceForm{
			Disable: false,
			Source:  test.source,
			Pass:    encode.PassBytes("dummyAppPass"),
		}
		tCore.rateSourceErr = test.wantErr
		ensureResponse(t, s.apiToggleRateSource, test.want, reader, writer, body, nil)
	}

	// Test disabling fiat rate sources.
	disableTests := []struct {
		name, source, want string
		wantErr            error
	}{{
		name:    "Invalid rate source",
		source:  "Messari",
		wantErr: errors.New("cannot disable unknown fiat rate source"),
		want:    `{"ok":false,"msg":"cannot disable unknown fiat rate source"}`,
	}, {
		name:   "ok valid source",
		source: "Coinpaprika",
		want:   `{"ok":true}`,
	}, {
		name:   "ok already disabled/not initialized",
		source: "Coinpaprika",
		want:   `{"ok":true}`,
	}}

	for _, test := range disableTests {
		body := &rateSourceForm{
			Disable: true,
			Source:  test.source,
			Pass:    encode.PassBytes("dummyAppPass"),
		}
		tCore.rateSourceErr = test.wantErr
		ensureResponse(t, s.apiToggleRateSource, test.want, reader, writer, body, nil)
	}
}

func TestAPIValidateAddress(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	writer := new(TWriter)
	reader := new(TReader)
	testID := uint32(42)

	body := &struct {
		Addr    string  `json:"addr"`
		AssetID *uint32 `json:"assetID"`
	}{
		Addr:    "addr",
		AssetID: &testID,
	}

	want := `{"ok":true}`
	tCore.validAddr = true
	ensureResponse(t, s.apiValidateAddress, want, reader, writer, body, nil)

	want = `{"ok":false}`
	tCore.validAddr = false
	ensureResponse(t, s.apiValidateAddress, want, reader, writer, body, nil)
}

func TestAPIAddressReceivers(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	writer := new(TWriter)
	reader := new(TReader)
	testID := uint32(42)
	body := &struct {
		AssetID *uint32 `json:"assetID"`
		Addr    string  `json:"addr"`
	}{
		AssetID: &testID,
		Addr:    "unified",
	}

	height := uint64(1_000)
	tCore.receivers = &asset.AddressReceivers{
		Receivers: []*asset.AddressReceiver{
			{Kind: asset.ReceiverShielded, Pool: "Shielded", Address: "shielded-only", Preferred: true},
			{Kind: asset.ReceiverTransparent, Pool: "Transparent", Address: "transparent-only"},
		},
		ExpiryHeight: &height,
	}
	want := `{"ok":true,"receivers":[` +
		`{"kind":"shielded","pool":"Shielded","address":"shielded-only","preferred":true},` +
		`{"kind":"transparent","pool":"Transparent","address":"transparent-only","preferred":false}],` +
		`"expiryHeight":1000}`
	ensureResponse(t, s.apiAddressReceivers, want, reader, writer, body, nil)
	if tCore.receiversAsked != "unified" {
		t.Errorf("asked about %q", tCore.receiversAsked)
	}

	tCore.receivers, tCore.receiversErr = nil, errors.New("not payable")
	ensureResponse(t, s.apiAddressReceivers, `{"ok":false,"msg":"not payable"}`, reader, writer, body, nil)

	body.AssetID = nil
	ensureResponse(t, s.apiAddressReceivers, `{"ok":false,"msg":"missing asset ID"}`, reader, writer, body, nil)
}

func TestAPIEstimateSendTxFee(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	writer := new(TWriter)
	reader := new(TReader)
	testID := uint32(42)

	body := &sendTxFeeForm{
		Addr:     "addr",
		Value:    1e8,
		Subtract: false,
		AssetID:  &testID,
	}

	want := `{"ok":true,"txfee":10000,"feeRate":42,"validaddress":true}`
	tCore.estFee = 10000
	tCore.estFeeRate = 42
	ensureResponse(t, s.apiEstimateSendTxFee, want, reader, writer, body, nil)

	want = fmt.Sprintf(`{"ok":false,"msg":"%s"}`, errTest)
	tCore.estFeeErr = errTest
	ensureResponse(t, s.apiEstimateSendTxFee, want, reader, writer, body, nil)
}

func TestAPIToggleWalletStatus(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()
	writer := new(TWriter)
	reader := new(TReader)

	var body *walletStatusForm
	ensure := func(want string) {
		ensureResponse(t, s.apiToggleWalletStatus, want, reader, writer, body, nil)
	}

	body = &walletStatusForm{
		Disable: true,
		AssetID: 12,
	}

	ensure(`{"ok":true}`)
	if !tCore.walletDisabled {
		t.Fatal("Expected wallet to be disabled")
	}

	tCore.walletStatusErr = errors.New("wallet not found")
	ensure(`{"ok":false,"msg":"wallet not found"}`)

	tCore.walletDisabled = false
	body.Disable = false
	tCore.walletStatusErr = nil
	ensure(`{"ok":true}`)
	if tCore.walletDisabled {
		t.Fatal("Expected wallet to be enabled")
	}
}

func Test_prepareAddr(t *testing.T) {
	tests := []struct {
		name       string
		addr       net.Addr
		allowInCSP bool
		want       string
	}{{
		name: "OK: IPv4",
		addr: &net.TCPAddr{
			IP:   net.IPv4(127, 0, 0, 1),
			Port: 7232,
		},
		want:       "127.0.0.1:7232",
		allowInCSP: true,
	}, {
		name: "IPv6 loopback",
		addr: &net.TCPAddr{
			IP:   net.IPv6loopback,
			Port: 7232,
		},
		want: "[::1]:7232",
	}, {
		name: "OK: IPv6 unspecified",
		addr: &net.TCPAddr{
			IP:   net.IPv6unspecified,
			Port: 7232,
		},
		want:       "127.0.0.1:7232",
		allowInCSP: true,
	}, {
		name: "OK: zero IPv4",
		addr: &net.TCPAddr{
			IP:   net.IPv4zero,
			Port: 7232,
		},
		want:       "127.0.0.1:7232",
		allowInCSP: true,
	}, {
		name: "others",
		addr: &net.UDPAddr{
			IP:   []byte{},
			Port: 7232,
		},
		want: ":7232",
	}}

	for _, test := range tests {
		gotAddr, allowInCSP := prepareAddr(test.addr)
		if gotAddr != test.want {
			t.Fatalf("%s: address: got %s, want %s", test.name, gotAddr, test.want)
		}
		if allowInCSP != test.allowInCSP {
			t.Fatalf("%s: allow in CSP: got %v, want %v", test.name, allowInCSP, test.allowInCSP)
		}
	}
}

func TestAPIBuildInfo(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()

	writer := new(TWriter)
	reader := new(TReader)

	expectedBody := &buildInfoResponse{
		OK:       true,
		Version:  s.appVersion,
		Revision: commitHash, // this is not set in the test, so it will be empty
	}

	body, err := json.Marshal(expectedBody)
	if err != nil {
		t.Fatalf("error marshalling expected body: %v", err)
	}

	ensureResponse(t, s.apiBuildInfo, string(body), reader, writer, nil, nil)
}

// TestAPIFiatRates verifies the fiat-rates endpoint's shape. The handler
// runs with no session state at all, matching its pre-auth routing.
func TestAPIFiatRates(t *testing.T) {
	s, c, shutdown := newTServer(t, false)
	defer shutdown()
	c.fiatRates = map[uint32]float64{0: 64000.5, 397: 6.25}

	rec := httptest.NewRecorder()
	s.apiFiatRates(rec, httptest.NewRequest(http.MethodGet, "/api/fiatrates", nil))

	var resp struct {
		OK        bool               `json:"ok"`
		FiatRates map[uint32]float64 `json:"fiatRates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad response %q: %v", rec.Body.String(), err)
	}
	if !resp.OK || resp.FiatRates[0] != 64000.5 || resp.FiatRates[397] != 6.25 {
		t.Fatalf("unexpected response %q", rec.Body.String())
	}
}

func TestAPIAlertWallet(t *testing.T) {
	s, tCore, shutdown := newTServer(t, false)
	defer shutdown()

	post := func(body string) *standardResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		s.apiAlertWallet(rec, httptest.NewRequest(http.MethodPost, "/api/alertwallet", strings.NewReader(body)))
		resp := new(standardResponse)
		if err := json.Unmarshal(rec.Body.Bytes(), resp); err != nil {
			t.Fatalf("error decoding response %q: %v", rec.Body.String(), err)
		}
		return resp
	}

	if resp := post(`{}`); resp.OK {
		t.Fatal("missing asset ID accepted")
	}
	if len(tCore.alerted) != 0 {
		t.Fatalf("core called for a missing asset ID: %v", tCore.alerted)
	}

	if resp := post(`{"assetID":60}`); !resp.OK {
		t.Fatalf("alert failed: %s", resp.Msg)
	}
	if len(tCore.alerted) != 1 || tCore.alerted[0] != 60 {
		t.Fatalf("core alerts = %v, want [60]", tCore.alerted)
	}

	tCore.alertErr = errors.New("test error")
	if resp := post(`{"assetID":60}`); resp.OK {
		t.Fatal("core error not reported")
	}
}
