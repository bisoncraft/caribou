// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// HTTP handlers for RHEA lending. The engine lives in wallet/core/rhea.go;
// these handlers only marshal responses.

package appserver

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/bisoncraft/caribou/util/encode"
	"github.com/bisoncraft/caribou/wallet/core"
)

// apiRheaMarkets is the handler for the '/rhea/markets' API request. It
// returns the allowlisted lending markets read at one final block.
func (s *AppServer) apiRheaMarkets(w http.ResponseWriter, r *http.Request) {
	markets, err := s.core.RheaMarkets(r.Context())
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK      bool                  `json:"ok"`
		Markets *core.RheaMarketsView `json:"markets"`
	}{
		OK:      true,
		Markets: markets,
	})
}

// apiRheaRates is the handler for the '/rhea/rates' API request. It returns
// the dollar markets' current rates and their history, for display. Cash
// and Earn request it when they open; nothing else does.
func (s *AppServer) apiRheaRates(w http.ResponseWriter, r *http.Request) {
	rates, err := s.core.RheaRates(r.Context())
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK    bool            `json:"ok"`
		Rates *core.RheaRates `json:"rates"`
	}{
		OK:    true,
		Rates: rates,
	})
}

// apiRheaAccount is the handler for the '/rhea/account' API request. It
// returns the logged-in identities' lending account, positions, and
// admission gate, read at one final block.
func (s *AppServer) apiRheaAccount(w http.ResponseWriter, r *http.Request) {
	account, err := s.core.RheaAccount(r.Context())
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK      bool                  `json:"ok"`
		Account *core.RheaAccountView `json:"account"`
	}{
		OK:      true,
		Account: account,
	})
}

// apiRheaPortfolio is the handler for the '/rhea/portfolio' API request. It
// returns every wallet's balance paired with the lending summary, read from
// local records without a network request (see core.RheaPortfolio).
func (s *AppServer) apiRheaPortfolio(w http.ResponseWriter, _ *http.Request) {
	pf, err := s.core.RheaPortfolio()
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK        bool                `json:"ok"`
		Portfolio *core.RheaPortfolio `json:"portfolio"`
	}{
		OK:        true,
		Portfolio: pf,
	})
}

// apiRheaOps is the handler for the '/rhea/ops' API request. It returns
// every lending operation, newest first.
func (s *AppServer) apiRheaOps(w http.ResponseWriter, _ *http.Request) {
	ops, err := s.core.RheaOps()
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK  bool           `json:"ok"`
		Ops []*core.RheaOp `json:"ops"`
	}{
		OK:  true,
		Ops: ops,
	})
}

// apiRheaDismissOp is the handler for the '/rhea/ops/dismiss' API request.
// It dismisses an unresolved lending operation whose evidence is final. No
// funds move.
func (s *AppServer) apiRheaDismissOp(w http.ResponseWriter, r *http.Request) {
	form := new(struct {
		ID string `json:"id"`
	})
	if !readPost(w, r, form) {
		return
	}
	if form.ID == "" {
		s.writeAPIError(w, errors.New("missing operation ID"))
		return
	}
	op, err := s.core.RheaDismissOp(r.Context(), form.ID)
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK bool         `json:"ok"`
		Op *core.RheaOp `json:"op"`
	}{
		OK: true,
		Op: op,
	})
}

// apiRheaOverrideOp is the handler for the '/rhea/ops/override' API
// request. It accepts a policy override for an operation whose evidence has
// not arrived (see core.RheaOverrideOp). The acknowledgement must be the
// value for the operation's override kind; without it the error names the
// financial risk. No funds move.
func (s *AppServer) apiRheaOverrideOp(w http.ResponseWriter, r *http.Request) {
	form := new(struct {
		ID          string `json:"id"`
		Acknowledge string `json:"acknowledge"`
	})
	if !readPost(w, r, form) {
		return
	}
	if form.ID == "" {
		s.writeAPIError(w, errors.New("missing operation ID"))
		return
	}
	op, err := s.core.RheaOverrideOp(r.Context(), form.ID, form.Acknowledge)
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK bool         `json:"ok"`
		Op *core.RheaOp `json:"op"`
	}{
		OK: true,
		Op: op,
	})
}

// apiRheaSupplyPreview is the handler for the '/rhea/supply/preview' API
// request. It returns a dry-quote preview of supplying value atoms of a
// wallet asset to a lending market.
func (s *AppServer) apiRheaSupplyPreview(w http.ResponseWriter, r *http.Request) {
	form := new(struct {
		SourceAssetID *uint32 `json:"sourceAssetID"`
		TokenID       string  `json:"tokenID"`
		Value         uint64  `json:"value"`
	})
	if !readPost(w, r, form) {
		return
	}
	if form.SourceAssetID == nil || form.TokenID == "" {
		s.writeAPIError(w, errors.New("missing source asset or market"))
		return
	}
	preview, err := s.core.RheaSupplyPreview(r.Context(), *form.SourceAssetID, form.TokenID, form.Value)
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK      bool                    `json:"ok"`
		Preview *core.RheaSupplyPreview `json:"preview"`
	}{
		OK:      true,
		Preview: preview,
	})
}

// apiRheaSupplyExecute is the handler for the '/rhea/supply/execute' API
// request. It executes the supply a preview approved: the request carries
// only the preview's previewID and the password (see rheaExecute).
func (s *AppServer) apiRheaSupplyExecute(w http.ResponseWriter, r *http.Request) {
	s.rheaExecute(w, r, "supply", s.core.RheaSupplyExecute)
}

// rheaExecute serves a lending execute request, {previewID, pass}. Core
// reads the password last: an operation already stored under previewID, an
// answer already given and the refusal of an unknown or ended approval come
// back without it, so a repeated request whose answer was lost gets its
// final answer whatever the password. A refusal (core.RheaRefusal) is
// marked "refused" in the answer: the approval is used up and started
// nothing. Any other error means that this call stored and sent nothing,
// and leaves the approval as it was. An incorrect password carries
// core.RheaWrongPasswordCode. The password follows the send setting, and
// may come from the request or the cached session password.
func (s *AppServer) rheaExecute(w http.ResponseWriter, r *http.Request, what string, execute func(previewID string, password core.RheaPassword) (*core.RheaOp, error)) {
	form := new(struct {
		PreviewID string           `json:"previewID"`
		Pass      encode.PassBytes `json:"pass"`
		// Settle asks only for the final answer of a call whose answer was
		// lost (core.RheaSettle): it never starts anything and needs no
		// password.
		Settle bool `json:"settle"`
	})
	defer form.Pass.Clear()
	if !readPost(w, r, form) {
		return
	}
	if form.PreviewID == "" {
		s.writeAPIError(w, errors.New("missing preview ID"))
		return
	}
	if form.Settle {
		execute = func(previewID string, _ core.RheaPassword) (*core.RheaOp, error) {
			return s.core.RheaSettle(previewID)
		}
	}
	writeOp := func(op *core.RheaOp) {
		writeJSON(w, struct {
			OK bool         `json:"ok"`
			Op *core.RheaOp `json:"op"`
		}{
			OK: true,
			Op: op,
		})
	}
	op, err := s.core.RheaOpByPreview(form.PreviewID)
	if err != nil {
		s.writeAPIError(w, fmt.Errorf("%s error: %w", what, err))
		return
	}
	if op != nil {
		writeOp(op)
		return
	}
	// The password is read last, once core has admitted the call, so a
	// repeated call gets its stored operation, its answer or the refusal of
	// an ended approval without one.
	var pass []byte
	defer func() { zero(pass) }()
	password := func() ([]byte, error) {
		requirePW, err := s.core.SendRequiresPassword()
		if err != nil {
			return nil, fmt.Errorf("error reading send-requires-password setting: %w", err)
		}
		if requirePW && len(form.Pass) == 0 {
			return nil, fmt.Errorf("password required to %s", what)
		}
		if pass, err = s.resolvePass(form.Pass, r); err != nil {
			if errors.Is(err, errBadCredentials) {
				err = core.NewRheaError(core.RheaWrongPasswordCode, "incorrect password")
			}
			return nil, fmt.Errorf("password error: %w", err)
		}
		return pass, nil
	}

	op, err = execute(form.PreviewID, password)
	if err != nil {
		err = fmt.Errorf("%s error: %w", what, err)
		if !core.RheaRefusal(err) {
			s.writeAPIError(w, err)
			return
		}
		log.Info(err.Error())
		writeJSON(w, struct {
			*standardResponse
			Refused bool `json:"refused"`
		}{
			standardResponse: apiErrorResponse(err),
			Refused:          true,
		})
		return
	}
	writeOp(op)
}

// apiRheaWithdrawPreview is the handler for the '/rhea/withdraw/preview' API
// request. It previews withdrawing amount (market-token base units, or
// empty for the most available) to a wallet asset.
func (s *AppServer) apiRheaWithdrawPreview(w http.ResponseWriter, r *http.Request) {
	form := new(struct {
		TokenID     string  `json:"tokenID"`
		DestAssetID *uint32 `json:"destAssetID"`
		Amount      string  `json:"amount"`
		// IncludesFee makes Amount the most that leaves the lent balance,
		// the relayer fee included.
		IncludesFee bool `json:"includesFee"`
	})
	if !readPost(w, r, form) {
		return
	}
	if form.DestAssetID == nil || form.TokenID == "" {
		s.writeAPIError(w, errors.New("missing market or destination asset"))
		return
	}
	preview := s.core.RheaWithdrawPreview
	if form.IncludesFee {
		preview = s.core.RheaWithdrawGrossPreview
	}
	pv, err := preview(r.Context(), form.TokenID, *form.DestAssetID, form.Amount)
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK      bool                      `json:"ok"`
		Preview *core.RheaWithdrawPreview `json:"preview"`
	}{
		OK:      true,
		Preview: pv,
	})
}

// apiRheaWithdrawExecute is the handler for the '/rhea/withdraw/execute' API
// request. It executes the withdrawal a preview approved (see rheaExecute).
func (s *AppServer) apiRheaWithdrawExecute(w http.ResponseWriter, r *http.Request) {
	s.rheaExecute(w, r, "withdraw", s.core.RheaWithdrawExecute)
}

// apiRheaWithdrawResult is the handler for the '/rhea/withdraw/result' API
// request. It reports what a withdrawal took from the lending account: what
// the pool released, the fee, any part drawn from unlent money, and the lent
// balance left.
func (s *AppServer) apiRheaWithdrawResult(w http.ResponseWriter, r *http.Request) {
	form := new(struct {
		ID string `json:"id"`
	})
	if !readPost(w, r, form) {
		return
	}
	if form.ID == "" {
		s.writeAPIError(w, errors.New("missing operation ID"))
		return
	}
	res, err := s.core.RheaWithdrawResult(form.ID)
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK     bool                     `json:"ok"`
		Result *core.RheaWithdrawResult `json:"result"`
	}{
		OK:     true,
		Result: res,
	})
}

// apiRheaSweepPreview is the handler for the '/rhea/sweep/preview' API
// request. It previews moving amount (market-token base units, or empty for
// the whole plain balance) of a token in the lending account back into
// supply when destAssetID is absent, otherwise to that wallet asset.
func (s *AppServer) apiRheaSweepPreview(w http.ResponseWriter, r *http.Request) {
	form := new(struct {
		TokenID     string  `json:"tokenID"`
		DestAssetID *uint32 `json:"destAssetID"`
		Amount      string  `json:"amount"`
	})
	if !readPost(w, r, form) {
		return
	}
	if form.TokenID == "" {
		s.writeAPIError(w, errors.New("missing market"))
		return
	}
	preview, err := s.core.RheaSweepPreview(r.Context(), form.TokenID, form.DestAssetID, form.Amount)
	if err != nil {
		s.writeAPIError(w, err)
		return
	}
	writeJSON(w, struct {
		OK      bool                   `json:"ok"`
		Preview *core.RheaSweepPreview `json:"preview"`
	}{
		OK:      true,
		Preview: preview,
	})
}

// apiRheaSweepExecute is the handler for the '/rhea/sweep/execute' API
// request. It executes the sweep a preview approved (see rheaExecute).
func (s *AppServer) apiRheaSweepExecute(w http.ResponseWriter, r *http.Request) {
	s.rheaExecute(w, r, "sweep", s.core.RheaSweepExecute)
}
