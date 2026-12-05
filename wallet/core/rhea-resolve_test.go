package core

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// secp256k1N is the secp256k1 group order.
var secp256k1N, _ = new(big.Int).SetString("fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141", 16)

// highS returns the high-s twin of a 65-byte r||s||v hex signature: the same
// signature with s replaced by N-s and the recovery parity flipped.
func highS(t *testing.T, sig string) string {
	t.Helper()
	raw, err := hex.DecodeString(sig)
	if err != nil || len(raw) != 65 {
		t.Fatalf("bad signature %q", sig)
	}
	s := new(big.Int).SetBytes(raw[32:64])
	new(big.Int).Sub(secp256k1N, s).FillBytes(raw[32:64])
	raw[64] = 27 + ((raw[64] - 27) ^ 1)
	return hex.EncodeToString(raw)
}

// execArgsWith builds exec arguments from a persisted signed request with
// the signature replaced by sig and, when edit is set, the business edited.
func execArgsWith(t *testing.T, signed []byte, sig string, edit func(m map[string]any)) []byte {
	t.Helper()
	sr, err := rhea.ParseSignedRequest(signed)
	if err != nil {
		t.Fatal(err)
	}
	biz, err := sr.Business.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		var m map[string]any
		dec := json.NewDecoder(bytes.NewReader(biz))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		edit(m)
		if biz, err = json.Marshal(m); err != nil {
			t.Fatal(err)
		}
	}
	return []byte(`{"business":` + string(biz) + `,"signature":"` + sig + `","signer_wallet":` + sr.SignerWallet.String() + `}`)
}

func signatureOf(t *testing.T, signed []byte) string {
	t.Helper()
	sr, err := rhea.ParseSignedRequest(signed)
	if err != nil {
		t.Fatal(err)
	}
	return sr.Signature
}

// TestRheaWithdrawReencodedSignature attributes an exec of the withdrawal's
// own business whose signature the relayer re-emitted in another encoding:
// a re-encoding of the same signature over the same business is never a
// superseding business.
func TestRheaWithdrawReencodedSignature(t *testing.T) {
	encodings := map[string]func(string) string{
		"0x upper case": func(sig string) string { return "0x" + strings.ToUpper(sig) },
		"high s":        func(sig string) string { return highS(t, sig) },
	}
	for name, encode := range encodings {
		r, op := submittedWithdraw(t)
		sig := encode(signatureOf(t, op.Relayer.SignedRequest))
		batchReports(r, "exectx")
		r.chain.execTree("exectx", execArgsWith(t, op.Relayer.SignedRequest, sig, nil), true, fullSteps)
		r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
		r.eng.pollOps(tCtx)
		got := r.op(t, op.ID)
		if got.State != db.RheaStateDelivering || got.Relayer.TxHash != "exectx" || got.Relayer.SupersededBy != "" {
			t.Errorf("%s: %s %s (%s)", name, got.State, got.Relayer.TxHash, got.Notes)
		}
	}
}

// TestRheaWithdrawSuperseded ends a withdrawal whose nonce a different
// business consumed, once that exec is final and fully reported, whether
// the relayer's batch or the history names it.
func TestRheaWithdrawSuperseded(t *testing.T) {
	otherBusiness := func(t *testing.T, op *RheaOp) []byte {
		return execArgsWith(t, op.Relayer.SignedRequest, signatureOf(t, op.Relayer.SignedRequest),
			func(m map[string]any) { m["deadline"] = "1" })
	}
	check := func(t *testing.T, r *withdrawRig, op *RheaOp) {
		t.Helper()
		got := r.op(t, op.ID)
		if got.State != db.RheaStateNotExecuted || got.Active() || got.Relayer.Unconfirmed ||
			got.Relayer.SupersededBy != "othertx" || len(got.Relayer.SupersedingBusiness) != 64 ||
			!strings.Contains(got.Notes, "different business") {
			t.Fatalf("superseded: %+v (%s)", got.Relayer, got.Notes)
		}
	}

	// Named by the batch, first while not final: not yet superseded, and
	// the unattributed state rests on evidence that may change.
	r, op := submittedWithdraw(t)
	args := otherBusiness(t, op)
	batchReports(r, "othertx")
	r.chain.execTree("othertx", args, false, fullSteps)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	h := r.eng.history.(*fakeRheaHistory)
	h.add(rhea.HistoryTypeRelayer, "othertx")
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != db.RheaStateNonceConsumedUnattributed || got.EvidenceFinal {
		t.Fatalf("non-final superseding exec: %s final %t (%s)", got.State, got.EvidenceFinal, got.Notes)
	}
	r.chain.execTree("othertx", args, true, fullSteps)
	r.elapse(rheaAttrMaxDelay)
	r.eng.pollOps(tCtx)
	check(t, r, op)

	// Found only in the history.
	r, op = submittedWithdraw(t)
	r.chain.execTree("othertx", otherBusiness(t, op), true, fullSteps)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "othertx")
	r.eng.pollOps(tCtx)
	check(t, r, op)
}

// TestRheaWithdrawSearchReadError keeps a withdrawal pending when a relayer
// transaction in the history cannot be read, backs off without any network
// read, and attributes the exec once it can be read.
func TestRheaWithdrawSearchReadError(t *testing.T) {
	r, op := submittedWithdraw(t)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	h := r.eng.history.(*fakeRheaHistory)
	h.add(rhea.HistoryTypeRelayer, "ourtx")
	r.chain.mtx.Lock()
	r.chain.txErr["ourtx"] = errors.New("endpoint unavailable")
	r.chain.mtx.Unlock()
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != db.RheaStateSubmitted {
		t.Fatalf("unreadable history: %s (%s)", got.State, got.Notes)
	}
	// Inside the backoff nothing is read: no batch status, history, or
	// transaction.
	h.pages, r.chain.txCalls, r.sub.statusCalls = 0, 0, 0
	r.eng.pollOps(tCtx)
	if h.pages != 0 || r.chain.txCalls != 0 || r.sub.statusCalls != 0 {
		t.Fatalf("reads during backoff: %d pages, %d transactions, %d batch statuses", h.pages, r.chain.txCalls, r.sub.statusCalls)
	}
	r.chain.mtx.Lock()
	delete(r.chain.txErr, "ourtx")
	r.chain.mtx.Unlock()
	r.chain.execTree("ourtx", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.elapse(rheaAttrMaxDelay)
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != db.RheaStateDelivering || got.Relayer.TxHash != "ourtx" {
		t.Fatalf("readable again: %s (%s)", got.State, got.Notes)
	}
}

// TestRheaWithdrawRefundBackoff reads no 1Click status for an unattributed
// refund inside its backoff.
func TestRheaWithdrawRefundBackoff(t *testing.T) {
	r, op := submittedWithdraw(t)
	batchReports(r, "exectx")
	r.chain.execTree("exectx", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.eng.pollOps(tCtx)
	setRefunded(r, "1000000", "unknownhash")
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != intents.StatusRefunded || got.EvidenceFinal {
		t.Fatalf("unattributed refund: %s final %t (%s)", got.State, got.EvidenceFinal, got.Notes)
	}
	r.mock.mtx.Lock()
	r.mock.statusReads = 0
	r.mock.mtx.Unlock()
	r.eng.pollOps(tCtx)
	r.mock.mtx.Lock()
	reads := r.mock.statusReads
	r.mock.mtx.Unlock()
	if reads != 0 {
		t.Fatalf("%d status reads during backoff", reads)
	}
}

// TestRheaWithdrawSubmitClaim holds the poller off a withdrawal whose first
// submission is still in flight: the SIGNED operation is visible to the
// poller during the first Submit, and a second submission must not start.
func TestRheaWithdrawSubmitClaim(t *testing.T) {
	r := newWithdrawRig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	r.sub.gate = func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.rig.core.RheaWithdrawExecute(tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750")
		done <- err
	}()
	<-entered
	ops, err := r.rig.db.RheaOps()
	if err != nil || len(ops) != 1 || ops[0].State != db.RheaStateSigned {
		t.Fatalf("operation during the first submission: %v, %v", ops, err)
	}
	// Past any resubmission interval, so only the claim holds the poller.
	r.elapse(2 * rheaResubmitInterval)
	r.eng.pollOps(tCtx)
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("RheaWithdrawExecute: %v", err)
	}
	r.sub.mtx.Lock()
	n := len(r.sub.submitted)
	r.sub.mtx.Unlock()
	if n != 1 {
		t.Fatalf("%d submissions", n)
	}
}

// TestRheaNonceReuse refuses a business at a nonce another operation on the
// MCA used, unless that operation was not executed.
func TestRheaNonceReuse(t *testing.T) {
	r := newWithdrawRig(t)
	used := &RheaOp{ID: "used", Kind: db.RheaOpWithdraw, State: db.RheaStateDelivering, MCA: rheaTestMCA,
		AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(), Relayer: &db.RheaRelayerLeg{Nonce: 90}}
	if err := r.rig.db.StoreRheaOp(used); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rig.core.RheaWithdrawExecute(tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750"); err == nil ||
		!strings.Contains(err.Error(), "already used nonce 90") {
		t.Fatalf("nonce reuse: %v", err)
	}
	used.State = db.RheaStateNotExecuted
	if err := r.rig.db.StoreRheaOp(used); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rig.core.RheaWithdrawExecute(tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750"); err != nil {
		t.Fatalf("nonce of a NOT_EXECUTED operation: %v", err)
	}
}

// TestRheaDismissOp dismisses an unresolved operation only on final
// evidence, keeps its record, is idempotent, and is never overwritten by a
// poll that was in flight.
func TestRheaDismissOp(t *testing.T) {
	r, op := submittedWithdraw(t)
	c := r.rig.core
	if _, err := c.RheaDismissOp(op.ID); err == nil || !strings.Contains(err.Error(), "cannot be dismissed") {
		t.Fatalf("pending withdrawal dismissed: %v", err)
	}
	if _, err := c.RheaDismissOp("nonexistent"); err == nil {
		t.Fatalf("unknown operation dismissed")
	}
	// An exec at the nonce carrying the business under a signature that
	// does not recover, with the full history read: unattributed on final
	// evidence.
	other := strings.Replace(string(execArgs(t, op.Relayer.SignedRequest)), `"signature":"`, `"signature":"00`, 1)
	r.chain.execTree("othertx", []byte(other), true, fullSteps)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "othertx")
	r.eng.pollOps(tCtx)
	before := r.op(t, op.ID)
	if before.State != db.RheaStateNonceConsumedUnattributed || !before.EvidenceFinal {
		t.Fatalf("unattributed: %s final %t (%s)", before.State, before.EvidenceFinal, before.Notes)
	}

	got, err := c.RheaDismissOp(op.ID)
	if err != nil {
		t.Fatalf("RheaDismissOp: %v", err)
	}
	stored := r.op(t, op.ID)
	if got.Dismissal == nil || stored.Dismissal == nil || stored.Active() || !stored.Terminal() ||
		stored.State != before.State || stored.Amount != before.Amount || stored.Fee != before.Fee || stored.Notes != before.Notes {
		t.Fatalf("dismissed: %+v", stored)
	}
	again, err := c.RheaDismissOp(op.ID)
	if err != nil || !again.Dismissal.At.Equal(stored.Dismissal.At) {
		t.Fatalf("second dismissal: %+v, %v", again, err)
	}
	// A poll that read the operation before the dismissal cannot store over
	// it.
	if updated, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.State, o.Dismissal = db.RheaStateSubmitted, nil
		return true
	}); err != nil || updated != nil {
		t.Fatalf("update of a dismissed operation: %+v, %v", updated, err)
	}
	if final := r.op(t, op.ID); final.Dismissal == nil || final.State != before.State {
		t.Fatalf("dismissal overwritten: %+v", final)
	}

	// Unresolved without final evidence, and a creation supply that may
	// still create the account, are refused.
	notFinal := *before
	notFinal.ID, notFinal.EvidenceFinal = "notfinal", false
	creation := &RheaOp{ID: "creation", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, Creation: true,
		EvidenceFinal: true, AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(), Leg: &db.RheaLeg{}}
	for _, o := range []*RheaOp{&notFinal, creation} {
		if err := r.rig.db.StoreRheaOp(o); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.RheaDismissOp("notfinal"); err == nil || !strings.Contains(err.Error(), "evidence is final") {
		t.Fatalf("dismissal without final evidence: %v", err)
	}
	if _, err := c.RheaDismissOp("creation"); err == nil || !strings.Contains(err.Error(), "may still create") {
		t.Fatalf("creation dismissal without a proof: %v", err)
	}
}

// TestRheaCreationNoAccountProof releases the creation guard for a creation
// supply whose final delivery created no account, once the quote deadline
// passed and every endpoint reports no account at a later final block, and
// takes it back when the reported transactions change.
func TestRheaCreationNoAccountProof(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	setResolved(t, m, rheaVerifier, rhea.Mainnet.AccountManager, "0")
	refunded, _ := json.Marshal(m)
	tree, err := rhea.DecodeTxTree(refunded)
	if err != nil {
		t.Fatal(err)
	}

	rig := func(deadline time.Time) (*supplyRig, rheaIdentity) {
		r := newSupplyRig(t, true)
		id := r.rig.core.rheaIdentities()[0]
		r.chain.txs[createTxHash] = refunded
		r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
		op := &RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			CreatedAt: time.Now(),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusSuccess,
				CustomRecipientMsg: msg, NearTxHashes: []string{createTxHash}, IntentHashes: []string{createIntentHash}, Deadline: deadline,
			},
		}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		return r, id
	}
	poll := func(r *supplyRig) *RheaOp {
		t.Helper()
		op, err := r.rig.db.RheaOp("op")
		if err != nil {
			t.Fatal(err)
		}
		if err := r.eng.pollSupply(tCtx, op); err != nil {
			t.Fatal(err)
		}
		if op, err = r.rig.db.RheaOp("op"); err != nil {
			t.Fatal(err)
		}
		return op
	}
	held := func(t *testing.T, name string, r *supplyRig, id rheaIdentity, got *RheaOp) {
		t.Helper()
		if got.State != db.RheaStateDeliveryUnresolved || !got.EvidenceFinal || got.NoAccountProof != nil {
			t.Fatalf("%s: %s final %t proof %+v (%s)", name, got.State, got.EvidenceFinal, got.NoAccountProof, got.Notes)
		}
		if err := r.eng.checkCreationGuard(id); err == nil {
			t.Fatalf("%s: creation guard released", name)
		}
		// Final evidence alone does not make a creation dismissable.
		if _, err := r.rig.core.RheaDismissOp(got.ID); err == nil {
			t.Fatalf("%s: creation dismissed with final evidence and no no-account proof", name)
		}
	}
	past := time.Now().Add(-time.Minute)

	r, id := rig(time.Now().Add(time.Hour))
	held(t, "deadline ahead", r, id, poll(r))

	r, id = rig(past)
	r.chain.allAnswers = []string{`"rhea009999.multica.near"`}
	held(t, "an endpoint reports an account", r, id, poll(r))

	r, id = rig(past)
	r.chain.blockHeights = map[string]uint64{tree.BlockHashes()[0]: rheaTestBlockHeight}
	held(t, "delivery at the final block", r, id, poll(r))

	r, id = rig(past)
	got := poll(r)
	if p := got.NoAccountProof; p == nil || p.DeliveryTx != createTxHash || p.BlockHeight != rheaTestBlockHeight || p.BlockHash != rheaTestBlockHash {
		t.Fatalf("no proof: %+v (%s)", got.NoAccountProof, got.Notes)
	}
	if err := r.eng.checkCreationGuard(id); err != nil {
		t.Fatalf("creation guard held after the proof: %v", err)
	}
	active, _ := r.rig.db.ActiveRheaOps()
	if err := supplyDelivering(active, "rhea000001.multica.near", usdtToken); err != nil {
		t.Fatalf("sweep blocked after the proof: %v", err)
	}

	// A changed transaction list voids the proof and the final mark.
	r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash, "unknownhash")
	r.elapse(rheaAttrMaxDelay)
	got = poll(r)
	if got.NoAccountProof != nil || got.EvidenceFinal {
		t.Fatalf("proof survived a changed list: %+v final %t", got.NoAccountProof, got.EvidenceFinal)
	}
	if err := r.eng.checkCreationGuard(id); err == nil {
		t.Fatalf("creation guard released with an unreadable transaction")
	}

	// A creation supply with the proof can be dismissed.
	r, _ = rig(past)
	poll(r)
	if _, err := r.rig.core.RheaDismissOp("op"); err != nil {
		t.Fatalf("dismissal with a proof: %v", err)
	}
}

// TestRheaCheckpointAdvancePast moves the checkpoint over a local exec only
// when it stands at that exec's nonce, so execs completing out of order
// never open a gap.
func TestRheaCheckpointAdvancePast(t *testing.T) {
	r := newRheaTestRig(t)
	rheaTestAccount(t, r, 90)
	op := &RheaOp{ID: "op", AccountManager: "multica.near", Identity: string(rheaTestIdentity), DerivationVersion: 1, MCA: rheaTestMCA}
	steps := []struct {
		nonce uint64
		want  uint64
	}{
		{91, 90}, // above the checkpoint: left to the walk
		{90, 91},
		{90, 91}, // already past
		{91, 92},
	}
	for _, s := range steps {
		r.eng.advanceCheckpointPast(op, s.nonce)
		if got := storedCheckpoint(t, r); got != s.want {
			t.Fatalf("after nonce %d: checkpoint %d, want %d", s.nonce, got, s.want)
		}
	}
	other := *op
	other.MCA = "rhea000001.multica.near"
	r.eng.advanceCheckpointPast(&other, 92)
	if got := storedCheckpoint(t, r); got != 92 {
		t.Fatalf("another MCA moved the checkpoint to %d", got)
	}
}

// TestRheaWalkBudgets bounds relayer-submitted records separately from the
// records of every type, and finishes a walk early only on complete
// evidence below the checkpoint.
func TestRheaWalkBudgets(t *testing.T) {
	const hugeTotal = 1_000_000

	// Supply records past the exec budget, newer than the exec, do not
	// exhaust it.
	r := newRheaTestRig(t)
	r.chain.execTx("tx0", rheaTestMCA, 0, true, true)
	r.history.records = append(supplyRecords(0, rheaMaxWalkExecs+500),
		&rhea.HistoryRecord{ID: -1, Type: rhea.HistoryTypeRelayer, MCAID: rheaTestMCA, RequestHash: "tx0"})
	acct := rheaTestAccount(t, r, 0)
	if err := r.eng.walkNonces(tCtx, acct, 1); err != nil || storedCheckpoint(t, r) != 1 {
		t.Fatalf("long supply history: %v, checkpoint %d", err, storedCheckpoint(t, r))
	}

	// Relayer-submitted records are bounded by the exec budget.
	r = newRheaTestRig(t)
	h := &funcHistory{page: func(page, size int) *rhea.HistoryPage {
		recs := supplyRecords((page-1)*size, size)
		for _, rec := range recs {
			rec.Type = rhea.HistoryTypeRelayer
		}
		return &rhea.HistoryPage{Records: recs, TotalPage: hugeTotal}
	}}
	r.eng.history = h
	acct = rheaTestAccount(t, r, 0)
	err := r.eng.walkNonces(tCtx, acct, 1)
	if err == nil || !strings.Contains(err.Error(), "relayer-submitted") || r.chain.txCalls != rheaMaxWalkExecs {
		t.Fatalf("all-relayer history: %v after %d lookups", err, r.chain.txCalls)
	}

	// With the needed nonce complete and an exec below the checkpoint seen,
	// the walk stops without reading further pages.
	r = newRheaTestRig(t)
	r.chain.execTx("tx5", rheaTestMCA, 5, true, true)
	r.chain.execTx("tx4", rheaTestMCA, 4, true, true)
	h = &funcHistory{page: func(page, size int) *rhea.HistoryPage {
		recs := supplyRecords(page*size, size-2)
		if page == 1 {
			recs = append([]*rhea.HistoryRecord{
				{ID: -1, Type: rhea.HistoryTypeRelayer, MCAID: rheaTestMCA, RequestHash: "tx5"},
				{ID: -2, Type: rhea.HistoryTypeRelayer, MCAID: rheaTestMCA, RequestHash: "tx4"},
			}, recs...)
		}
		return &rhea.HistoryPage{Records: recs, TotalPage: hugeTotal}
	}}
	r.eng.history = h
	acct = rheaTestAccount(t, r, 5)
	if err := r.eng.walkNonces(tCtx, acct, 6); err != nil || h.pages != 1 || storedCheckpoint(t, r) != 6 {
		t.Fatalf("early finish: %v after %d pages, checkpoint %d", err, h.pages, storedCheckpoint(t, r))
	}

	// A needed nonce whose exec is not final keeps the walk reading.
	r = newRheaTestRig(t)
	r.chain.execTx("tx5", rheaTestMCA, 5, false, true)
	r.chain.execTx("tx4", rheaTestMCA, 4, true, true)
	r.history.add(rhea.HistoryTypeRelayer, "tx4")
	r.history.add(rhea.HistoryTypeRelayer, "tx5")
	acct = rheaTestAccount(t, r, 5)
	if err := r.eng.walkNonces(tCtx, acct, 6); err == nil || !strings.Contains(err.Error(), "not complete") || storedCheckpoint(t, r) != 5 {
		t.Fatalf("non-final exec: %v, checkpoint %d", err, storedCheckpoint(t, r))
	}
}

// TestRheaForeignExecs records an exec signed by this wallet's lending key
// that matches no local operation, without closing the gate, and ignores
// execs matching a local operation.
func TestRheaForeignExecs(t *testing.T) {
	walk := func(foreign bool) *db.RheaAccount {
		r, op := submittedWithdraw(t)
		if foreign {
			// The operation belongs to another MCA, as if this business was
			// signed by another installation on the same seed.
			moved := r.op(t, op.ID)
			moved.MCA = "rhea000001.multica.near"
			if err := r.rig.db.StoreRheaOp(moved); err != nil {
				t.Fatal(err)
			}
		}
		r.chain.execTx("below", rheaTestMCA, 89, true, true)
		r.chain.execTree("ourtx", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
		h := r.eng.history.(*fakeRheaHistory)
		h.add(rhea.HistoryTypeRelayer, "below")
		h.add(rhea.HistoryTypeRelayer, "ourtx")
		acct, err := r.rig.db.RheaAccount(rhea.Mainnet.AccountManager, 1, string(r.id))
		if err != nil {
			t.Fatal(err)
		}
		for range 2 { // a second walk adds no duplicate
			acct.VerifiedBelow = 90
			if err := r.rig.db.StoreRheaAccount(acct); err != nil {
				t.Fatal(err)
			}
			if err := r.eng.walkNonces(tCtx, acct, 91); err != nil {
				t.Fatalf("walk: %v", err)
			}
		}
		acct, err = r.rig.db.RheaAccount(rhea.Mainnet.AccountManager, 1, string(r.id))
		if err != nil {
			t.Fatal(err)
		}
		return acct
	}
	if acct := walk(true); len(acct.ForeignExecs) != 1 || acct.ForeignExecs[0] != (db.RheaForeignExec{Nonce: 90, TxHash: "ourtx"}) || acct.VerifiedBelow != 91 {
		t.Fatalf("foreign exec: %+v, checkpoint %d", acct.ForeignExecs, acct.VerifiedBelow)
	}
	if acct := walk(false); len(acct.ForeignExecs) != 0 {
		t.Fatalf("local exec recorded as foreign: %+v", acct.ForeignExecs)
	}
}

// TestRheaCreationProofEmptyList voids a no-account proof when 1Click
// replaces the transaction list with an empty one, and never establishes a
// proof from a stored list when the status cannot be read.
func TestRheaCreationProofEmptyList(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	setResolved(t, m, rheaVerifier, rhea.Mainnet.AccountManager, "0")
	refunded, _ := json.Marshal(m)
	rig := func(withStatus bool) (*supplyRig, rheaIdentity) {
		r := newSupplyRig(t, true)
		id := r.rig.core.rheaIdentities()[0]
		r.chain.txs[createTxHash] = refunded
		if withStatus {
			r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
		}
		op := &RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			CreatedAt: time.Now(),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusSuccess,
				CustomRecipientMsg: msg, NearTxHashes: []string{createTxHash}, IntentHashes: []string{createIntentHash}, Deadline: time.Now().Add(-time.Minute),
			},
		}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		return r, id
	}
	poll := func(r *supplyRig) *RheaOp {
		t.Helper()
		op, err := r.rig.db.RheaOp("op")
		if err != nil {
			t.Fatal(err)
		}
		_ = r.eng.pollSupply(tCtx, op)
		if op, err = r.rig.db.RheaOp("op"); err != nil {
			t.Fatal(err)
		}
		return op
	}

	r, id := rig(true)
	if got := poll(r); got.NoAccountProof == nil {
		t.Fatalf("no proof: %s", got.Notes)
	}
	r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess)
	r.elapse(rheaAttrMaxDelay)
	got := poll(r)
	if len(got.Leg.NearTxHashes) != 0 || got.NoAccountProof != nil || got.EvidenceFinal || got.State != db.RheaStateDeliveryUnresolved {
		t.Fatalf("empty list kept evidence: hashes %v proof %+v final %t", got.Leg.NearTxHashes, got.NoAccountProof, got.EvidenceFinal)
	}
	if err := r.eng.checkCreationGuard(id); err == nil {
		t.Fatalf("creation guard released on an empty list")
	}
	active, _ := r.rig.db.ActiveRheaOps()
	if err := supplyDelivering(active, "rhea000001.multica.near", usdtToken); err == nil {
		t.Fatalf("sweep allowed on an empty list")
	}
	if _, err := r.rig.core.RheaDismissOp("op"); err == nil {
		t.Fatalf("dismissed on an empty list")
	}

	// The status is unavailable: the stored list is attributed, final, but
	// proves nothing.
	r, id = rig(false)
	got = poll(r)
	if got.NoAccountProof != nil || !got.EvidenceFinal {
		t.Fatalf("stale list: proof %+v final %t (%s)", got.NoAccountProof, got.EvidenceFinal, got.Notes)
	}
	if err := r.eng.checkCreationGuard(id); err == nil {
		t.Fatalf("creation guard released from a stale list")
	}
}

// TestRheaWithdrawMissingExecNotFinal keeps an unattributed withdrawal off
// final evidence, and so not dismissable, until the exec that consumed its
// nonce has been read: an empty history, or one holding only an older exec,
// does not account for the nonce.
func TestRheaWithdrawMissingExecNotFinal(t *testing.T) {
	for _, name := range []string{"empty history", "older exec only"} {
		r, op := submittedWithdraw(t)
		r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
		if name == "older exec only" {
			r.chain.execTx("oldtx", rheaTestMCA, 89, true, true)
			r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "oldtx")
		}
		r.eng.pollOps(tCtx)
		got := r.op(t, op.ID)
		if got.State != db.RheaStateNonceConsumedUnattributed || got.EvidenceFinal {
			t.Fatalf("%s: %s final %t", name, got.State, got.EvidenceFinal)
		}
		if _, err := r.rig.core.RheaDismissOp(op.ID); err == nil {
			t.Fatalf("%s: dismissed without the consumed nonce's exec", name)
		}
	}
}

// TestRheaErrorBackoff backs off every failed pass of a resolving
// operation, capping a business that may still be admitted at the
// resubmission interval.
func TestRheaErrorBackoff(t *testing.T) {
	// An unattributed withdrawal whose nonce cannot be read.
	r, op := submittedWithdraw(t)
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool { o.State = db.RheaStateNonceConsumedUnattributed; return true }); err != nil {
		t.Fatal(err)
	}
	r.chain.mtx.Lock()
	r.chain.viewErr[rheaTestMCA+" get_nonce"] = errors.New("unreachable")
	r.chain.mtx.Unlock()
	r.sub.statusCalls = 0
	r.eng.pollOps(tCtx)
	r.eng.pollOps(tCtx)
	if r.sub.statusCalls != 1 {
		t.Fatalf("%d batch status reads on consecutive polls after a nonce read error", r.sub.statusCalls)
	}
	ops, _ := r.rig.core.RheaOps()
	if len(ops) != 1 || ops[0].RetryAt == nil || !ops[0].RetryAt.After(r.eng.now()) {
		t.Fatalf("retryAt not shown: %+v", ops[0].RetryAt)
	}
	if stored := r.op(t, op.ID); stored.RetryAt != nil {
		t.Fatalf("retryAt stored")
	}

	// A pending submission backs off at most the resubmission interval.
	r, op = submittedWithdraw(t)
	r.chain.mtx.Lock()
	r.chain.viewErr[rheaTestMCA+" get_nonce"] = errors.New("unreachable")
	r.chain.mtx.Unlock()
	for i := range 8 {
		r.elapse(rheaResubmitInterval)
		r.eng.pollOps(tCtx)
		at, ok := r.eng.retryAt(op.ID)
		if !ok || at.Sub(r.eng.now()) > rheaResubmitInterval {
			t.Fatalf("pass %d: pending submission backed off %t, %s", i, ok, at.Sub(r.eng.now()))
		}
	}

	// The exec's market cannot be read.
	r, op = submittedWithdraw(t)
	batchReports(r, "exectx")
	r.chain.execTree("exectx", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
	r.chain.mtx.Lock()
	r.chain.viewErr[rhea.Mainnet.Burrow+" get_asset"] = errors.New("unreachable")
	r.chain.mtx.Unlock()
	r.eng.pollOps(tCtx)
	calls := r.chain.txCalls
	r.eng.pollOps(tCtx)
	if _, ok := r.eng.retryAt(op.ID); !ok || r.chain.txCalls != calls {
		t.Fatalf("market read error not backed off: %d more lookups", r.chain.txCalls-calls)
	}

	// The 1Click status of a refunded leg cannot be read.
	r, op = submittedWithdraw(t)
	batchReports(r, "exectx")
	r.chain.execTree("exectx", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.eng.pollOps(tCtx)
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool { o.State = intents.StatusRefunded; return true }); err != nil {
		t.Fatal(err)
	}
	r.mock.mtx.Lock()
	delete(r.mock.statuses, supplyDepositAddr)
	r.mock.statusReads = 0
	r.mock.mtx.Unlock()
	r.eng.pollOps(tCtx)
	r.eng.pollOps(tCtx)
	r.mock.mtx.Lock()
	reads := r.mock.statusReads
	r.mock.mtx.Unlock()
	if reads != 1 {
		t.Fatalf("%d status reads after a status error", reads)
	}

	// A sweep's exec cannot be read on reattribution.
	r = newSweepRig(t)
	sop, err := r.rig.core.RheaSweepExecute(tPW, usdcTokenForTest, sweepDest(), "", 4950000, sweepOutFee)
	if err != nil {
		t.Fatal(err)
	}
	batchReports(r, "sweeptx")
	r.chain.sweepOutTree("sweeptx", execArgs(t, sop.Relayer.SignedRequest), sweepOutFee, "", false)
	r.eng.pollOps(tCtx)
	if got := r.op(t, sop.ID); got.State != db.RheaStateExecuted {
		t.Fatalf("sweep %s", got.State)
	}
	r.elapse(rheaAttrMaxDelay)
	r.chain.mtx.Lock()
	r.chain.txErr["sweeptx"] = errors.New("unreachable")
	r.chain.mtx.Unlock()
	r.eng.pollOps(tCtx)
	calls = r.chain.txCalls
	r.eng.pollOps(tCtx)
	if r.chain.txCalls != calls {
		t.Fatalf("sweep scan error not backed off: %d more lookups", r.chain.txCalls-calls)
	}
}

// TestRheaSupplyRefundFromProcessing attributes a 1Click REFUNDED report
// that carries NEAR transactions before adopting it, starting from an
// operation that never saw SUCCESS: the refund ends the operation only on
// the verifier-refund or no-delivery proof.
func TestRheaSupplyRefundFromProcessing(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	edit := func(f func(m map[string]any)) []byte {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		f(m)
		b, _ := json.Marshal(m)
		return b
	}
	var last *supplyRig
	run := func(name string, tx []byte, hashes ...string) *RheaOp {
		t.Helper()
		r := newSupplyRig(t, false)
		last = r
		if tx != nil {
			r.chain.txs[createTxHash] = tx
		}
		id := r.rig.core.rheaIdentities()[0]
		op := &RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusProcessing,
				CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour), DepositTxID: "deposit-only",
			},
		}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusRefunded, []string{createIntentHash}, hashes...)
		if err := r.eng.pollSupply(tCtx, op); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := r.rig.db.RheaOp("op")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// The chain shows the delivery kept and supplied: the refund report
	// is not adopted.
	if got := run("kept", raw, createTxHash); got.State == intents.StatusRefunded || !got.Leg.Received {
		t.Fatalf("kept delivery: %s received %t (%s)", got.State, got.Leg.Received, got.Notes)
	}

	// The delivery returned to the verifier in full.
	back := edit(func(m map[string]any) { setResolved(t, m, rheaVerifier, rhea.Mainnet.AccountManager, "0") })
	if got := run("verifier refund", back, createTxHash); got.State != intents.StatusRefunded || !got.Leg.VerifierRefunded {
		t.Fatalf("verifier refund: %s (%s)", got.State, got.Notes)
	}

	// Evidence that is final but shows no delivery proves no refund: a
	// final transaction carrying no delivery to the recipient (a refund
	// payout), or a list holding only the operation's own deposit. Either
	// leaves the operation unresolved and its evidence not final (no
	// delivery is located), so it holds the creation guard and cannot be
	// dismissed.
	held := func(name string, got *RheaOp) {
		t.Helper()
		if got.State != db.RheaStateDeliveryUnresolved || !got.Active() || got.NoAccountProof != nil {
			t.Fatalf("%s: %s proof %+v (%s)", name, got.State, got.NoAccountProof, got.Notes)
		}
		if err := last.eng.checkCreationGuard(last.rig.core.rheaIdentities()[0]); err == nil {
			t.Fatalf("%s: creation guard released", name)
		}
		if _, err := last.rig.core.RheaDismissOp("op"); err == nil {
			t.Fatalf("%s: creation dismissed without a no-account proof", name)
		}
	}
	payout := edit(func(m map[string]any) {
		for _, o := range m["receipts_outcome"].([]any) {
			out := o.(map[string]any)["outcome"].(map[string]any)
			for i, l := range out["logs"].([]any) {
				if s := l.(string); strings.Contains(s, `"ft_withdraw"`) {
					out["logs"].([]any)[i] = strings.Replace(s, `"receiver_id":"multica.near"`, `"receiver_id":"refund.near"`, 1)
				}
			}
		}
	})
	held("refund payout", run("refund payout", payout, createTxHash))
	held("deposit only", run("deposit only", nil, "deposit-only"))

	// A transaction that cannot be read proves nothing.
	if got := run("unreadable", nil, "unknownhash"); got.State != db.RheaStateDeliveryUnresolved || !got.Active() {
		t.Fatalf("unreadable: %s (%s)", got.State, got.Notes)
	}

	// No transactions at all: the report is adopted as before.
	if got := run("no transactions", nil); got.State != intents.StatusRefunded {
		t.Fatalf("no transactions: %s (%s)", got.State, got.Notes)
	}
}

// TestRheaSupplyDeliveryBinding binds a supply's credited delivery to the
// intent hashes 1Click reported for it, claims each delivery for one
// operation whichever is attributed first, and holds the delivery to the
// accepted floor and the previewed creation fee.
func TestRheaSupplyDeliveryBinding(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	const addrA, addrB = supplyDepositAddr, "0000000000000000000000000000000000000000000000000000000000000def"
	newRig := func() *supplyRig {
		r := newSupplyRig(t, false)
		r.chain.txs[createTxHash] = raw
		return r
	}
	store := func(r *supplyRig, id, addr string, f func(*RheaOp)) {
		t.Helper()
		op := &RheaOp{
			ID: id, Kind: db.RheaOpSupply, State: db.RheaStateDelivered, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Leg: &db.RheaLeg{
				DepositAddress: addr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusSuccess,
				CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour),
			},
		}
		if f != nil {
			f(op)
		}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(r *supplyRig, id string) *RheaOp {
		t.Helper()
		op, err := r.rig.db.RheaOp(id)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.eng.pollSupply(tCtx, op)
		if op, err = r.rig.db.RheaOp(id); err != nil {
			t.Fatal(err)
		}
		return op
	}
	credited := func(name string, op *RheaOp) {
		t.Helper()
		if op.State != db.RheaStateSupplied || op.Leg.CreditedTx != createTxHash || op.Leg.CreditedIntent != createIntentHash {
			t.Fatalf("%s: %s credited %q/%q (%s)", name, op.State, op.Leg.CreditedTx, op.Leg.CreditedIntent, op.Notes)
		}
	}
	held := func(name string, op *RheaOp, why string) {
		t.Helper()
		if op.State != db.RheaStateDeliveryUnresolved || op.Leg.CreditedTx != "" || !strings.Contains(op.Notes, why) {
			t.Fatalf("%s: %s credited %q (%s)", name, op.State, op.Leg.CreditedTx, op.Notes)
		}
	}

	// A is given B's transaction with its own intent hash; only B's intent
	// hash authorizes the delivery, in either attribution order.
	for _, aFirst := range []bool{true, false} {
		r := newRig()
		store(r, "A", addrA, nil)
		store(r, "B", addrB, nil)
		r.mock.setStatusIntents(addrA, intents.StatusSuccess, []string{"A-intent"}, createTxHash)
		r.mock.setStatusIntents(addrB, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
		var a, b *RheaOp
		if aFirst {
			a, b = poll(r, "A"), poll(r, "B")
		} else {
			b, a = poll(r, "B"), poll(r, "A")
		}
		held(fmt.Sprintf("A, A first %t", aFirst), a, "not one reported for this swap")
		credited(fmt.Sprintf("B, A first %t", aFirst), b)
	}

	// Both lists copied: the delivery is credited once, to whichever
	// operation is attributed first, and the other stays unresolved.
	for _, aFirst := range []bool{true, false} {
		r := newRig()
		store(r, "A", addrA, nil)
		store(r, "B", addrB, nil)
		r.mock.setStatusIntents(addrA, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
		r.mock.setStatusIntents(addrB, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
		first, second := "A", "B"
		if !aFirst {
			first, second = "B", "A"
		}
		credited(first, poll(r, first))
		held(second, poll(r, second), "already credited to operation "+first)
	}

	// The event's intent hash is required.
	r := newRig()
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	removed := false
	for _, o := range m["receipts_outcome"].([]any) {
		out := o.(map[string]any)["outcome"].(map[string]any)
		for i, l := range out["logs"].([]any) {
			if s := l.(string); strings.Contains(s, `"ft_withdraw"`) {
				out["logs"].([]any)[i] = strings.Replace(s, `"intent_hash":"`+createIntentHash+`",`, "", 1)
				removed = out["logs"].([]any)[i] != s
			}
		}
	}
	if !removed {
		t.Fatal("intent hash not removed from the fixture")
	}
	r.chain.txs[createTxHash], _ = json.Marshal(m)
	store(r, "A", addrA, nil)
	r.mock.setStatusIntents(addrA, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
	held("no intent hash", poll(r, "A"), "not one reported for this swap")

	// No intent list at all leaves the delivery unattributed.
	r = newRig()
	store(r, "A", addrA, nil)
	r.mock.setStatusIntents(addrA, intents.StatusSuccess, nil, createTxHash)
	held("no intent list", poll(r, "A"), "not one reported for this swap")

	// A delivery below the accepted floor (629935 delivered).
	r = newRig()
	store(r, "A", addrA, func(op *RheaOp) { op.MinDelivered = "629936" })
	r.mock.setStatus(addrA, intents.StatusSuccess, createTxHash)
	held("below the floor", poll(r, "A"), "below the accepted floor")
	r = newRig()
	store(r, "A", addrA, func(op *RheaOp) { op.MinDelivered = "629935" })
	r.mock.setStatus(addrA, intents.StatusSuccess, createTxHash)
	credited("at the floor", poll(r, "A"))

	// Account manager fees of 600000 against the previewed creation fee.
	r = newRig()
	store(r, "A", addrA, func(op *RheaOp) { op.CreationFee = "500000" })
	r.mock.setStatus(addrA, intents.StatusSuccess, createTxHash)
	if got := poll(r, "A"); got.State != db.RheaStateSupplied || !strings.Contains(got.Notes, "more than the previewed creation fee of 500000") {
		t.Fatalf("fee above the preview: %s (%s)", got.State, got.Notes)
	}
	warned := 0
	for len(r.notes) > 0 {
		if n := <-r.notes; n.Severity() == db.WarningLevel && strings.Contains(n.Subject(), "cost more than previewed") {
			warned++
		}
	}
	if warned != 1 {
		t.Fatalf("%d warnings for fees above the preview", warned)
	}
	r = newRig()
	store(r, "A", addrA, func(op *RheaOp) { op.CreationFee = "600000" })
	r.mock.setStatus(addrA, intents.StatusSuccess, createTxHash)
	if got := poll(r, "A"); got.State != db.RheaStateSupplied || strings.Contains(got.Notes, "creation fee") {
		t.Fatalf("fee at the preview: %s (%s)", got.State, got.Notes)
	}

	// Lists over the bound are not read; repeats are dropped first.
	r = newRig()
	store(r, "A", addrA, nil)
	long := make([]string, rheaMaxReportedHashes+1)
	for i := range long {
		long[i] = fmt.Sprintf("tx%d", i)
	}
	r.mock.setStatusIntents(addrA, intents.StatusSuccess, []string{createIntentHash}, long...)
	got := poll(r, "A")
	if got.State != db.RheaStateDeliveryUnresolved || !strings.Contains(got.Notes, "more than") || len(got.Leg.NearTxHashes) != rheaMaxReportedHashes+1 {
		t.Fatalf("long list: %s %d hashes (%s)", got.State, len(got.Leg.NearTxHashes), got.Notes)
	}
	r = newRig()
	store(r, "A", addrA, nil)
	dups := make([]string, 2*rheaMaxReportedHashes)
	for i := range dups {
		dups[i] = createTxHash
	}
	r.mock.setStatusIntents(addrA, intents.StatusSuccess, []string{createIntentHash, createIntentHash, ""}, dups...)
	got = poll(r, "A")
	credited("repeated hashes", got)
	if len(got.Leg.NearTxHashes) != 1 || len(got.Leg.IntentHashes) != 1 {
		t.Fatalf("repeats kept: %v %v", got.Leg.NearTxHashes, got.Leg.IntentHashes)
	}
}

// TestRheaSupplyIntentListChange replaces both stored lists when either
// changes, and recomputes the evidence: a stored intent list never
// authorizes a new transaction list, nor an old transaction list a new
// intent list.
func TestRheaSupplyIntentListChange(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	setResolved(t, m, rheaVerifier, rhea.Mainnet.AccountManager, "0")
	back, _ := json.Marshal(m)

	r := newSupplyRig(t, false)
	r.chain.txs[createTxHash] = back
	if err := r.rig.db.StoreRheaOp(&RheaOp{
		ID: "op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, TokenID: usdtToken, Creation: true,
		AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
		Leg: &db.RheaLeg{
			DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusSuccess,
			CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour),
		},
	}); err != nil {
		t.Fatal(err)
	}
	poll := func() *RheaOp {
		t.Helper()
		op, _ := r.rig.db.RheaOp("op")
		_ = r.eng.pollSupply(tCtx, op)
		op, _ = r.rig.db.RheaOp("op")
		return op
	}
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
	if got := poll(); !got.Leg.VerifierRefunded {
		t.Fatalf("no refund proof: %s", got.Notes)
	}
	// Only the intent list changes.
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusRefunded, []string{"other-intent"}, createTxHash)
	r.elapse(rheaAttrMaxDelay)
	got := poll()
	if got.State != db.RheaStateDeliveryUnresolved || got.Leg.VerifierRefunded || len(got.Leg.IntentHashes) != 1 ||
		got.Leg.IntentHashes[0] != "other-intent" {
		t.Fatalf("intent change kept the proof: %s %v refunded %t (%s)", got.State, got.Leg.IntentHashes,
			got.Leg.VerifierRefunded, got.Notes)
	}
	// An intent list cleared to empty clears the stored one as well.
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusRefunded, nil, createTxHash)
	r.elapse(rheaAttrMaxDelay)
	if got = poll(); len(got.Leg.IntentHashes) != 0 || got.State == intents.StatusRefunded {
		t.Fatalf("empty intent list: %v %s", got.Leg.IntentHashes, got.State)
	}
}

// TestRheaStatusQuoteMismatch rejects a status whose quote describes a
// different swap than the committed one.
func TestRheaStatusQuoteMismatch(t *testing.T) {
	leg := &db.RheaLeg{
		DepositAddress: "0xd1d3Af820fb4606C8dd1aeb4ddd8fDE743510EB2", OriginAsset: "nep141:a", DestAsset: "nep141:b",
		AmountIn: "200000000", Recipient: "rhea001647.multica.near", CustomRecipientMsg: "m",
	}
	status := func(f func(q *intents.QuoteResponse)) *intents.StatusResponse {
		q := &intents.QuoteResponse{}
		q.Quote.DepositAddress = "0xD1D3af820fb4606c8dd1aeb4ddd8fde743510eb2"
		q.Quote.AmountIn = "200000000"
		q.Request.OriginAsset, q.Request.DestinationAsset = "nep141:a", "nep141:b"
		q.Request.Recipient, q.Request.CustomRecipientMsg = "rhea001647.multica.near", "m"
		if f != nil {
			f(q)
		}
		return &intents.StatusResponse{QuoteResponse: q}
	}
	if err := statusMatchesLeg(status(nil), leg); err != nil {
		t.Fatalf("matching quote rejected: %v", err)
	}
	if err := statusMatchesLeg(&intents.StatusResponse{}, leg); err != nil {
		t.Fatalf("status without a quote rejected: %v", err)
	}
	for name, f := range map[string]func(q *intents.QuoteResponse){
		"deposit address": func(q *intents.QuoteResponse) { q.Quote.DepositAddress = "0xother" },
		"origin asset":    func(q *intents.QuoteResponse) { q.Request.OriginAsset = "nep141:x" },
		"dest asset":      func(q *intents.QuoteResponse) { q.Request.DestinationAsset = "nep141:x" },
		"amount":          func(q *intents.QuoteResponse) { q.Quote.AmountIn = "1" },
		"recipient":       func(q *intents.QuoteResponse) { q.Request.Recipient = "rhea000002.multica.near" },
		"message":         func(q *intents.QuoteResponse) { q.Request.CustomRecipientMsg = "n" },
	} {
		if err := statusMatchesLeg(status(f), leg); err == nil {
			t.Errorf("%s: mismatch accepted", name)
		}
	}
}

// TestRheaSupplyReceivedRecomputed derives the received mark from the
// current lists: a list that drops the kept delivery clears it, while a
// kept delivery that turns unreadable, which also clears it, still lets no
// refund through.
func TestRheaSupplyReceivedRecomputed(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	setResolved(t, m, rheaVerifier, rhea.Mainnet.AccountManager, "0")
	back, _ := json.Marshal(m)
	// The returned delivery under its own hash.
	back = []byte(strings.ReplaceAll(string(back), createTxHash, "backtx"))

	r := newSupplyRig(t, false)
	r.chain.txs[createTxHash] = raw
	r.chain.txs["backtx"] = back
	if err := r.rig.db.StoreRheaOp(&RheaOp{
		ID: "op", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, TokenID: usdtToken, Creation: true,
		AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
		Leg: &db.RheaLeg{
			DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusSuccess,
			CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour),
		},
	}); err != nil {
		t.Fatal(err)
	}
	poll := func() *RheaOp {
		t.Helper()
		op, _ := r.rig.db.RheaOp("op")
		_ = r.eng.pollSupply(tCtx, op)
		r.elapse(rheaAttrMaxDelay)
		op, _ = r.rig.db.RheaOp("op")
		return op
	}
	// Kept and supplied: SUPPLIED is terminal, so the op is reset to
	// unresolved to model a list 1Click later corrects.
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
	if got := poll(); !got.Leg.Received {
		t.Fatalf("kept delivery not marked received: %s (%s)", got.State, got.Notes)
	}
	if _, err := r.eng.updateOp("op", func(o *RheaOp) bool { o.State = db.RheaStateDeliveryUnresolved; return true }); err != nil {
		t.Fatal(err)
	}

	// The kept delivery turns unreadable under the same list: the mark
	// clears, and the refund report is still not adopted.
	delete(r.chain.txs, createTxHash)
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusRefunded, []string{createIntentHash}, createTxHash)
	if got := poll(); got.State == intents.StatusRefunded || got.Leg.Received || got.Leg.VerifierRefunded {
		t.Fatalf("unreadable delivery: %s received %t refunded %t", got.State, got.Leg.Received, got.Leg.VerifierRefunded)
	}

	// A corrected list naming only the returned delivery.
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusRefunded, []string{createIntentHash}, "backtx")
	if got := poll(); got.State != intents.StatusRefunded || got.Leg.Received || !got.Leg.VerifierRefunded {
		t.Fatalf("corrected list: %s received %t refunded %t (%s)", got.State, got.Leg.Received, got.Leg.VerifierRefunded, got.Notes)
	}
}
