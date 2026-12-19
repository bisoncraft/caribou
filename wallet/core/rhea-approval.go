// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// Approvals for lending execute calls. Each preview registers an approval:
// a random previewID kept in memory with the exact inputs, amounts and
// bounds the preview showed. Supply, withdrawal and sweep execute take only
// the previewID and the password, so no figure but the shown ones can be
// executed.
//
// An approval can start something once, within rheaApprovalTTL of its
// preview, in the process that made it and for the same login, and only
// while no lending operation has been stored since its preview listed the
// operations. A call first looks its previewID up among the stored
// operations, ended and dismissed ones included, and answers with the
// operation it finds, also after a restart or once the approval has ended.
// One call is prepared at a time: a call with the same previewID waits for
// the one being prepared, and a call with another one is refused as busy.
//
// Every call gets one of three kinds of answer. An operation: it was
// stored, whatever failed after. A refusal (RheaRefusal): the approval is
// used up, started nothing and never will. Any other error says nothing
// about the approval, and the client asks again with the same previewID.

package core

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/bisoncraft/caribou/util/encode"
)

const (
	// maxSafeJSInt is the largest integer a JavaScript number holds
	// exactly. Amounts above it are refused.
	maxSafeJSInt = 1<<53 - 1
	// rheaApprovalTTL is how long after its preview an approval can start
	// an operation.
	rheaApprovalTTL = 60 * time.Second
	// rheaRecentWindow is how far back a preview lists ended operations of
	// its own kind.
	rheaRecentWindow = 24 * time.Hour
)

// rheaApproval is a preview's approval: what an execute call with its ID
// may start.
type rheaApproval struct {
	id      string
	kind    string
	created time.Time
	// login is the lending identities pointer of the login that made the
	// preview; each login stores a new one (Core.setRheaIdentities).
	login *[]rheaIdentity
	// opSeq is the engine's count of stored operations when the preview
	// listed them (rheaEngine.opSeq).
	opSeq    uint64
	supply   *rheaSupplyArgs
	withdraw *rheaWithdrawArgs
	sweep    *rheaSweepArgs
}

// rheaSupplyArgs are the approved inputs and bounds of a supply.
type rheaSupplyArgs struct {
	sourceAssetID  uint32
	tokenID        string
	atoms          uint64
	minDelivered   string
	creating       bool
	maxCreationFee string
	// fee is the network fee shown for the deposit; nil when the preview
	// had no estimate.
	fee *RheaNetworkFee
}

// rheaWithdrawArgs are the approved inputs and bounds of a withdrawal.
// amount is net of the relayer fee unless gross is set; an approval from a
// preview always carries the gross amount.
type rheaWithdrawArgs struct {
	tokenID     string
	destAssetID uint32
	amount      string
	gross       bool
	minAtomsOut uint64
	maxFee      string
}

// rheaSweepArgs are the approved inputs and bounds of a sweep.
type rheaSweepArgs struct {
	tokenID     string
	destAssetID *uint32
	amount      string
	minAtomsOut uint64
	maxFee      string
}

// rheaAnswer is the final answer to a previewID: an operation or a
// refusal.
type rheaAnswer struct {
	op  *RheaOp
	err error
}

// rheaGate holds the approvals, the final answers given in this process,
// and the call being prepared.
type rheaGate struct {
	mtx       sync.Mutex
	approvals map[string]*rheaApproval
	answers   map[string]*rheaAnswer
	preparing string
	// done is closed when the call being prepared returns.
	done chan struct{}
}

// RheaRefusal reports whether an execute error is a refusal: the approval
// is used up, and the call started nothing and never will. Its code is
// rheaPreviewAgainErr, rheaAmountTooSmallErr, rheaBusyErr,
// rheaNotAdmittedErr, rheaFundNEARErr or rheaUnavailableErr.
func RheaRefusal(err error) bool {
	return errorHasCode(err, rheaPreviewAgainErr) || errorHasCode(err, rheaAmountTooSmallErr) ||
		errorHasCode(err, rheaBusyErr) || errorHasCode(err, rheaNotAdmittedErr) || errorHasCode(err, rheaFundNEARErr) ||
		errorHasCode(err, rheaUnavailableErr)
}

// RheaRecentOps are the operations a preview lists for its check step.
type RheaRecentOps struct {
	// Ops are every unfinished operation, and those of the preview's
	// direction (db.RheaIntoPool or db.RheaToWallet) created in the last
	// 24 hours whatever their outcome, newest first, each with its display
	// figures (stampDisplay).
	Ops []*RheaOp `json:"ops"`
	// Preparing is set while an execute call is being prepared.
	Preparing bool `json:"preparing"`
}

// approve registers an approval for a preview of kind with its approved
// args, and returns its ID with the operations the check step shows. The
// list and the approval come from one state of the operations, read under
// opMtx: an operation stored after it ends the approval.
func (c *Core) approve(eng *rheaEngine, kind, direction string, set func(*rheaApproval)) (string, *RheaRecentOps, error) {
	login := c.rheaIDs.Load()
	if login == nil {
		return "", nil, errors.New("log in to lend")
	}
	if eng.beforeApprove != nil {
		eng.beforeApprove()
	}
	eng.opMtx.Lock()
	ops, err := eng.db.RheaOps()
	seq := eng.opSeq
	eng.opMtx.Unlock()
	if err != nil {
		return "", nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	now := eng.now()
	recent := &RheaRecentOps{Ops: make([]*RheaOp, 0)}
	for _, op := range ops {
		if op.Active() || opOpen(op) || (op.DisplayDirection() == direction && now.Sub(op.CreatedAt) < rheaRecentWindow) {
			recent.Ops = append(recent.Ops, displayCopy(op))
		}
	}
	sort.SliceStable(recent.Ops, func(i, j int) bool { return recent.Ops[i].CreatedAt.After(recent.Ops[j].CreatedAt) })

	ap := &rheaApproval{
		id:      hex.EncodeToString(encode.RandomBytes(16)),
		kind:    kind,
		created: now,
		login:   login,
		opSeq:   seq,
	}
	set(ap)
	g := &eng.gate
	g.mtx.Lock()
	defer g.mtx.Unlock()
	if g.approvals == nil {
		g.approvals = make(map[string]*rheaApproval)
	}
	for id, old := range g.approvals {
		if now.Sub(old.created) > rheaApprovalTTL {
			delete(g.approvals, id)
		}
	}
	g.approvals[ap.id] = ap
	recent.Preparing = g.preparing != ""
	return ap.id, recent, nil
}

// opByPreview returns the operation stored under previewID, or nil. All
// operations are searched, ended and dismissed ones included. A failed
// read is an error, never a miss.
func (e *rheaEngine) opByPreview(previewID string) (*RheaOp, error) {
	ops, err := e.db.RheaOps()
	if err != nil {
		return nil, fmt.Errorf("error loading lending operations: %w", err)
	}
	for _, op := range ops {
		if op.PreviewID == previewID {
			return op, nil
		}
	}
	return nil, nil
}

// RheaOpByPreview returns the operation stored under previewID, or nil. A
// failed read is an error, never a miss.
func (c *Core) RheaOpByPreview(previewID string) (*RheaOp, error) {
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	op, err := eng.opByPreview(previewID)
	return displayCopy(op), err
}

// displayCopy is a copy of op with the figures for display set
// (stampDisplay), leaving op itself as it is. It is nil for a nil op.
func displayCopy(op *RheaOp) *RheaOp {
	if op == nil {
		return nil
	}
	cp := *op
	stampDisplay([]*RheaOp{&cp})
	return &cp
}

// rheaPreviewStored stops an execute call whose previewID was stored
// meanwhile, from inside the locked step that would store another
// operation. The call answers with op.
type rheaPreviewStored struct {
	op *RheaOp
}

func (r *rheaPreviewStored) Error() string {
	return fmt.Sprintf("preview %s already made operation %s", r.op.PreviewID, r.op.ID)
}

// claimApproval is the check in the locked step that stores an execute
// call's operation, made with opMtx held: the previewID stored meanwhile
// stops the call with that operation (rheaPreviewStored), and an
// operation stored since the preview refuses it.
func (e *rheaEngine) claimApproval(ap *rheaApproval) error {
	prior, err := e.opByPreview(ap.id)
	if err != nil {
		return err
	}
	if prior != nil {
		return &rheaPreviewStored{op: prior}
	}
	if e.opSeq != ap.opSeq {
		return newError(rheaPreviewAgainErr, "a lending operation was stored after the preview; preview again")
	}
	return nil
}

// storeNewOp stores an execute call's new operation and ends every
// approval made before it. The caller holds opMtx and has claimed the
// approval.
func (e *rheaEngine) storeNewOp(op *RheaOp) error {
	if err := e.storeOp(op); err != nil {
		return err
	}
	e.opSeq++
	return nil
}

// RheaPassword gives an execute call its app password. An execute call asks
// for it last, once the call is admitted, so a repeated call gets the stored
// operation, the answer already given or the refusal of an unknown or ended
// approval without one. The caller owns the bytes and clears them.
type RheaPassword func() ([]byte, error)

// RheaPW is a RheaPassword for a password already known.
func RheaPW(pw []byte) RheaPassword {
	return func() ([]byte, error) { return pw, nil }
}

// rheaExecute answers an execute call for previewID: the stored operation
// if there is one, the final answer already given, or the result of run
// with the approval and the password, which it calls at most once at a
// time. The password is read only once the call is admitted; a password
// error leaves the approval as it was. run returns the stored operation, a
// refusal, or another error.
func (c *Core) rheaExecute(previewID, kind string, password RheaPassword, run func(*rheaEngine, *rheaApproval, []byte) (*RheaOp, error)) (*RheaOp, error) {
	if previewID == "" || len(previewID) > 64 {
		return nil, errors.New("no valid preview ID supplied")
	}
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	if prior, err := eng.opByPreview(previewID); err != nil || prior != nil {
		return displayCopy(prior), err
	}
	ap, ans, err := eng.enter(c, previewID, kind)
	if ans != nil {
		return displayCopy(ans.op), ans.err
	}
	if err != nil {
		return nil, err
	}
	var op *RheaOp
	defer func() { eng.leave(previewID, op, err) }()
	var pw []byte
	if pw, err = password(); err != nil {
		return nil, err
	}
	op, err = run(eng, ap, pw)
	var stored *rheaPreviewStored
	if errors.As(err, &stored) {
		op, err = stored.op, nil
	}
	return displayCopy(op), err
}

// RheaSettle settles an execute call for previewID whose answer was lost,
// and never starts anything: it returns the stored operation or the final
// answer already given, waits for a call with previewID being prepared,
// and otherwise ends the approval with a final "preview again" refusal,
// which a call for previewID that arrives later also gets. It needs no
// password, and checks in the same order as an execute call. A stored
// operation is always the answer, even while its deposit is being sent; a
// failed read of the operations is an error, never a refusal.
func (c *Core) RheaSettle(previewID string) (*RheaOp, error) {
	if previewID == "" || len(previewID) > 64 {
		return nil, errors.New("no valid preview ID supplied")
	}
	eng, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	if prior, err := eng.opByPreview(previewID); err != nil || prior != nil {
		return displayCopy(prior), err
	}
	op, err := eng.settle(previewID)
	return displayCopy(op), err
}

// settle gives previewID its final answer: the one already given, the
// stored operation, the one a call being prepared for it gives, or a
// refusal that ends its approval. The operations are read again under the
// gate before it refuses, where no call can be admitted or store one, and
// after each wait, since a call that broke off after storing (a panic in a
// wallet call) leaves an operation but no answer. It waits without holding
// the gate.
func (e *rheaEngine) settle(previewID string) (*RheaOp, error) {
	g := &e.gate
	for {
		g.mtx.Lock()
		if g.answers == nil {
			g.answers = make(map[string]*rheaAnswer)
		}
		if ans := g.answers[previewID]; ans != nil {
			g.mtx.Unlock()
			return ans.op, ans.err
		}
		if g.preparing == previewID {
			done := g.done
			g.mtx.Unlock()
			<-done
			if op, err := e.opByPreview(previewID); err != nil || op != nil {
				return op, err
			}
			continue
		}
		if ans, err := e.storedAnswer(previewID); err != nil || ans != nil {
			g.mtx.Unlock()
			if err != nil {
				return nil, err
			}
			return ans.op, nil
		}
		ans := &rheaAnswer{err: newError(rheaPreviewAgainErr, "this transfer was settled without starting; preview again")}
		g.answers[previewID] = ans
		delete(g.approvals, previewID)
		g.mtx.Unlock()
		return nil, ans.err
	}
}

// storedAnswer, called under the gate before a refusal is recorded for
// previewID, records and returns as its answer an operation stored under
// it, or nil. A call that broke off after storing (a panic in a wallet
// call) leaves such an operation with no answer, and with opSeq moved past
// its approval. A failed read is an error, and records nothing.
func (e *rheaEngine) storedAnswer(previewID string) (*rheaAnswer, error) {
	op, err := e.opByPreview(previewID)
	if err != nil || op == nil {
		return nil, err
	}
	ans := &rheaAnswer{op: op}
	e.gate.answers[previewID] = ans
	delete(e.gate.approvals, previewID)
	return ans, nil
}

// enter admits a call for previewID to preparation. It returns the final
// answer when one was given, waiting for a call with the same previewID
// being prepared; a refusal for a busy gate or an approval that can't
// start anything, recorded as the final answer; or the approval, with the
// call now the one being prepared. Before a refusal is recorded, an
// operation stored under previewID is looked for (storedAnswer). Another
// error, a failed read included, leaves the approval as it was.
func (e *rheaEngine) enter(c *Core, previewID, kind string) (*rheaApproval, *rheaAnswer, error) {
	g := &e.gate
	for {
		g.mtx.Lock()
		if g.answers == nil {
			g.answers = make(map[string]*rheaAnswer)
		}
		if ans := g.answers[previewID]; ans != nil {
			g.mtx.Unlock()
			return nil, ans, nil
		}
		if g.preparing == previewID {
			done := g.done
			g.mtx.Unlock()
			<-done
			continue
		}
		refuse := func(code int, format string, a ...any) (*rheaApproval, *rheaAnswer, error) {
			if ans, err := e.storedAnswer(previewID); err != nil || ans != nil {
				g.mtx.Unlock()
				return nil, ans, err
			}
			ans := &rheaAnswer{err: newError(code, format, a...)}
			g.answers[previewID] = ans
			delete(g.approvals, previewID)
			g.mtx.Unlock()
			return nil, ans, nil
		}
		if g.preparing != "" {
			return refuse(rheaBusyErr, "another lending transfer is being prepared")
		}
		ap := g.approvals[previewID]
		if ap == nil || ap.kind != kind {
			return refuse(rheaPreviewAgainErr, "this preview is unknown or has ended; preview again")
		}
		if e.now().Sub(ap.created) > rheaApprovalTTL {
			return refuse(rheaPreviewAgainErr, "this preview is more than %s old; preview again", rheaApprovalTTL)
		}
		switch login := c.rheaIDs.Load(); {
		case login == nil:
			g.mtx.Unlock()
			return nil, nil, errors.New("log in to lend")
		case login != ap.login:
			return refuse(rheaPreviewAgainErr, "this preview was made before the last login; preview again")
		}
		e.opMtx.Lock()
		seq := e.opSeq
		e.opMtx.Unlock()
		if seq != ap.opSeq {
			return refuse(rheaPreviewAgainErr, "a lending operation was stored after the preview; preview again")
		}
		g.preparing = previewID
		g.done = make(chan struct{})
		g.mtx.Unlock()
		return ap, nil, nil
	}
}

// leave ends the preparation of previewID's call, recording a stored
// operation or a refusal as its final answer. Any other error leaves the
// approval as it was.
func (e *rheaEngine) leave(previewID string, op *RheaOp, err error) {
	g := &e.gate
	g.mtx.Lock()
	defer g.mtx.Unlock()
	switch {
	case op != nil:
		g.answers[previewID] = &rheaAnswer{op: op}
		delete(g.approvals, previewID)
	case RheaRefusal(err):
		g.answers[previewID] = &rheaAnswer{err: err}
		delete(g.approvals, previewID)
	}
	g.preparing = ""
	close(g.done)
	g.done = nil
}
