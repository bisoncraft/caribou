//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// unattributedWithdraw returns a withdrawal left in
// NONCE_CONSUMED_UNATTRIBUTED: its nonce is consumed and no exec carrying
// its business is found.
func unattributedWithdraw(t *testing.T, status string) (*withdrawRig, *RheaOp) {
	t.Helper()
	r, op := submittedWithdraw(t)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	r.mock.setStatus(op.Leg.DepositAddress, status)
	r.eng.pollOps(tCtx)
	got := r.op(t, op.ID)
	if got.State != db.RheaStateNonceConsumedUnattributed {
		t.Fatalf("setup: %s (%s)", got.State, got.Notes)
	}
	return r, got
}

// overrideAge moves the clock past both the quote deadline and the first
// corroborated observation of the consumed nonce by d.
func overrideAge(r *withdrawRig, op *RheaOp, d time.Duration) {
	until := op.Leg.Deadline
	if op.Relayer.NonceConsumedAt != nil && op.Relayer.NonceConsumedAt.After(until) {
		until = *op.Relayer.NonceConsumedAt
	}
	if lag := until.Sub(r.eng.now()); lag > 0 {
		d += lag
	}
	r.elapse(d)
}

// TestRheaUnattributedNonceOverride covers the exit from
// NONCE_CONSUMED_UNATTRIBUTED: the deposit-address status is display
// evidence only, and the override needs the acknowledgement, a corroborated
// consumed nonce, 24 hours past it and past the quote deadline, and the
// deposit address still PENDING_DEPOSIT.
func TestRheaUnattributedNonceOverride(t *testing.T) {
	r, op := unattributedWithdraw(t, intents.StatusPendingDeposit)
	if op.Relayer.NonceConsumedAt == nil || op.Leg.UnattributedStatus != intents.StatusPendingDeposit || !op.Active() {
		t.Fatalf("observation not recorded: consumed %v status %q", op.Relayer.NonceConsumedAt, op.Leg.UnattributedStatus)
	}
	first := *op.Relayer.NonceConsumedAt

	// Without the acknowledgement, the error names the risk.
	for _, ack := range []string{"", "yes", RheaAckCreationGuard} {
		if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, ack); err == nil || !strings.Contains(err.Error(), "may have spent") ||
			!strings.Contains(err.Error(), RheaAckUnattributedNonce) {
			t.Fatalf("acknowledgement %q: %v", ack, err)
		}
	}
	// Too early.
	if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err == nil {
		t.Fatal("overridden before 24 hours passed")
	}
	overrideAge(r, op, rheaUnattributedOverrideAge-time.Minute)
	if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err == nil {
		t.Fatal("overridden a minute early")
	}
	r.elapse(2 * time.Minute)

	// A deposit reported for the address is shown and blocks the override,
	// but drives nothing else: no leg state, ledger events or amounts, and
	// the exec is still searched for. The first observation time stays.
	r.mock.setStatus(op.Leg.DepositAddress, intents.StatusKnownDepositTx)
	r.eng.pollOps(tCtx)
	got := r.op(t, op.ID)
	if got.State != db.RheaStateNonceConsumedUnattributed || got.Leg.UnattributedStatus != intents.StatusKnownDepositTx ||
		got.Leg.Status != IntentsStateQuoted || len(got.Ledger) != 0 || got.ExecMovement != nil || got.EvidenceFinal ||
		!got.Relayer.NonceConsumedAt.Equal(first) {
		t.Fatalf("deposit status drove the operation: %s leg %s shown %s ledger %d final %t", got.State, got.Leg.Status,
			got.Leg.UnattributedStatus, len(got.Ledger), got.EvidenceFinal)
	}
	if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err == nil || !strings.Contains(err.Error(), "remain unverified") {
		t.Fatalf("overridden with a deposit reported: %v", err)
	}

	// Still PENDING_DEPOSIT: accepted, and stored with its conditions.
	r.mock.setStatus(op.Leg.DepositAddress, intents.StatusPendingDeposit)
	got, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce)
	if err != nil {
		t.Fatal(err)
	}
	o := got.Override
	if o == nil || o.Kind != db.RheaOverrideUnattributedNonce || o.ServiceStatus != intents.StatusPendingDeposit ||
		o.NonceConsumedAt == nil || !o.NonceConsumedAt.Equal(first) || !o.QuoteDeadline.Equal(op.Leg.Deadline) ||
		got.Dismissal != nil || got.EvidenceFinal || !got.Active() || got.State != db.RheaStateNonceConsumedUnattributed {
		t.Fatalf("override %+v dismissal %v final %t active %t", o, got.Dismissal, got.EvidenceFinal, got.Active())
	}
	// The override acknowledges; it stops nothing.
	if active, _ := r.rig.db.ActiveRheaOps(); len(active) != 1 {
		t.Fatalf("overridden operation left the active set: %d active", len(active))
	}
	if again, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, ""); err != nil || !again.Override.At.Equal(o.At) {
		t.Fatalf("second override: %v", err)
	}
	if _, err := r.rig.core.RheaDismissOp(tCtx, op.ID); err == nil {
		t.Fatal("overridden operation dismissed")
	}

	// Without a corroborated consumed nonce, no override however long it
	// waits.
	r = newWithdrawRig(t)
	r.chain.allErr = errors.New("quorum unavailable")
	wop, err := testWithdrawExecute(r.rig.core, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750")
	if err != nil {
		t.Fatal(err)
	}
	r.eng.tickerRates = tripRates(t)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	r.mock.setStatus(wop.Leg.DepositAddress, intents.StatusPendingDeposit)
	r.eng.pollOps(tCtx)
	wop = r.op(t, wop.ID)
	if wop.State != db.RheaStateNonceConsumedUnattributed || wop.Relayer.NonceConsumedAt != nil {
		t.Fatalf("uncorroborated: %s consumed %v", wop.State, wop.Relayer.NonceConsumedAt)
	}
	overrideAge(r, wop, 30*24*time.Hour)
	if _, err := r.rig.core.RheaOverrideOp(tCtx, wop.ID, RheaAckUnattributedNonce); err == nil || !strings.Contains(err.Error(), "corroborated") {
		t.Fatalf("overridden without a corroborated nonce: %v", err)
	}

	// The quote deadline long past does not stand in for the age of the
	// consumed-nonce observation.
	r, op = unattributedWithdraw(t, intents.StatusPendingDeposit)
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.Leg.Deadline = r.eng.now().Add(-30 * 24 * time.Hour)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	r.elapse(rheaUnattributedOverrideAge - time.Minute)
	if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err == nil || !strings.Contains(err.Error(), "first corroborated") {
		t.Fatalf("overridden before 24 hours past the consumed nonce: %v", err)
	}
	r.elapse(2 * time.Minute)
	if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err != nil {
		t.Fatalf("override 24 hours past the consumed nonce: %v", err)
	}

	// A sweep into supply has no deposit address, so no override.
	if _, err := overrideKind(&RheaOp{ID: "s", Kind: db.RheaOpSweep, State: db.RheaStateNonceConsumedUnattributed,
		Relayer: &db.RheaRelayerLeg{}}); err == nil || !strings.Contains(err.Error(), "no 1Click deposit address") {
		t.Fatalf("sweep into supply: %v", err)
	}
}

// TestRheaCreationGuardOverride releases a creation supply's guard on an
// acknowledged override once 1Click is terminal, the quote deadline is 72
// hours past, and a quorum reports no MCA; the supply stays attributed.
func TestRheaCreationGuardOverride(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	rig := func(t *testing.T, deadline time.Time, status string) (*supplyRig, rheaIdentity) {
		r := newSupplyRig(t, true)
		id := r.rig.core.rheaIdentities()[0]
		r.mock.setStatus(supplyDepositAddr, status, "unknownhash")
		if err := r.rig.db.StoreRheaOp(&RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			CreatedAt: time.Now(),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusSuccess,
				CustomRecipientMsg: msg, NearTxHashes: []string{"unknownhash"},
				IntentHashes: []string{createIntentHash, existingIntentHash}, Deadline: deadline,
			},
		}); err != nil {
			t.Fatal(err)
		}
		return r, id
	}
	old := time.Now().Add(-rheaCreationOverrideAge - time.Hour)

	// The acknowledgement is required and names the risk.
	r, id := rig(t, old, intents.StatusSuccess)
	if _, err := r.rig.core.RheaOverrideOp(tCtx, "op", ""); err == nil || !strings.Contains(err.Error(), "stranded") ||
		!strings.Contains(err.Error(), RheaAckCreationGuard) {
		t.Fatalf("no acknowledgement: %v", err)
	}
	if err := r.eng.checkCreationGuard(id); err == nil {
		t.Fatal("guard released without the acknowledgement")
	}

	refused := func(name string, r *supplyRig, id rheaIdentity) {
		t.Helper()
		if _, err := r.rig.core.RheaOverrideOp(tCtx, "op", RheaAckCreationGuard); err == nil {
			t.Fatalf("%s: overridden", name)
		}
		if err := r.eng.checkCreationGuard(id); err == nil {
			t.Fatalf("%s: guard released", name)
		}
		if got, _ := r.rig.db.RheaOp("op"); got.Override != nil {
			t.Fatalf("%s: override stored", name)
		}
	}
	r, id = rig(t, time.Now().Add(-rheaCreationOverrideAge+time.Hour), intents.StatusSuccess)
	refused("deadline less than 72 hours past", r, id)
	r, id = rig(t, old, intents.StatusProcessing)
	refused("1Click not terminal", r, id)
	r, id = rig(t, old, intents.StatusSuccess)
	r.chain.allAnswers = []string{`"rhea009999.multica.near"`}
	refused("an endpoint reports an MCA", r, id)
	r, id = rig(t, old, intents.StatusSuccess)
	r.chain.allErr = errors.New("quorum unavailable")
	refused("no quorum", r, id)
	r, id = rig(t, old, intents.StatusSuccess)
	r.mock.clearStatus(supplyDepositAddr)
	refused("1Click has no status", r, id)

	// All present: the guard is released and nothing else changes.
	r, id = rig(t, old, intents.StatusRefunded)
	got, err := r.rig.core.RheaOverrideOp(tCtx, "op", RheaAckCreationGuard)
	if err != nil {
		t.Fatal(err)
	}
	o := got.Override
	if o == nil || o.Kind != db.RheaOverrideCreationGuard || o.ServiceStatus != intents.StatusRefunded ||
		o.NoAccountBlockHash != rheaTestBlockHash || o.NoAccountBlockHeight != rheaTestBlockHeight {
		t.Fatalf("override %+v", o)
	}
	if got.NoAccountProof != nil || got.EvidenceFinal || got.Dismissal != nil || !got.Active() || !supplyAttributing(got) {
		t.Fatalf("override changed the operation: proof %v final %t dismissal %v active %t state %s",
			got.NoAccountProof, got.EvidenceFinal, got.Dismissal, got.Active(), got.State)
	}
	if err := r.eng.checkCreationGuard(id); err != nil {
		t.Fatalf("guard held after the override: %v", err)
	}
	// The supply is still attributed: a later pass runs, and it still
	// cannot be dismissed without final evidence and a proof.
	r.elapse(rheaAttrMaxDelay)
	if err := r.eng.pollSupply(tCtx, got); err != nil {
		t.Fatal(err)
	}
	if got, _ = r.rig.db.RheaOp("op"); !got.Active() || !supplyAttributing(got) || got.Override == nil {
		t.Fatalf("after a pass: %s active %t", got.State, got.Active())
	}
	if _, err := r.rig.core.RheaDismissOp(tCtx, "op"); err == nil {
		t.Fatal("dismissed on the override")
	}
}

// TestRheaNonceOverrideLateExec attributes the operation's own exec found
// after the unattributed-nonce override: the override stops no polling, so
// the exec, its leg and its ledger events are recorded as without it.
// TestRheaCreationGuardOverrideFailed releases the creation guard of a
// creation supply 1Click reports FAILED with no listed transaction carrying
// the delivery: that supply stays attributed, holding the guard, until the
// override. The supply stays active afterwards.
func TestRheaCreationGuardOverrideFailed(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	r := newSupplyRig(t, true)
	r.chain.txs[existingTxHash] = readRheaTestdata(t, "tx-supply-existing-Ey4MNC5d.json")
	id := r.rig.core.rheaIdentities()[0]
	if err := r.rig.db.StoreRheaOp(&RheaOp{
		ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
		AccountManager: rhea.Mainnet.AccountManager, Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
		CreatedAt: time.Now(),
		Leg: &db.RheaLeg{
			DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusProcessing,
			CustomRecipientMsg: createTreeMsg(t, raw), Deadline: time.Now().Add(time.Hour),
		},
	}); err != nil {
		t.Fatal(err)
	}
	poll := func() *RheaOp {
		t.Helper()
		r.elapse(rheaAttrMaxDelay)
		cur, _ := r.rig.db.RheaOp("op")
		_ = r.eng.pollSupply(tCtx, cur)
		got, _ := r.rig.db.RheaOp("op")
		return got
	}
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
	poll()
	r.mock.setStatus(supplyDepositAddr, intents.StatusFailed)
	if got := poll(); !got.EvidenceFinal || got.State != db.RheaStateDeliveryUnresolved || r.eng.checkCreationGuard(id) == nil {
		t.Fatalf("FAILED: %s final %t", got.State, got.EvidenceFinal)
	}
	r.elapse(rheaCreationOverrideAge)
	got, err := r.rig.core.RheaOverrideOp(tCtx, "op", RheaAckCreationGuard)
	if err != nil {
		t.Fatal(err)
	}
	if got.Override == nil || got.Override.ServiceStatus != intents.StatusFailed || !got.Active() || !supplyAttributing(got) {
		t.Fatalf("override %+v active %t state %s", got.Override, got.Active(), got.State)
	}
	if err := r.eng.checkCreationGuard(id); err != nil {
		t.Fatalf("guard held after the override: %v", err)
	}
}

func TestRheaNonceOverrideLateExec(t *testing.T) {
	r, op := unattributedWithdraw(t, intents.StatusPendingDeposit)
	overrideAge(r, op, rheaUnattributedOverrideAge+time.Minute)
	if _, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err != nil {
		t.Fatal(err)
	}
	batchReports(r, "late-exec")
	r.chain.execTree("late-exec", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
	r.mock.setStatus(op.Leg.DepositAddress, intents.StatusProcessing)
	r.elapse(rheaAttrMaxDelay)
	r.eng.pollOps(tCtx)
	got := r.op(t, op.ID)
	if got.State != db.RheaStateDelivering || len(got.Ledger) != 2 || got.Relayer.TxHash != "late-exec" ||
		got.Leg.Status != intents.StatusProcessing || !got.Active() || got.Override == nil {
		t.Fatalf("late exec after the override: %s tx %s leg %s ledger %d active %t", got.State, got.Relayer.TxHash,
			got.Leg.Status, len(got.Ledger), got.Active())
	}
}

// TestRheaOverrideChangedEvidence refuses an override when the operation's
// evidence changes during the unlocked network reads: for the creation
// guard, its MCA, lists and status change during the quorum read; for an
// unattributed nonce, a pass records a deposit status during the 1Click
// read.
func TestRheaOverrideChangedEvidence(t *testing.T) {
	r := newSupplyRig(t, true)
	id := r.rig.core.rheaIdentities()[0]
	r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded, "old-hash")
	if err := r.rig.db.StoreRheaOp(&RheaOp{ID: "race-op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
		TokenID: usdtToken, Creation: true, AccountManager: rhea.Mainnet.AccountManager, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), CreatedAt: time.Now(),
		Leg: &db.RheaLeg{DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusRefunded,
			NearTxHashes: []string{"old-hash"}, IntentHashes: []string{createIntentHash, existingIntentHash},
			Deadline: time.Now().Add(-rheaCreationOverrideAge - time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	r.chain.quorumGate = func() {
		r.chain.mtx.Lock()
		r.chain.quorumGate = nil
		r.chain.mtx.Unlock()
		if _, err := r.eng.updateOp("race-op", func(o *RheaOp) bool {
			o.MCA = rheaTestMCA
			o.Leg.NearTxHashes = []string{"new-delivery"}
			o.Leg.Status = intents.StatusProcessing
			return true
		}); err != nil {
			t.Error(err)
		}
	}
	if _, err := r.rig.core.RheaOverrideOp(tCtx, "race-op", RheaAckCreationGuard); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("creation guard override on changed evidence: %v", err)
	}
	if got, _ := r.rig.db.RheaOp("race-op"); got.Override != nil {
		t.Fatal("override stored")
	}
	if err := r.eng.checkCreationGuard(id); err == nil {
		t.Fatal("guard released")
	}
	// The status read before the change still matches the stored lists
	// once the supply is attributed from them again: a retry is accepted.
	if _, err := r.eng.updateOp("race-op", func(o *RheaOp) bool {
		o.MCA, o.Leg.NearTxHashes, o.Leg.Status = "", []string{"old-hash"}, intents.StatusRefunded
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rig.core.RheaOverrideOp(tCtx, "race-op", RheaAckCreationGuard); err != nil {
		t.Fatalf("retry: %v", err)
	}

	// 1Click lists other transactions than the supply was attributed from.
	r = newSupplyRig(t, true)
	id = r.rig.core.rheaIdentities()[0]
	r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded, "newer-hash")
	if err := r.rig.db.StoreRheaOp(&RheaOp{ID: "op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
		TokenID: usdtToken, Creation: true, AccountManager: rhea.Mainnet.AccountManager, Identity: string(id.Identity),
		DerivationVersion: uint32(id.Version), CreatedAt: time.Now(),
		Leg: &db.RheaLeg{DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusRefunded,
			NearTxHashes: []string{"old-hash"}, IntentHashes: []string{createIntentHash, existingIntentHash},
			Deadline: time.Now().Add(-rheaCreationOverrideAge - time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rig.core.RheaOverrideOp(tCtx, "op", RheaAckCreationGuard); err == nil || !strings.Contains(err.Error(), "other transactions") {
		t.Fatalf("override on unattributed lists: %v", err)
	}

	// Unattributed nonce: a pass records a deposit status while the
	// override reads PENDING_DEPOSIT.
	w, op := unattributedWithdraw(t, intents.StatusPendingDeposit)
	overrideAge(w, op, rheaUnattributedOverrideAge+time.Minute)
	w.mock.setStatusGate(func() {
		if _, err := w.eng.updateOp(op.ID, func(o *RheaOp) bool {
			o.Leg.UnattributedStatus = intents.StatusKnownDepositTx
			return true
		}); err != nil {
			t.Error(err)
		}
	})
	if _, err := w.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("unattributed-nonce override on a changed status: %v", err)
	}
	if got := w.op(t, op.ID); got.Override != nil {
		t.Fatal("override stored")
	}
}

// TestRheaUnattributedOverrideNoStatus accepts the unattributed-nonce
// override when 1Click has no status for the deposit address (404) past the
// quote deadline, recording that it had none, and clears the operation's
// attention mark for that state only.
func TestRheaUnattributedOverrideNoStatus(t *testing.T) {
	r, op := unattributedWithdraw(t, intents.StatusPendingDeposit)
	if !needsAttention(op) {
		t.Fatal("NONCE_CONSUMED_UNATTRIBUTED without attention")
	}
	overrideAge(r, op, rheaUnattributedOverrideAge+time.Minute)
	r.mock.clearStatus(op.Leg.DepositAddress)
	got, err := r.rig.core.RheaOverrideOp(tCtx, op.ID, RheaAckUnattributedNonce)
	if err != nil {
		t.Fatal(err)
	}
	if o := got.Override; o == nil || o.ServiceStatus != rheaNoServiceStatus || !strings.Contains(o.Note, "had no status") ||
		!got.Active() || got.State != db.RheaStateNonceConsumedUnattributed {
		t.Fatalf("override %+v active %t state %s", got.Override, got.Active(), got.State)
	}
	if needsAttention(got) {
		t.Fatal("acknowledged state still needs attention")
	}
	ops, err := r.rig.core.RheaOps()
	if err != nil || len(ops) != 1 || ops[0].NeedsAttention {
		t.Fatalf("listed: %v %+v", err, ops)
	}
	// A later unresolved state is not what the override acknowledged.
	got.State = db.RheaStateExecuted
	if !needsAttention(got) {
		t.Fatal("override cleared attention for a later state")
	}
}

// TestRheaNeedsAttention marks the operations whose state needs the user.
func TestRheaNeedsAttention(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   *RheaOp
		want bool
	}{
		{"unresolved supply", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved}, true},
		{"unresolved supply, guard overridden", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
			Override: &db.RheaOverride{Kind: db.RheaOverrideCreationGuard}}, true},
		{"executed sweep", &RheaOp{Kind: db.RheaOpSweep, State: db.RheaStateExecuted}, true},
		{"unattributed nonce", &RheaOp{Kind: db.RheaOpWithdraw, State: db.RheaStateNonceConsumedUnattributed}, true},
		{"unattributed nonce, acknowledged", &RheaOp{Kind: db.RheaOpWithdraw, State: db.RheaStateNonceConsumedUnattributed,
			Override: &db.RheaOverride{Kind: db.RheaOverrideUnattributedNonce}}, false},
		{"refund being attributed", &RheaOp{Kind: db.RheaOpWithdraw, State: intents.StatusRefunded}, false},
		{"refund on final evidence", &RheaOp{Kind: db.RheaOpWithdraw, State: intents.StatusRefunded, EvidenceFinal: true}, true},
		{"supplied", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateSupplied}, false},
		{"dismissed", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, Dismissal: &db.RheaDismissal{}}, false},
	} {
		if got := needsAttention(tc.op); got != tc.want {
			t.Errorf("%s: %t", tc.name, got)
		}
	}
}

// TestRheaCanDismiss marks the operations a dismissal can be tried on: the
// unresolved states once their evidence is final, a creation supply only
// with a proof or an account to check the binding of, and nothing that is
// dismissed, ended or NONCE_CONSUMED_UNATTRIBUTED.
func TestRheaCanDismiss(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   *RheaOp
		want bool
	}{
		{"unresolved supply, evidence open", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved}, false},
		{"unresolved supply, evidence final", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
			EvidenceFinal: true}, true},
		{"unresolved first supply, no account named", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
			EvidenceFinal: true, Creation: true}, false},
		{"unresolved first supply, account named", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
			EvidenceFinal: true, Creation: true, MCA: "rhea000001.multica.near"}, true},
		{"unresolved first supply, no-account proof", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved,
			EvidenceFinal: true, Creation: true, NoAccountProof: &db.RheaNoAccountProof{}}, true},
		{"executed sweep, evidence open", &RheaOp{Kind: db.RheaOpSweep, State: db.RheaStateExecuted}, false},
		{"executed sweep, evidence final", &RheaOp{Kind: db.RheaOpSweep, State: db.RheaStateExecuted, EvidenceFinal: true}, true},
		{"refund being attributed", &RheaOp{Kind: db.RheaOpWithdraw, State: intents.StatusRefunded}, false},
		{"refund on final evidence", &RheaOp{Kind: db.RheaOpWithdraw, State: intents.StatusRefunded, EvidenceFinal: true}, true},
		{"paying sweep refund on final evidence", &RheaOp{Kind: db.RheaOpSweep, State: intents.StatusRefunded, EvidenceFinal: true}, true},
		{"refunded supply", &RheaOp{Kind: db.RheaOpSupply, State: intents.StatusRefunded, EvidenceFinal: true}, false},
		{"unattributed nonce", &RheaOp{Kind: db.RheaOpWithdraw, State: db.RheaStateNonceConsumedUnattributed,
			EvidenceFinal: true}, false},
		{"supplied", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateSupplied, EvidenceFinal: true}, false},
		{"dismissed", &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, EvidenceFinal: true,
			Dismissal: &db.RheaDismissal{}}, false},
	} {
		stampAttention([]*RheaOp{tc.op})
		if tc.op.CanDismiss != tc.want {
			t.Errorf("%s: %t", tc.name, tc.op.CanDismiss)
		}
	}
}

// TestRheaReturnedTo checks the display field that reports a supply's
// recorded return to the account manager or the verifier: only on final
// evidence, never for the supply's own MCA, and kept once dismissed.
func TestRheaReturnedTo(t *testing.T) {
	const am, mca = "multica.near", "rhea000001.multica.near"
	refund := func(account string) []db.RheaRefund { return []db.RheaRefund{{Account: account, Amount: "99095812"}} }
	supply := func(final bool, refunds []db.RheaRefund) *RheaOp {
		return &RheaOp{Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, AccountManager: am, MCA: mca,
			EvidenceFinal: final, Refunds: refunds}
	}
	dismissed := supply(true, refund(am))
	dismissed.Dismissal = &db.RheaDismissal{}
	refunded := supply(true, refund(rheaVerifier))
	refunded.State = intents.StatusRefunded
	withdraw := supply(true, refund(am))
	withdraw.Kind = db.RheaOpWithdraw
	for _, tc := range []struct {
		name  string
		op    *RheaOp
		party string
	}{
		{"final, account manager", supply(true, refund(am)), db.RheaPartyAccountManager},
		{"final, verifier", supply(true, refund(rheaVerifier)), db.RheaPartyVerifier},
		{"not final, account manager entry", supply(false, refund(am)), ""},
		{"not final, verifier entry", supply(false, refund(rheaVerifier)), ""},
		{"final, own MCA", supply(true, refund(mca)), ""},
		{"final, another account", supply(true, refund("someone.near")), ""},
		{"final, no refunds", supply(true, nil), ""},
		{"dismissed on final evidence", dismissed, db.RheaPartyAccountManager},
		{"refunded by 1Click after the verifier return", refunded, ""},
		{"not a supply", withdraw, ""},
	} {
		stampAttention([]*RheaOp{tc.op})
		got := tc.op.ReturnedTo
		switch {
		case tc.party == "" && got != nil:
			t.Errorf("%s: unexpected %+v", tc.name, got)
		case tc.party != "" && got == nil:
			t.Errorf("%s: none", tc.name)
		case tc.party != "" && (got.Party != tc.party || got.Amount != "99095812" || got.Account != tc.op.Refunds[0].Account):
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}
