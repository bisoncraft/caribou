//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util/encrypt"
	"github.com/bisoncraft/caribou/wallet/asset"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// wantRefusal fails the test unless err is a refusal with code.
func wantRefusal(t *testing.T, what string, err error, code int) {
	t.Helper()
	if !RheaRefusal(err) || !errorHasCode(err, code) {
		t.Fatalf("%s: %v, want a refusal with code %d", what, err, code)
	}
}

// restart replaces the rig's engine with a new one on the same database,
// as a new process makes: no approval or answer survives, and the clock
// carries on.
func (r *supplyRig) restart() {
	c := r.rig.core
	old := r.eng
	e := newRheaEngine(tLogger, rhea.Mainnet, r.chain, old.history, r.rig.db, c.rheaIdentities)
	e.c, e.notify = c, c.notify
	e.oneClick, e.tickerRates, e.now, e.submitter = old.oneClick, old.tickerRates, old.now, old.submitter
	c.rheaEng.Store(e)
	r.eng = e
}

func (r *supplyRig) op(t *testing.T, id string) *RheaOp {
	t.Helper()
	op, err := r.rig.db.RheaOp(id)
	if err != nil {
		t.Fatal(err)
	}
	return op
}

func (r *supplyRig) ops(t *testing.T) []*RheaOp {
	t.Helper()
	ops, err := r.rig.db.RheaOps()
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

// TestRheaExecuteSameIDTwice answers a previewID asked twice in a row, and
// twice at the same time, with one operation, for each kind. The second
// call starts nothing: one deposit for a supply, one submission for a
// withdrawal or sweep. The answer of a call whose reply was lost is the
// same operation.
func TestRheaExecuteSameIDTwice(t *testing.T) {
	type kind struct {
		name    string
		rig     func(*testing.T) *withdrawRig
		preview func(*withdrawRig) (string, error)
		execute func(*Core, []byte, string) (*RheaOp, error)
		started func(*withdrawRig) int
	}
	supplyRigFor := func(t *testing.T) *withdrawRig {
		return &withdrawRig{supplyRig: newSupplyRig(t, false), sub: newFakeSubmitter()}
	}
	submissions := func(r *withdrawRig) int {
		r.sub.mtx.Lock()
		defer r.sub.mtx.Unlock()
		return len(r.sub.submitted)
	}
	kinds := []kind{
		{"supply", supplyRigFor, func(r *withdrawRig) (string, error) {
			pv, err := r.rig.core.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
			if err != nil {
				return "", err
			}
			return pv.PreviewID, nil
		}, pwExecute((*Core).RheaSupplyExecute), func(r *withdrawRig) int { return r.mock.submitted }},
		{"withdraw", newWithdrawRig, func(r *withdrawRig) (string, error) {
			pv, err := r.rig.core.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "1000000")
			if err != nil {
				return "", err
			}
			return pv.PreviewID, nil
		}, pwExecute((*Core).RheaWithdrawExecute), submissions},
		{"sweep", newSweepRig, func(r *withdrawRig) (string, error) {
			pv, err := r.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
			if err != nil {
				return "", err
			}
			return pv.PreviewID, nil
		}, pwExecute((*Core).RheaSweepExecute), submissions},
	}
	for _, k := range kinds {
		t.Run(k.name+" in a row", func(t *testing.T) {
			r := k.rig(t)
			c := r.rig.core
			id, err := k.preview(r)
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			op, err := k.execute(c, tPW, id)
			if err != nil || op == nil || op.PreviewID != id {
				t.Fatalf("execute: %+v, %v", op, err)
			}
			// The answer was lost: the same previewID gets the same
			// operation, in this process and after a restart.
			again, err := k.execute(c, tPW, id)
			if err != nil || again == nil || again.ID != op.ID {
				t.Fatalf("again: %+v, %v", again, err)
			}
			r.restart()
			again, err = k.execute(c, tPW, id)
			if err != nil || again == nil || again.ID != op.ID {
				t.Fatalf("after a restart: %+v, %v", again, err)
			}
			if got := r.supplyRig.ops(t); len(got) != 1 || k.started(r) != 1 {
				t.Fatalf("%d ops, %d started", len(got), k.started(r))
			}
		})
		t.Run(k.name+" at once", func(t *testing.T) {
			r := k.rig(t)
			c := r.rig.core
			id, err := k.preview(r)
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			var wg sync.WaitGroup
			ops := make([]*RheaOp, 4)
			errs := make([]error, 4)
			for i := range ops {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ops[i], errs[i] = k.execute(c, tPW, id)
				}()
			}
			wg.Wait()
			for i := range ops {
				if errs[i] != nil || ops[i] == nil || ops[i].ID != ops[0].ID {
					t.Fatalf("call %d: %+v, %v", i, ops[i], errs[i])
				}
			}
			if got := r.supplyRig.ops(t); len(got) != 1 || k.started(r) != 1 {
				t.Fatalf("%d ops, %d started", len(got), k.started(r))
			}
		})
	}
}

// TestRheaSettle settles a call whose answer was lost, without starting
// anything: the stored operation is always the answer, even while its
// deposit is being sent or when the call broke off after storing; without
// one, the approval ends with a final "preview again", which a later
// execute call gets too. A failed read leaves the transfer open.
func TestRheaSettle(t *testing.T) {
	previewID := func(t *testing.T, r *supplyRig) string {
		t.Helper()
		pv, err := r.rig.core.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
		if err != nil {
			t.Fatal(err)
		}
		return pv.PreviewID
	}
	t.Run("settle, then execute", func(t *testing.T) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		id := previewID(t, r)
		op, err := c.RheaSettle(id)
		if op != nil || !errorHasCode(err, rheaPreviewAgainErr) {
			t.Fatalf("settle: %+v, %v", op, err)
		}
		if op, err = c.RheaSupplyExecute(id, RheaPW(tPW)); op != nil || !errorHasCode(err, rheaPreviewAgainErr) {
			t.Fatalf("execute after settle: %+v, %v", op, err)
		}
		if op, err = c.RheaSettle(id); op != nil || !errorHasCode(err, rheaPreviewAgainErr) {
			t.Fatalf("settle again: %+v, %v", op, err)
		}
		if len(r.ops(t)) != 0 || r.mock.submitted != 0 {
			t.Fatalf("%d ops, %d deposits", len(r.ops(t)), r.mock.submitted)
		}
	})
	t.Run("execute, then settle", func(t *testing.T) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		id := previewID(t, r)
		op, err := c.RheaSupplyExecute(id, RheaPW(tPW))
		if err != nil || op == nil {
			t.Fatalf("execute: %+v, %v", op, err)
		}
		if got, err := c.RheaSettle(id); err != nil || got == nil || got.ID != op.ID {
			t.Fatalf("settle: %+v, %v", got, err)
		}
		r.restart()
		if got, err := c.RheaSettle(id); err != nil || got == nil || got.ID != op.ID {
			t.Fatalf("settle after a restart: %+v, %v", got, err)
		}
	})
	t.Run("between the store and the send", func(t *testing.T) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		id := previewID(t, r)
		sending, release := make(chan struct{}), make(chan struct{})
		r.wallet.sendHook = func() { close(sending); <-release }
		type result struct {
			op  *RheaOp
			err error
		}
		done := make(chan result, 1)
		go func() {
			op, err := c.RheaSupplyExecute(id, RheaPW(tPW))
			done <- result{op, err}
		}()
		<-sending
		got, err := c.RheaSettle(id)
		if err != nil || got == nil || got.PreviewID != id {
			t.Fatalf("settle while sending: %+v, %v", got, err)
		}
		close(release)
		if res := <-done; res.err != nil || res.op == nil || res.op.ID != got.ID {
			t.Fatalf("execute: %+v, %v", res.op, res.err)
		}
	})
	// A call that breaks off after storing leaves an operation and no
	// answer: settle, waiting on it or after it, answers the operation.
	for _, waiting := range []bool{false, true} {
		t.Run("broken off after the store, waiting "+strconv.FormatBool(waiting), func(t *testing.T) {
			r := newSupplyRig(t, false)
			c := r.rig.core
			id := previewID(t, r)
			quoting, release := make(chan struct{}), make(chan struct{})
			r.mock.mtx.Lock()
			r.mock.quoteGate = func() { close(quoting); <-release }
			r.mock.mtx.Unlock()
			r.wallet.sendHook = func() { panic("wallet broke") }
			broke := make(chan any, 1)
			go func() {
				defer func() { broke <- recover() }()
				_, _ = c.RheaSupplyExecute(id, RheaPW(tPW))
			}()
			<-quoting
			type result struct {
				op  *RheaOp
				err error
			}
			settled := make(chan result, 1)
			if waiting {
				// Settle reads before the store and waits on the call.
				go func() {
					op, err := c.RheaSettle(id)
					settled <- result{op, err}
				}()
				time.Sleep(50 * time.Millisecond)
			}
			close(release)
			if p := <-broke; p == nil {
				t.Fatal("execute didn't break off")
			}
			if !waiting {
				op, err := c.RheaSettle(id)
				settled <- result{op, err}
			}
			res := <-settled
			if res.err != nil || res.op == nil || res.op.PreviewID != id {
				t.Fatalf("settle: %+v, %v", res.op, res.err)
			}
			if len(r.ops(t)) != 1 {
				t.Fatalf("%d ops", len(r.ops(t)))
			}
		})
	}
	// An execute call waiting on one that breaks off after the store gets
	// the operation, not a refusal for the opSeq the store moved.
	t.Run("execute waiting on a call broken off after the store", func(t *testing.T) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		id := previewID(t, r)
		quoting, release := make(chan struct{}), make(chan struct{})
		r.mock.mtx.Lock()
		r.mock.quoteGate = func() { close(quoting); <-release }
		r.mock.mtx.Unlock()
		r.wallet.sendHook = func() { panic("wallet broke") }
		broke := make(chan any, 1)
		go func() {
			defer func() { broke <- recover() }()
			_, _ = c.RheaSupplyExecute(id, RheaPW(tPW))
		}()
		<-quoting
		type result struct {
			op  *RheaOp
			err error
		}
		waited := make(chan result, 1)
		go func() {
			op, err := c.RheaSupplyExecute(id, RheaPW(tPW))
			waited <- result{op, err}
		}()
		time.Sleep(50 * time.Millisecond)
		close(release)
		if p := <-broke; p == nil {
			t.Fatal("execute didn't break off")
		}
		res := <-waited
		if res.err != nil || res.op == nil || res.op.PreviewID != id {
			t.Fatalf("waiting execute: %+v, %v", res.op, res.err)
		}
		// The answer is kept: settle and execute give the same operation.
		if op, err := c.RheaSettle(id); err != nil || op == nil || op.ID != res.op.ID {
			t.Fatalf("settle: %+v, %v", op, err)
		}
		if len(r.ops(t)) != 1 {
			t.Fatalf("%d ops", len(r.ops(t)))
		}
	})
	// A failed read under the gate, before a refusal would be recorded, is
	// an error, and records nothing.
	t.Run("failed read before a refusal", func(t *testing.T) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		id := previewID(t, r)
		r.elapse(rheaApprovalTTL + time.Second)
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaOpsFailsAfter, r.rig.db.rheaOpsFails = 1, 1
		r.rig.db.rheaMtx.Unlock()
		if op, err := c.RheaSupplyExecute(id, RheaPW(tPW)); op != nil || err == nil || RheaRefusal(err) {
			t.Fatalf("execute with a failed read: %+v, %v", op, err)
		}
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaOpsFailsAfter, r.rig.db.rheaOpsFails = 1, 1
		r.rig.db.rheaMtx.Unlock()
		if op, err := c.RheaSettle(id); op != nil || err == nil || RheaRefusal(err) {
			t.Fatalf("settle with a failed read: %+v, %v", op, err)
		}
		// Read again, the old approval is refused.
		if _, err := c.RheaSupplyExecute(id, RheaPW(tPW)); !errorHasCode(err, rheaPreviewAgainErr) {
			t.Fatalf("execute after the read: %v", err)
		}
	})
	t.Run("failed read", func(t *testing.T) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		id := previewID(t, r)
		r.rig.db.rheaMtx.Lock()
		r.rig.db.rheaOpsFails = 1
		r.rig.db.rheaMtx.Unlock()
		if op, err := c.RheaSettle(id); op != nil || err == nil || RheaRefusal(err) {
			t.Fatalf("settle with a failed read: %+v, %v", op, err)
		}
		// The transfer stayed open.
		if op, err := c.RheaSupplyExecute(id, RheaPW(tPW)); err != nil || op == nil {
			t.Fatalf("execute: %+v, %v", op, err)
		}
	})
}

// TestRheaApprovalEnds refuses an approval that can no longer start
// anything, with "preview again", and keeps the refusal as the final
// answer for its previewID: one unknown to this process (as after a
// restart with no stored operation), too old, made before the last login,
// older than an operation stored since, or used for another kind. A lost
// session or a wrong password is not a refusal and leaves the approval as
// it was.
func TestRheaApprovalEnds(t *testing.T) {
	r := newSupplyRig(t, false)
	c := r.rig.core
	preview := func() string {
		t.Helper()
		pv, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
		if err != nil {
			t.Fatalf("RheaSupplyPreview: %v", err)
		}
		return pv.PreviewID
	}
	refused := func(what, id string) {
		t.Helper()
		_, err := c.RheaSupplyExecute(id, RheaPW(tPW))
		wantRefusal(t, what, err, rheaPreviewAgainErr)
		// Final: asked again, it is the same refusal.
		_, again := c.RheaSupplyExecute(id, RheaPW(tPW))
		wantRefusal(t, what+", again", again, rheaPreviewAgainErr)
	}

	refused("unknown", "0123456789abcdef")

	// The process that made it ended with no operation stored for it.
	id := preview()
	r.eng.gate = rheaGate{}
	refused("earlier process", id)

	id = preview()
	r.elapse(rheaApprovalTTL + time.Second)
	refused("too old", id)

	// A lost session is an error, and the approval outlives it.
	id = preview()
	login := c.rheaIDs.Load()
	c.rheaIDs.Store(nil)
	if _, err := c.RheaSupplyExecute(id, RheaPW(tPW)); err == nil || RheaRefusal(err) {
		t.Fatalf("logged out: %v", err)
	}
	// A new login ends it.
	ids := append([]rheaIdentity(nil), *login...)
	c.rheaIDs.Store(&ids)
	refused("before a login", id)

	// A wrong password is an error, and the right one then works.
	cc := &copyCrypter{}
	c.reCrypter = func(pw []byte, _ []byte) (encrypt.Crypter, error) {
		if string(pw) == "wrong" {
			return nil, errors.New("bad password")
		}
		return cc, nil
	}
	id = preview()
	if _, err := c.RheaSupplyExecute(id, RheaPW([]byte("wrong"))); err == nil || RheaRefusal(err) {
		t.Fatalf("wrong password: %v", err)
	}
	if len(r.ops(t)) != 0 {
		t.Fatalf("a wrong password stored an operation")
	}
	op, err := c.RheaSupplyExecute(id, RheaPW(tPW))
	if err != nil || op == nil {
		t.Fatalf("right password after a wrong one: %v", err)
	}

	// An operation stored after the preview ends it, though none was
	// stored with it.
	idA, idB := preview(), preview()
	if _, err := c.RheaSupplyExecute(idB, RheaPW(tPW)); err != nil {
		t.Fatalf("supply B: %v", err)
	}
	refused("older than a stored operation", idA)

	// Another kind's execute refuses and ends it.
	id = preview()
	_, err = c.RheaWithdrawExecute(id, RheaPW(tPW))
	wantRefusal(t, "another kind", err, rheaPreviewAgainErr)
	refused("after another kind", id)

	if got := len(r.ops(t)); got != 2 {
		t.Fatalf("%d operations, want 2", got)
	}
}

// TestRheaPasswordLast reads the password only once a call is admitted: a
// stored operation, an answer already given, the wait for the same
// previewID and the refusal of an ended approval all come without it. So a
// repeat without a password gets its final answer within the approval's
// life.
func TestRheaPasswordLast(t *testing.T) {
	r := newSupplyRig(t, false)
	c := r.rig.core
	preview := func() string {
		t.Helper()
		pv, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
		if err != nil {
			t.Fatalf("RheaSupplyPreview: %v", err)
		}
		return pv.PreviewID
	}
	unasked := func(what string) RheaPassword {
		return func() ([]byte, error) {
			t.Errorf("%s: password read", what)
			return nil, errors.New("no password")
		}
	}
	none := func() ([]byte, error) { return nil, errors.New("password required") }

	// An ended approval is refused without a password.
	id := preview()
	r.elapse(rheaApprovalTTL + time.Second)
	_, err := c.RheaSupplyExecute(id, unasked("ended"))
	wantRefusal(t, "ended", err, rheaPreviewAgainErr)

	// A call with a wrong password whose answer was lost, repeated without
	// one: each repeat is a password error until the approval ends, then
	// the refusal comes without a password.
	cc := &copyCrypter{}
	c.reCrypter = func(pw []byte, _ []byte) (encrypt.Crypter, error) {
		if string(pw) == "wrong" {
			return nil, errors.New("bad password")
		}
		return cc, nil
	}
	id = preview()
	if _, err := c.RheaSupplyExecute(id, RheaPW([]byte("wrong"))); err == nil || RheaRefusal(err) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := c.RheaSupplyExecute(id, none); err == nil || RheaRefusal(err) {
		t.Fatalf("repeat without a password: %v", err)
	}
	r.elapse(rheaApprovalTTL + time.Second)
	_, err = c.RheaSupplyExecute(id, unasked("lost wrong password"))
	wantRefusal(t, "lost wrong password", err, rheaPreviewAgainErr)
	if n := len(r.ops(t)); n != 0 {
		t.Fatalf("%d operations after password errors", n)
	}

	// A repeat while the original is being prepared waits for it and gets
	// its operation without a password, as does one after it.
	id = preview()
	admitted, release := make(chan struct{}), make(chan struct{})
	held := func() ([]byte, error) {
		close(admitted)
		<-release
		return tPW, nil
	}
	type answer struct {
		op  *RheaOp
		err error
	}
	first, repeat := make(chan answer, 1), make(chan answer, 1)
	go func() {
		op, err := c.RheaSupplyExecute(id, held)
		first <- answer{op, err}
	}()
	<-admitted
	go func() {
		op, err := c.RheaSupplyExecute(id, unasked("repeat while preparing"))
		repeat <- answer{op, err}
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case a := <-repeat:
		t.Fatalf("repeat answered before the original: %+v, %v", a.op, a.err)
	default:
	}
	close(release)
	a, b := <-first, <-repeat
	if a.err != nil || b.err != nil || a.op == nil || b.op == nil || a.op.ID != b.op.ID {
		t.Fatalf("original %+v, %v; repeat %+v, %v", a.op, a.err, b.op, b.err)
	}
	if op, err := c.RheaSupplyExecute(id, unasked("after")); err != nil || op == nil || op.ID != a.op.ID {
		t.Fatalf("after: %+v, %v", op, err)
	}
	if n := len(r.ops(t)); n != 1 {
		t.Fatalf("%d operations", n)
	}
}

// TestRheaPreviewListsOps lists in a preview every unfinished operation
// and those of its kind from the last 24 hours, whatever their outcome,
// newest first. A supply whose answer was lost and that then ended is
// shown to an identical preview made after a reload, and the approval
// made with the list holds while no operation is stored after it.
func TestRheaPreviewListsOps(t *testing.T) {
	r := newSupplyRig(t, false)
	c := r.rig.core
	now := time.Now()
	store := func(id, kind, state string, age time.Duration) {
		t.Helper()
		op := &RheaOp{ID: id, Kind: kind, State: state, TokenID: usdtToken, AccountManager: rhea.Mainnet.AccountManager,
			CreatedAt: now.Add(-age)}
		// A sweep to the wallet has a leg; one into supply has none.
		if kind == db.RheaOpSupply || id == "recent-sweep-out" {
			op.Leg = &db.RheaLeg{DepositAddress: "addr-" + id, Status: state}
		}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
	}
	store("old-supply", db.RheaOpSupply, intents.StatusRefunded, 25*time.Hour)
	store("recent-supply", db.RheaOpSupply, db.RheaStateSupplied, 3*time.Hour)
	store("recent-sweep-out", db.RheaOpSweep, db.RheaStateExecFailed, time.Hour)
	store("recent-withdraw", db.RheaOpWithdraw, db.RheaStateWithdrawn, time.Hour)
	store("recent-sweep-in", db.RheaOpSweep, db.RheaStateExecFailed, 2*time.Hour)

	// The list goes by direction: unlent money lent goes into the pool, as
	// a supply does; withdrawals and unlent money sent go the other way.
	pv, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Ops) != 2 || pv.Ops[0].ID != "recent-sweep-in" || pv.Ops[1].ID != "recent-supply" || pv.Preparing {
		t.Fatalf("listed %+v, preparing %v", pv.Ops, pv.Preparing)
	}
	if pv.Ops[0].Direction != db.RheaIntoPool || pv.Ops[1].Direction != db.RheaIntoPool {
		t.Fatalf("directions %q, %q", pv.Ops[0].Direction, pv.Ops[1].Direction)
	}
	if stored, _ := r.rig.db.RheaOps(); len(stored) == 0 || stored[0].Direction != "" {
		t.Fatalf("direction stored")
	}
	// The listed operations carry their outcome for display, and the
	// stored one is left without it.
	if pv.Ops[1].Outcome != db.RheaOutcomeDone {
		t.Fatalf("listed outcome %q", pv.Ops[1].Outcome)
	}
	if stored, _ := r.rig.db.RheaOps(); len(stored) == 0 || stored[0].Outcome != "" {
		t.Fatalf("display figures stored")
	}

	// A supply goes through, its answer is lost, it ends, and the dialog
	// reloads: the identical preview shows it first.
	op, err := c.RheaSupplyExecute(pv.PreviewID, RheaPW(tPW))
	if err != nil {
		t.Fatal(err)
	}
	if op.Outcome != db.RheaOutcomeActive {
		t.Fatalf("executed outcome %q", op.Outcome)
	}
	if again, err := c.RheaOpByPreview(pv.PreviewID); err != nil || again.Outcome != db.RheaOutcomeActive {
		t.Fatalf("looked up: %+v, %v", again, err)
	}
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.State, o.Leg.Status = db.RheaStateSupplied, intents.StatusSuccess
		return true
	}); err != nil {
		t.Fatal(err)
	}
	pv2, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(pv2.Ops) != 3 || pv2.Ops[0].ID != op.ID || pv2.Ops[0].State != db.RheaStateSupplied || pv2.Ops[2].ID != "recent-supply" {
		t.Fatalf("after a lost answer: %+v", pv2.Ops)
	}
	if op2, err := c.RheaSupplyExecute(pv2.PreviewID, RheaPW(tPW)); err != nil || op2.ID == op.ID {
		t.Fatalf("the second supply, approved with the first in view: %+v, %v", op2, err)
	}

	// An unfinished operation of another kind is listed too.
	store("pending-sweep", db.RheaOpSweep, db.RheaStateSubmitted, 10*time.Minute)
	pv3, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	var sawSweep bool
	for _, o := range pv3.Ops {
		sawSweep = sawSweep || o.ID == "pending-sweep"
	}
	if !sawSweep {
		t.Fatalf("unfinished sweep not listed: %+v", pv3.Ops)
	}
}

// TestRheaPreviewWhileStoring stores an operation while a preview waits
// for its quote. The preview's list and approval come from one state of
// the operations, taken after the quote: the list shows the operation and
// the approval holds. A preview whose list was taken before the operation
// was stored is refused.
func TestRheaPreviewWhileStoring(t *testing.T) {
	r := newSupplyRig(t, false)
	c := r.rig.core
	before, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	other, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 200_000)
	if err != nil {
		t.Fatal(err)
	}
	// The next quote request, the preview's, waits while the other
	// supply is stored.
	var stored *RheaOp
	r.eng.beforeApprove = func() {
		r.eng.beforeApprove = nil
		if stored, err = c.RheaSupplyExecute(other.PreviewID, RheaPW(tPW)); err != nil {
			t.Errorf("supply during the preview: %v", err)
		}
	}
	during, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
	if err != nil || stored == nil {
		t.Fatalf("preview: %v", err)
	}
	if len(during.Ops) != 1 || during.Ops[0].ID != stored.ID {
		t.Fatalf("the preview doesn't list the stored supply: %+v", during.Ops)
	}
	_, err = c.RheaSupplyExecute(before.PreviewID, RheaPW(tPW))
	wantRefusal(t, "listed before", err, rheaPreviewAgainErr)
	if op, err := c.RheaSupplyExecute(during.PreviewID, RheaPW(tPW)); err != nil || op == nil {
		t.Fatalf("listed after: %v", err)
	}
}

// TestRheaSupplyRefusalCodes pins the refusal codes of a supply execute.
// Every refusal leaves no operation and sends nothing.
func TestRheaSupplyRefusalCodes(t *testing.T) {
	for _, tt := range []struct {
		name     string
		creating bool
		set      func(*supplyRig, *rheaSupplyArgs)
		code     int
	}{
		{"account state changed", true, func(_ *supplyRig, a *rheaSupplyArgs) { a.creating = false }, rheaPreviewAgainErr},
		{"creation fee rose", true, func(_ *supplyRig, a *rheaSupplyArgs) { a.maxCreationFee = "599999" }, rheaPreviewAgainErr},
		{"delivery fell", false, func(_ *supplyRig, a *rheaSupplyArgs) { a.minDelivered = "4950001" }, rheaPreviewAgainErr},
		{"another input amount", false, func(r *supplyRig, _ *rheaSupplyArgs) { r.mock.committedIn = "99999" }, rheaPreviewAgainErr},
		{"deposit fee rose", false, func(r *supplyRig, a *rheaSupplyArgs) {
			r.wallet.estFee = 126
			a.fee = &RheaNetworkFee{AssetID: 0, Amount: 100}
		}, rheaPreviewAgainErr},
		{"balance short", false, func(r *supplyRig, _ *rheaSupplyArgs) {
			r.wallet.estFee = 1
			r.wallet.bal.Available = 100_000
		}, rheaPreviewAgainErr},
		{"below the creation minimum", true, func(r *supplyRig, _ *rheaSupplyArgs) { r.mock.setQuote("5500000", "4999999") }, rheaAmountTooSmallErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newSupplyRig(t, tt.creating)
			c := r.rig.core
			a := &rheaSupplyArgs{tokenID: usdtToken, atoms: 100_000, minDelivered: "4950000", creating: tt.creating}
			if tt.creating {
				r.mock.setQuote("5500000", "5445000")
				a.minDelivered, a.maxCreationFee = "5445000", "600000"
			}
			tt.set(r, a)
			id, err := testApprove(c, db.RheaOpSupply, func(ap *rheaApproval) { ap.supply = a })
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.RheaSupplyExecute(id, RheaPW(tPW))
			wantRefusal(t, tt.name, err, tt.code)
			if len(r.ops(t)) != 0 || r.mock.submitted != 0 || r.wallet.sendCoin.val != 0 {
				t.Fatalf("refused supply left %d ops, %d deposits", len(r.ops(t)), r.mock.submitted)
			}
			// The refusal is final for the previewID: asked again once
			// nothing would refuse it, it starts nothing.
			r.mock.committedIn, r.wallet.estFee, r.wallet.bal.Available = "", 0, 1e10
			r.mock.setQuote("5500000", "5445000")
			*a = rheaSupplyArgs{tokenID: usdtToken, atoms: 100_000, minDelivered: "4950000", creating: tt.creating,
				maxCreationFee: "600000"}
			_, err = c.RheaSupplyExecute(id, RheaPW(tPW))
			wantRefusal(t, tt.name+", again", err, tt.code)
			if len(r.ops(t)) != 0 {
				t.Fatalf("a refused previewID stored an operation")
			}
		})
	}
	// A fee within a quarter of the one shown is accepted.
	r := newSupplyRig(t, false)
	r.wallet.estFee = 125
	id, err := testApprove(r.rig.core, db.RheaOpSupply, func(ap *rheaApproval) {
		ap.supply = &rheaSupplyArgs{tokenID: usdtToken, atoms: 100_000, minDelivered: "4950000",
			fee: &RheaNetworkFee{AssetID: 0, Amount: 100}}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.rig.core.RheaSupplyExecute(id, RheaPW(tPW)); err != nil {
		t.Fatalf("fee within a quarter: %v", err)
	}
}

// TestRheaSupplyDepositFeeRate checks the deposit fee at the rate the
// send then uses, refuses a preview that showed no fee, and refuses a
// deposit address the wallet doesn't accept. Every refusal stores and
// sends nothing.
func TestRheaSupplyDepositFeeRate(t *testing.T) {
	refused := func(t *testing.T, r *supplyRig, id string) {
		t.Helper()
		_, err := r.rig.core.RheaSupplyExecute(id, RheaPW(tPW))
		wantRefusal(t, "execute", err, rheaPreviewAgainErr)
		if len(r.ops(t)) != 0 || r.mock.submitted != 0 || r.wallet.sendCoin.val != 0 {
			t.Fatalf("refused supply left %d ops, %d submitted, %d sent", len(r.ops(t)), r.mock.submitted, r.wallet.sendCoin.val)
		}
	}
	preview := func(t *testing.T, r *supplyRig) *RheaSupplyPreview {
		t.Helper()
		pv, err := r.rig.core.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
		if err != nil {
			t.Fatalf("RheaSupplyPreview: %v", err)
		}
		return pv
	}

	// A UTXO wallet prices its deposit at a fee rate.
	utxoRig := func(t *testing.T) *supplyRig {
		r := newSupplyRig(t, false)
		r.wallet.info.BlockchainClass = asset.BlockchainClassUTXO
		r.wallet.feeRate, r.wallet.estFeePerRate = 100, 100
		return r
	}
	t.Run("rate moves between reads", func(t *testing.T) {
		r := utxoRig(t)
		pv := preview(t, r)
		if pv.NetworkFee == nil || pv.NetworkFee.Amount != 10_000 {
			t.Fatalf("preview fee %+v", pv.NetworkFee)
		}
		// The execute's first read picks 150, half again the rate shown;
		// later reads give 100 again. The fee checked is the one at 150.
		r.wallet.feeRateSeq, r.wallet.estRates = []uint64{150}, nil
		refused(t, r, pv.PreviewID)
		for _, rate := range r.wallet.estRates {
			if rate != 150 {
				t.Fatalf("estimates at %v, want only the rate picked", r.wallet.estRates)
			}
		}
		// A rate that holds is sent at the rate checked.
		r = utxoRig(t)
		pv = preview(t, r)
		if op, err := r.rig.core.RheaSupplyExecute(pv.PreviewID, RheaPW(tPW)); err != nil || op == nil || r.wallet.sendFeeSuggestion != 100 {
			t.Fatalf("execute %+v, %v, sent at %d", op, err, r.wallet.sendFeeSuggestion)
		}
	})

	t.Run("no fee shown", func(t *testing.T) {
		r := newSupplyRig(t, false)
		eng, err := r.rig.core.rheaEngine()
		if err != nil {
			t.Fatal(err)
		}
		id, _, err := r.rig.core.approve(eng, db.RheaOpSupply, db.RheaIntoPool, func(ap *rheaApproval) {
			ap.supply = &rheaSupplyArgs{tokenID: usdtToken, atoms: 100_000, minDelivered: "4950000"}
		})
		if err != nil {
			t.Fatal(err)
		}
		refused(t, r, id)
	})

	t.Run("address not accepted", func(t *testing.T) {
		r := newSupplyRig(t, false)
		r.wallet.estFee = 100
		pv := preview(t, r)
		r.wallet.estAddrInvalid = true
		refused(t, r, pv.PreviewID)
	})

	// An estimate that fails for the balance is asked again without an
	// address: the fee is shown, flagged short, and execute refuses it.
	t.Run("fee coin short", func(t *testing.T) {
		r := newSupplyRig(t, false)
		r.wallet.info.BlockchainClass = asset.BlockchainClassEVM
		r.wallet.estFee, r.wallet.estAddrErr = 100, errors.New("available funds cannot cover the max fee")
		r.wallet.bal.Available = 100_050
		pv := preview(t, r)
		if pv.NetworkFee == nil || pv.NetworkFee.Amount != 100 || !pv.FeeShort || pv.PreviewID == "" {
			t.Fatalf("short preview: fee %+v, short %v", pv.NetworkFee, pv.FeeShort)
		}
		refused(t, r, pv.PreviewID)
		// Enough of it: the fee is the same, and not short.
		r.wallet.bal.Available = 100_100
		if pv := preview(t, r); pv.NetworkFee == nil || pv.FeeShort {
			t.Fatalf("covered preview: fee %+v, short %v", pv.NetworkFee, pv.FeeShort)
		}
		// A balance that can't be read says nothing of a shortfall: no fee.
		r.wallet.bal.Available, r.wallet.balErr = 100_050, errors.New("balance unreadable")
		if pv := preview(t, r); pv.NetworkFee != nil || pv.FeeShort {
			t.Fatalf("unreadable balance: fee %+v, short %v", pv.NetworkFee, pv.FeeShort)
		}
		r.wallet.balErr = nil
		// No estimate either way: no fee, and not short.
		r.wallet.estFeeErr = errors.New("no estimate")
		if pv := preview(t, r); pv.NetworkFee != nil || pv.FeeShort {
			t.Fatalf("no estimate: fee %+v, short %v", pv.NetworkFee, pv.FeeShort)
		}
	})

	// Off the EVM networks the estimate without an address isn't the whole
	// cost: a balance between Solana's plain fee and the fee with a new
	// token account gives no fee, not the plain one, and execute refuses
	// the deposit once its own estimate fails.
	t.Run("new account not covered", func(t *testing.T) {
		r := newSupplyRig(t, false)
		r.wallet.estChecksBalance = true
		r.wallet.estFee, r.wallet.estAddrExtra = 5_000, 2_039_280
		r.wallet.bal.Available = 100_000 + 5_000 + 1_000_000
		pv := preview(t, r)
		if pv.NetworkFee != nil || pv.FeeShort {
			t.Fatalf("short of the account: fee %+v, short %v", pv.NetworkFee, pv.FeeShort)
		}
		// Enough for both: the whole fee.
		r.wallet.bal.Available = 100_000 + 5_000 + 2_039_280
		pv = preview(t, r)
		if pv.NetworkFee == nil || pv.NetworkFee.Amount != 2_044_280 || pv.FeeShort {
			t.Fatalf("covered: fee %+v, short %v", pv.NetworkFee, pv.FeeShort)
		}
		// The balance drops before execute: refused, nothing stored or sent.
		r.wallet.bal.Available = 100_000 + 5_000 + 1_000_000
		refused(t, r, pv.PreviewID)
		if len(r.ops(t)) != 0 || r.mock.submitted != 0 {
			t.Fatalf("%d ops, %d deposits", len(r.ops(t)), r.mock.submitted)
		}
	})

	// The preview's stand-in address isn't checked.
	t.Run("stand-in address", func(t *testing.T) {
		r := newSupplyRig(t, false)
		r.wallet.estFee, r.wallet.estAddrInvalid = 100, true
		if pv := preview(t, r); pv.NetworkFee == nil {
			t.Fatal("no fee for the stand-in address")
		}
	})
}

// TestDepositFeeRose pins the tolerance for a deposit fee above the one
// shown: up to a quarter more, or up to $0.10 more. An unknown dollar rise
// counts as more.
func TestDepositFeeRose(t *testing.T) {
	for _, tt := range []struct {
		shown, fee uint64
		usd        float64
		rose       bool
	}{
		{100, 100, 0, false},
		{100, 125, 0, false},
		{100, 126, 0, true},
		{100, 126, 0.10, false},
		{100, 126, 0.11, true},
		{100, 90, 0, false},
		{0, 1, 0.01, false},
		{0, 1, 0, true},
	} {
		if got := depositFeeRose(tt.shown, tt.fee, tt.usd); got != tt.rose {
			t.Fatalf("shown %d, fee %d, $%v: rose %v, want %v", tt.shown, tt.fee, tt.usd, got, tt.rose)
		}
	}
}

// TestRheaWithdrawRefusalCodes pins the refusal codes of a withdrawal and a
// sweep execute. Every refusal leaves no operation and submits nothing.
func TestRheaWithdrawRefusalCodes(t *testing.T) {
	for _, tt := range []struct {
		name string
		rig  func(*testing.T) *withdrawRig
		args func() *rheaApproval
		code int
	}{
		{"withdraw: output fell", newWithdrawRig, func() *rheaApproval {
			return &rheaApproval{withdraw: &rheaWithdrawArgs{tokenID: usdcTokenForTest, amount: "1000000", minAtomsOut: 4950001, maxFee: "4750"}}
		}, rheaPreviewAgainErr},
		{"withdraw: fee rose", newWithdrawRig, func() *rheaApproval {
			return &rheaApproval{withdraw: &rheaWithdrawArgs{tokenID: usdcTokenForTest, amount: "1000000", minAtomsOut: 4950000, maxFee: "1"}}
		}, rheaPreviewAgainErr},
		{"withdraw: more than can be withdrawn", newWithdrawRig, func() *rheaApproval {
			return &rheaApproval{withdraw: &rheaWithdrawArgs{tokenID: usdcTokenForTest, amount: "100000000000", gross: true, minAtomsOut: 4950000, maxFee: "4750"}}
		}, rheaPreviewAgainErr},
		{"withdraw: doesn't cover the fee", newWithdrawRig, func() *rheaApproval {
			return &rheaApproval{withdraw: &rheaWithdrawArgs{tokenID: usdcTokenForTest, amount: "4750", gross: true, minAtomsOut: 1, maxFee: "4750"}}
		}, rheaAmountTooSmallErr},
		{"withdraw: fee over 2%", newWithdrawRig, func() *rheaApproval {
			return &rheaApproval{withdraw: &rheaWithdrawArgs{tokenID: usdcTokenForTest, amount: "200000", minAtomsOut: 1, maxFee: "4750"}}
		}, rheaAmountTooSmallErr},
		{"sweep: fee rose", newSweepRig, func() *rheaApproval {
			return &rheaApproval{sweep: &rheaSweepArgs{tokenID: usdcTokenForTest, destAssetID: sweepDest(), amount: "1000000", minAtomsOut: 4950000, maxFee: "1"}}
		}, rheaPreviewAgainErr},
		{"sweep: output fell", newSweepRig, func() *rheaApproval {
			return &rheaApproval{sweep: &rheaSweepArgs{tokenID: usdcTokenForTest, destAssetID: sweepDest(), amount: "1000000", minAtomsOut: 4950001, maxFee: sweepOutFee}}
		}, rheaPreviewAgainErr},
		{"sweep: more than the balance", newSweepRig, func() *rheaApproval {
			return &rheaApproval{sweep: &rheaSweepArgs{tokenID: usdcTokenForTest, destAssetID: sweepDest(), amount: "1000001", minAtomsOut: 4950000, maxFee: sweepOutFee}}
		}, rheaPreviewAgainErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.rig(t)
			c := r.rig.core
			want := tt.args()
			kind := db.RheaOpWithdraw
			execute := c.RheaWithdrawExecute
			if want.sweep != nil {
				kind, execute = db.RheaOpSweep, c.RheaSweepExecute
			}
			id, err := testApprove(c, kind, func(ap *rheaApproval) { ap.withdraw, ap.sweep = want.withdraw, want.sweep })
			if err != nil {
				t.Fatal(err)
			}
			_, err = execute(id, RheaPW(tPW))
			wantRefusal(t, tt.name, err, tt.code)
			r.sub.mtx.Lock()
			submitted := len(r.sub.submitted)
			r.sub.mtx.Unlock()
			if len(r.ops(t)) != 0 || submitted != 0 {
				t.Fatalf("refused: %d ops, %d submitted", len(r.ops(t)), submitted)
			}
		})
	}
}

// TestRheaWithdrawPreviewApproval approves a withdrawal preview's gross
// amount: execute withdraws exactly what the preview showed, the amount
// lowered to what can be withdrawn now included, and refuses once less
// can be withdrawn.
func TestRheaWithdrawPreviewApproval(t *testing.T) {
	r := newWithdrawRig(t)
	c := r.rig.core
	pv, err := c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "100000000000")
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Lowered || pv.LoweredBy != RheaLoweredByBalance || pv.Gross != pv.MaxGross || pv.AmountInUSD == "" {
		t.Fatalf("lowered preview: %+v", pv)
	}
	op, err := c.RheaWithdrawExecute(pv.PreviewID, RheaPW(tPW))
	if err != nil {
		t.Fatal(err)
	}
	if op.Amount != pv.Amount || op.Fee != pv.Fee {
		t.Fatalf("withdrew %s (fee %s), previewed %s (fee %s)", op.Amount, op.Fee, pv.Amount, pv.Fee)
	}
}

// TestRheaSupplySendFailsAfterStore stores a supply whose deposit send
// then fails: the answer is the operation, with the failure recorded, and
// asking again sends nothing. With no transaction ID the deposit may still
// have gone out, so past the end of its quote the supply is followed, its
// expiry inferred: a later report of the deposit supersedes it, also after
// a restart that spent the whole correction window offline, where the
// status is read before the supply is given up. With no report ever, it
// ends unconfirmed, not unsent.
func TestRheaSupplySendFailsAfterStore(t *testing.T) {
	failed := func(t *testing.T) (*supplyRig, *RheaOp) {
		r := newSupplyRig(t, false)
		c := r.rig.core
		pv, err := c.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
		if err != nil {
			t.Fatal(err)
		}
		r.wallet.sendErr = errors.New("broadcast failed")
		op, err := c.RheaSupplyExecute(pv.PreviewID, RheaPW(tPW))
		if err != nil || op == nil || op.State != IntentsStateQuoted || !strings.Contains(op.Leg.SendError, "broadcast failed") {
			t.Fatalf("failed send: %+v, %v", op, err)
		}
		// Asked again, with a send that would now succeed: the same
		// operation, and nothing sent.
		r.wallet.sendErr = nil
		again, err := c.RheaSupplyExecute(pv.PreviewID, RheaPW(tPW))
		if err != nil || again.ID != op.ID || r.mock.submitted != 0 || len(r.ops(t)) != 1 {
			t.Fatalf("again: %+v, %v, %d deposits", again, err, r.mock.submitted)
		}
		// Past the end of the quote, the expiry is inferred and followed,
		// and announced as being checked.
		drainNotes(r.notes)
		r.elapse(time.Hour + intentsExpiryGrace + time.Minute)
		r.eng.pollOps(tCtx)
		got := r.op(t, op.ID)
		if got.State != IntentsStateExpired || !got.Leg.Inferred || !got.Active() || got.Leg.Unconfirmed {
			t.Fatalf("past the quote: %+v", got)
		}
		wantNoteSubjects(t, "past the quote", r.notes, "Checking on supply")
		return r, got
	}

	t.Run("reported", func(t *testing.T) {
		r, op := failed(t)
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
		r.eng.pollOps(tCtx)
		if got := r.op(t, op.ID); got.State != intents.StatusProcessing || got.Leg.Inferred {
			t.Fatalf("processing: %+v", got)
		}
		r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess)
		r.eng.pollOps(tCtx)
		if got := r.op(t, op.ID); !supplyAttributing(got) {
			t.Fatalf("delivered: %+v", got)
		}
	})
	t.Run("reported after a restart", func(t *testing.T) {
		r, op := failed(t)
		r.restart()
		r.elapse(intentsInferredHorizon)
		r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess)
		r.eng.pollOps(tCtx)
		if got := r.op(t, op.ID); !supplyAttributing(got) {
			t.Fatalf("delivered after a restart: %+v", got)
		}
	})
	t.Run("never reported", func(t *testing.T) {
		r, op := failed(t)
		r.restart()
		r.elapse(intentsInferredHorizon)
		r.eng.pollOps(tCtx)
		got := r.op(t, op.ID)
		if got.State != IntentsStateExpired || got.Leg.Inferred || got.Active() || !got.Leg.Unconfirmed {
			t.Fatalf("never reported: %+v", got)
		}
		wantNoteSubjects(t, "never reported", r.notes, "Supply couldn't be confirmed")
	})
}

// drainNotes discards the notes received so far.
func drainNotes(ch chan Notification) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// wantNoteSubjects checks the lending operation notes received so far
// against subjects, in order.
func wantNoteSubjects(t *testing.T, what string, ch chan Notification, subjects ...string) {
	t.Helper()
	var got []string
	for {
		select {
		case n := <-ch:
			if n.Type() == NoteTypeRheaOp {
				got = append(got, n.Subject())
			}
			continue
		default:
		}
		break
	}
	if !slices.Equal(got, subjects) {
		t.Fatalf("%s: notes %q, want %q", what, got, subjects)
	}
}

// TestRheaPreviewFigures pins the figures previews add for the check step:
// Caribou's own fee entry, the deposit's network fee, and the quote's
// dollar values for a withdrawal and a sweep. Their quotes carry no
// application fee, so they name no Caribou part.
func TestRheaPreviewFigures(t *testing.T) {
	r := newSupplyRig(t, false)
	r.wallet.estFee = 1234
	pv, err := r.rig.core.RheaSupplyPreview(tCtx, 0, usdtToken, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	// 20 bps of 100000 atoms and of the quote's $6.
	if f := pv.CaribouFee; f == nil || f.Bps != intents.DefaultAppFeeBps || f.Amount != "200" || f.USD != "0.0120" {
		t.Fatalf("Caribou fee %+v", f)
	}
	if f := pv.NetworkFee; f == nil || f.AssetID != 0 || f.Amount != 1234 {
		t.Fatalf("network fee %+v", f)
	}
	if pv.PreviewID == "" || pv.Ops == nil {
		t.Fatalf("approval %q, ops %v", pv.PreviewID, pv.Ops)
	}
	// A live quote rewrites the entries: the service's own, and
	// Caribou's at half the configured fee. Only Caribou's is its part,
	// and the service's alone is none.
	amountIn := big.NewInt(2_500_000_000)
	service := intents.AppFee{Recipient: "service.near", Fee: 10}
	if f := caribouAppFee([]intents.AppFee{service}, amountIn, "2500"); f != nil {
		t.Fatalf("the service's entry taken as Caribou's: %+v", f)
	}
	both := []intents.AppFee{service, {Recipient: intentsFeeRecipient, Fee: 10}}
	if f := caribouAppFee(both, amountIn, "2500"); f == nil || f.Bps != 10 || f.Amount != "2500000" || f.USD != "2.5000" {
		t.Fatalf("Caribou's entry beside the service's: %+v", f)
	}

	w := newWithdrawRig(t)
	wpv, err := w.rig.core.RheaWithdrawPreview(tCtx, usdcTokenForTest, 0, "1000000")
	if err != nil {
		t.Fatal(err)
	}
	if wpv.AmountInUSD != "6" || wpv.AmountOutUSD != "5" || wpv.CaribouFee != nil || wpv.PreviewID == "" {
		t.Fatalf("withdraw preview %+v", wpv)
	}
	s := newSweepRig(t)
	spv, err := s.rig.core.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
	if err != nil {
		t.Fatal(err)
	}
	if spv.AmountInUSD != "6" || spv.AmountOutUSD != "5" || spv.CaribouFee != nil || spv.FeeUSD == "" || spv.PreviewID == "" {
		t.Fatalf("sweep preview %+v", spv)
	}
}

// TestRheaRefusalCodeValues pins the lending codes the API gives, which
// the client mirrors (shared/src/addMoney.ts).
func TestRheaRefusalCodeValues(t *testing.T) {
	if RheaPreviewAgainCode != 40 || RheaAmountTooSmallCode != 41 || RheaBusyCode != 42 || RheaWrongPasswordCode != 43 {
		t.Fatalf("lending codes %d, %d, %d, %d", RheaPreviewAgainCode, RheaAmountTooSmallCode, RheaBusyCode, RheaWrongPasswordCode)
	}
	if RheaRefusal(NewRheaError(RheaWrongPasswordCode, "incorrect password")) {
		t.Fatal("a wrong password is a refusal")
	}
}

// pwExecute adapts an execute method to a known password.
func pwExecute(execute func(*Core, string, RheaPassword) (*RheaOp, error)) func(*Core, []byte, string) (*RheaOp, error) {
	return func(c *Core, pw []byte, id string) (*RheaOp, error) {
		return execute(c, id, RheaPW(pw))
	}
}

// TestRheaTakeOutPreviewListsByDirection checks that a withdrawal's and a
// sweep's check step list the recent operations of their direction: a
// withdrawal and a sweep to the wallet list withdrawals and sweeps out, a
// sweep into supply lists supplies and sweeps in.
func TestRheaTakeOutPreviewListsByDirection(t *testing.T) {
	r := newSweepRig(t)
	c := r.rig.core
	now := time.Now()
	for i, s := range []struct {
		id, kind, state string
		leg             bool
	}{
		{"supply", db.RheaOpSupply, db.RheaStateSupplied, true},
		{"sweep-in", db.RheaOpSweep, db.RheaStateNotExecuted, false},
		{"withdraw", db.RheaOpWithdraw, db.RheaStateWithdrawn, true},
		{"sweep-out", db.RheaOpSweep, db.RheaStateWithdrawnFromAccount, true},
	} {
		op := &RheaOp{ID: s.id, Kind: s.kind, State: s.state, TokenID: usdcTokenForTest, MCA: rheaTestMCA,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: now.Add(-time.Duration(i+1) * time.Hour)}
		if s.leg {
			op.Leg = &db.RheaLeg{DepositAddress: "addr-" + s.id, Status: intents.StatusSuccess}
		}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(ops []*RheaOp) []string {
		var out []string
		for _, op := range ops {
			out = append(out, op.ID+":"+op.Direction)
		}
		return out
	}
	out := []string{"withdraw:" + db.RheaToWallet, "sweep-out:" + db.RheaToWallet}
	wpv, err := c.RheaWithdrawGrossPreview(tCtx, usdcTokenForTest, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(wpv.Ops); !slices.Equal(got, out) {
		t.Fatalf("withdrawal lists %v", got)
	}
	spv, err := c.RheaSweepPreview(tCtx, usdcTokenForTest, sweepDest(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(spv.Ops); !slices.Equal(got, out) {
		t.Fatalf("sweep out lists %v", got)
	}
	if spv, err = c.RheaSweepPreview(tCtx, usdcTokenForTest, nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := ids(spv.Ops); !slices.Equal(got, []string{"supply:" + db.RheaIntoPool, "sweep-in:" + db.RheaIntoPool}) {
		t.Fatalf("sweep in lists %v", got)
	}
}
