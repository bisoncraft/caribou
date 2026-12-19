// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"errors"
	"fmt"
)

// Error codes here are used on the frontend.
const (
	walletErr = iota
	walletAuthErr
	noAuthError
	walletBalanceErr
	dupeDEXErr
	assetSupportErr
	registerErr
	signatureErr
	zeroFeeErr
	feeMismatchErr
	feeSendErr
	passwordErr
	emptyHostErr
	connectionErr
	acctKeyErr
	unknownOrderErr
	orderParamsErr
	dbErr
	authErr
	connectWalletErr
	missingWalletErr
	encryptionErr
	decodeErr
	accountVerificationErr
	accountProofErr
	parseKeyErr
	marketErr
	addressParseErr
	addrErr
	fileReadErr
	unknownDEXErr
	accountRetrieveErr
	accountStatusUpdateErr
	suspendedAcctErr
	existenceCheckErr
	createWalletErr
	activeOrdersErr
	newAddrErr
	insufficientRedeemFundsErr
	relayRedemptionLotSizeTooSmallErr
	// rheaPreviewAgainErr refuses a lending execute whose fresh quote or
	// fee moved past the bounds of the preview shown, or whose approval
	// ended. Nothing was stored or sent, though a local signature may
	// exist, as a creating supply's account registration.
	rheaPreviewAgainErr
	// rheaAmountTooSmallErr refuses a lending amount that is too small: a
	// first supply below the creation minimum, or a withdrawal or sweep
	// below its least amount (RheaErrorDetails.LeastAmount).
	rheaAmountTooSmallErr
	// rheaBusyErr refuses a lending execute while another one is being
	// prepared, or while an earlier operation still holds the account: a
	// creation supply under way, or a business that may still be admitted.
	rheaBusyErr
	// rheaWrongPasswordErr is a lending execute answer to an incorrect
	// password. It is not a refusal: the approval is not used up.
	rheaWrongPasswordErr
	// rheaNotAdmittedErr refuses a withdrawal or sweep while the lending
	// account's admission gate is closed, with its codes
	// (RheaErrorDetails.Admission).
	rheaNotAdmittedErr
	// rheaFundNEARErr refuses a withdrawal or sweep whose lending account
	// has too little NEAR for its deposits and fees, with the NEAR missing
	// and the account (RheaErrorDetails).
	rheaFundNEARErr
	// rheaUnavailableErr refuses a withdrawal or sweep that isn't possible
	// now for a reason other than admission or the amount asked for
	// (RheaErrorDetails.Reason).
	rheaUnavailableErr
)

// The codes of lending execute refusals (RheaRefusal), as the API gives
// them.
const (
	RheaPreviewAgainCode   = rheaPreviewAgainErr
	RheaAmountTooSmallCode = rheaAmountTooSmallErr
	RheaBusyCode           = rheaBusyErr
	// RheaWrongPasswordCode marks an execute answer to an incorrect
	// password, which is not a refusal.
	RheaWrongPasswordCode = rheaWrongPasswordErr
	RheaNotAdmittedCode   = rheaNotAdmittedErr
	RheaFundNEARCode      = rheaFundNEARErr
	RheaUnavailableCode   = rheaUnavailableErr
)

// The reasons of RheaUnavailableCode (RheaErrorDetails.Reason).
const (
	// RheaFeeAboveCap: the relayer fee is worth more than the fixed 2 USD
	// cap.
	RheaFeeAboveCap = "feeCap"
	// RheaNoRoute: the swap service has no route for the coin.
	RheaNoRoute = "noRoute"
	// RheaSupplyArriving: a supply of this coin is still arriving in the
	// account.
	RheaSupplyArriving = "supplyArriving"
	// RheaPoolClosed: the lending pool isn't letting money in or out.
	RheaPoolClosed = "poolClosed"
	// RheaLeastAboveBalance and RheaLeastAbovePool: the least amount
	// (RheaErrorDetails.LeastAmount) is more than can be taken out now
	// (RheaErrorDetails.MaxAmount), limited by the balance or by what the
	// pool has free.
	RheaLeastAboveBalance = "leastAboveBalance"
	RheaLeastAbovePool    = "leastAbovePool"
	// RheaPoolFull: the market's supply limit has no room for the amount
	// lent.
	RheaPoolFull = "poolFull"
	// RheaQuoteUnusable: the swap service's quote can't be used: the least
	// it must deliver isn't above zero and at most what it expects to
	// deliver.
	RheaQuoteUnusable = "quoteUnusable"
)

// What set a least amount (RheaErrorDetails.LeastBy). Neither is given
// when one base unit did.
const (
	// RheaLeastByFee: 50 times the fee, so that the fee is at most 2% of
	// the amount.
	RheaLeastByFee = "fee"
	// RheaLeastBySwap: the swap service's minimum.
	RheaLeastBySwap = "swap"
)

// What lowered a withdrawal's amount (RheaWithdrawPreview.LoweredBy).
const (
	RheaLoweredByBalance = "balance"
	RheaLoweredByPool    = "pool"
)

// RheaErrorDetails are the figures a lending refusal carries for the
// client, beside its code.
type RheaErrorDetails struct {
	// Admission are the admission codes (RheaAdmit*) of a closed gate, for
	// RheaNotAdmittedCode and RheaBusyCode.
	Admission []string `json:"admission,omitempty"`
	// Reason is why RheaUnavailableCode refused (RheaFeeAboveCap and the
	// rest).
	Reason string `json:"reason,omitempty"`
	// LeastAmount, for RheaAmountTooSmallCode from a withdrawal or sweep
	// and for the RheaLeastAbove* reasons, is the least amount in the
	// market token's base units: the largest of 50 times the fee, one
	// base unit and the swap service's minimum when known, and for a
	// withdrawal, what leaves the lent balance, the fee added. MaxAmount,
	// for the RheaLeastAbove* reasons, is the most that can be taken out
	// now, on the same terms.
	LeastAmount string `json:"leastAmount,omitempty"`
	MaxAmount   string `json:"maxAmount,omitempty"`
	// LeastBy is what set LeastAmount: RheaLeastByFee, RheaLeastBySwap, or
	// empty for one base unit.
	LeastBy string `json:"leastBy,omitempty"`
	// NEARMissing, in yoctoNEAR, and Account, for RheaFundNEARCode: the NEAR
	// to send to the lending account.
	NEARMissing string `json:"nearMissing,omitempty"`
	Account     string `json:"account,omitempty"`
}

// rheaDetailed is a lending error with its RheaErrorDetails.
type rheaDetailed struct {
	err     error
	details *RheaErrorDetails
}

func (e *rheaDetailed) Error() string { return e.err.Error() }
func (e *rheaDetailed) Unwrap() error { return e.err }

// withRheaDetails attaches details to a lending error.
func withRheaDetails(err error, details *RheaErrorDetails) error {
	return &rheaDetailed{err: err, details: details}
}

// RheaErrorDetailsOf returns the details of a lending error, or nil.
func RheaErrorDetailsOf(err error) *RheaErrorDetails {
	var d *rheaDetailed
	if errors.As(err, &d) {
		return d.details
	}
	return nil
}

// NewRheaDetailedRefusal returns a refusal with details, for test doubles
// of the lending API.
func NewRheaDetailedRefusal(code int, msg string, details *RheaErrorDetails) error {
	return withRheaDetails(newError(code, "%s", msg), details)
}

// NewRheaRefusal returns a lending execute refusal with one of the refusal
// codes, for implementations of the lending API outside Core such as test
// doubles.
func NewRheaRefusal(code int, msg string) error {
	return newError(code, "%s", msg)
}

// NewRheaError returns a lending error with code, such as
// RheaWrongPasswordCode, for answers made outside Core.
func NewRheaError(code int, msg string) error {
	return newError(code, "%s", msg)
}

// Error is an error code and a wrapped error.
type Error struct {
	code int
	err  error
}

// Error returns the error string. Satisfies the error interface.
func (e *Error) Error() string {
	return e.err.Error()
}

// Code returns the error code.
func (e *Error) Code() *int {
	return &e.code
}

// Unwrap returns the underlying wrapped error.
func (e *Error) Unwrap() error {
	return e.err
}

// newError is a constructor for a new Error.
func newError(code int, s string, a ...any) error {
	return &Error{
		code: code,
		err:  fmt.Errorf(s, a...), // s may contain a %w verb to wrap an error
	}
}

// codedError converts the error to an Error with the specified code.
func codedError(code int, err error) error {
	return &Error{
		code: code,
		err:  err,
	}
}

// errorHasCode checks whether the error is an Error and has the specified code.
func errorHasCode(err error, code int) bool {
	var e *Error
	return errors.As(err, &e) && e.code == code
}

// UnwrapErr returns the result of calling the Unwrap method on err,
// until it returns a non-wrapped error.
func UnwrapErr(err error) error {
	InnerErr := errors.Unwrap(err)
	if InnerErr == nil {
		return err
	}
	return UnwrapErr(InnerErr)
}

// WalletNoPeersError should be returned when a wallet has no network peers.
type WalletNoPeersError struct {
	AssetID uint32
}

func (e *WalletNoPeersError) Error() string {
	return fmt.Sprintf("%s wallet has no network peers (check your network or firewall)", unbip(e.AssetID))
}

// WalletSyncError should be returned when a wallet is still syncing.
type WalletSyncError struct {
	AssetID  uint32
	Progress float32
}

func (e *WalletSyncError) Error() string {
	return fmt.Sprintf("%s still syncing. progress = %.2f%%", unbip(e.AssetID), e.Progress*100)
}
