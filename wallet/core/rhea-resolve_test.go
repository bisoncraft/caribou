//go:build !harness && !botlive

package core

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/eth/evmkey"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
	"github.com/ethereum/go-ethereum/crypto"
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

// signAsIdentity signs a business's canonical bytes with the rig's lending
// key, as another installation with the same seed would.
func signAsIdentity(t *testing.T, r *withdrawRig, biz []byte) string {
	t.Helper()
	crypter, err := r.rig.core.encryptionKey(tPW)
	if err != nil {
		t.Fatal(err)
	}
	appSeed, err := crypter.Decrypt(r.rig.core.creds().EncSeed)
	if err != nil {
		t.Fatal(err)
	}
	evmSeed, _ := AssetSeedAndPass(rheaEVMSeedAssetID, appSeed)
	raw, zero, err := evmkey.PrivKeyFromSeedAccount(evmSeed, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer zero()
	priv, err := crypto.ToECDSA(raw)
	if err != nil {
		t.Fatal(err)
	}
	if rhea.IdentityFromAddress(crypto.PubkeyToAddress(priv.PublicKey)) != r.id {
		t.Fatal("derived key is not the rig's identity")
	}
	return signPersonalWith(t, priv, biz)
}

// signPersonalWith produces an EIP-191 signature over msg with priv, in
// the form an MCA expects (v in {27, 28}, hex without 0x).
func signPersonalWith(t *testing.T, priv *ecdsa.PrivateKey, msg []byte) string {
	t.Helper()
	hash := crypto.Keccak256([]byte(fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(msg))), msg)
	sig, err := crypto.Sign(hash, priv)
	if err != nil {
		t.Fatal(err)
	}
	sig[64] += 27
	return hex.EncodeToString(sig)
}

// supersedingArgs builds exec arguments for the operation's business with
// edit applied, signed over the edited business's canonical bytes by the
// operation's identity: a different business at the same nonce.
func supersedingArgs(t *testing.T, r *withdrawRig, op *RheaOp, edit func(m map[string]any)) []byte {
	t.Helper()
	args, err := rhea.ParseExecArgs(execArgsWith(t, op.Relayer.SignedRequest, signatureOf(t, op.Relayer.SignedRequest), edit))
	if err != nil {
		t.Fatal(err)
	}
	biz, err := args.Business.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return execArgsWith(t, op.Relayer.SignedRequest, signAsIdentity(t, r, biz), edit)
}

// otherWalletArgs builds exec arguments for the operation's business with
// edit applied, signed over the edited business's canonical bytes by priv,
// under the signer wallet claimed: another wallet registered on the MCA
// when claimed is priv's own address.
func otherWalletArgs(t *testing.T, r *withdrawRig, op *RheaOp, priv *ecdsa.PrivateKey, claimed rhea.Identity,
	edit func(m map[string]any)) []byte {
	t.Helper()
	args, err := rhea.ParseExecArgs(execArgsWith(t, op.Relayer.SignedRequest, signatureOf(t, op.Relayer.SignedRequest), edit))
	if err != nil {
		t.Fatal(err)
	}
	biz, err := args.Business.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	out := string(execArgsWith(t, op.Relayer.SignedRequest, signPersonalWith(t, priv, biz), edit))
	from := `"signer_wallet":` + r.id.Wallet().String()
	if !strings.Contains(out, from) {
		t.Fatal("signer wallet not found")
	}
	return []byte(strings.Replace(out, from, `"signer_wallet":`+claimed.Wallet().String(), 1))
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
	otherBusiness := func(t *testing.T, r *withdrawRig, op *RheaOp) []byte {
		return supersedingArgs(t, r, op, func(m map[string]any) { m["deadline"] = "1" })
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
	args := otherBusiness(t, r, op)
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
	r.chain.execTree("othertx", otherBusiness(t, r, op), true, fullSteps)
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
		_, err := testWithdrawExecute(r.rig.core, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750")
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
	if _, err := testWithdrawExecute(r.rig.core, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750"); err == nil ||
		!strings.Contains(err.Error(), "already used nonce 90") {
		t.Fatalf("nonce reuse: %v", err)
	}
	used.State = db.RheaStateNotExecuted
	if err := r.rig.db.StoreRheaOp(used); err != nil {
		t.Fatal(err)
	}
	if _, err := testWithdrawExecute(r.rig.core, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750"); err != nil {
		t.Fatalf("nonce of a NOT_EXECUTED operation: %v", err)
	}
}

// TestRheaDismissOp dismisses an unresolved operation only on final
// evidence, keeps its record, is idempotent, and is never overwritten by a
// poll that was in flight.
func TestRheaDismissOp(t *testing.T) {
	r, op := submittedWithdraw(t)
	c := r.rig.core
	if _, err := c.RheaDismissOp(tCtx, op.ID); err == nil || !strings.Contains(err.Error(), "cannot be dismissed") {
		t.Fatalf("pending withdrawal dismissed: %v", err)
	}
	if _, err := c.RheaDismissOp(tCtx, "nonexistent"); err == nil {
		t.Fatalf("unknown operation dismissed")
	}
	// An exec at the nonce carrying the business under a signature that
	// does not recover, with the full history read, proves nothing: the
	// operation is unattributed, never on final evidence, and cannot be
	// dismissed.
	other := strings.Replace(string(execArgs(t, op.Relayer.SignedRequest)), `"signature":"`, `"signature":"00`, 1)
	r.chain.execTree("othertx", []byte(other), true, fullSteps)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "othertx")
	r.eng.pollOps(tCtx)
	if got := r.op(t, op.ID); got.State != db.RheaStateNonceConsumedUnattributed || got.EvidenceFinal {
		t.Fatalf("unattributed: %s final %t (%s)", got.State, got.EvidenceFinal, got.Notes)
	}
	if _, err := c.RheaDismissOp(tCtx, op.ID); err == nil || !strings.Contains(err.Error(), "cannot be dismissed") {
		t.Fatalf("unattributed operation dismissed: %v", err)
	}
	// A leg refund that could not be attributed, on final evidence.
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.State, o.EvidenceFinal = intents.StatusRefunded, true
		return true
	}); err != nil {
		t.Fatal(err)
	}
	before := r.op(t, op.ID)

	got, err := c.RheaDismissOp(tCtx, op.ID)
	if err != nil {
		t.Fatalf("RheaDismissOp: %v", err)
	}
	stored := r.op(t, op.ID)
	if got.Dismissal == nil || stored.Dismissal == nil || stored.Active() || !stored.Terminal() ||
		stored.State != before.State || stored.Amount != before.Amount || stored.Fee != before.Fee || stored.Notes != before.Notes {
		t.Fatalf("dismissed: %+v", stored)
	}
	// The note says the dismissal moved nothing, repeats the operation's last
	// notes, and says what is not recorded.
	if n := stored.Dismissal.Note; !strings.Contains(n, "Dismissing moved no funds.") || strings.Contains(n, "no funds moved") ||
		(before.Notes != "" && !strings.Contains(n, strings.TrimSuffix(before.Notes, "."))) || !strings.Contains(n, "could not be attributed") {
		t.Fatalf("dismissal note %q (notes %q)", n, before.Notes)
	}
	again, err := c.RheaDismissOp(tCtx, op.ID)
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
	if _, err := c.RheaDismissOp(tCtx, "notfinal"); err == nil || !strings.Contains(err.Error(), "evidence is final") {
		t.Fatalf("dismissal without final evidence: %v", err)
	}
	if _, err := c.RheaDismissOp(tCtx, "creation"); err == nil || !strings.Contains(err.Error(), "may still create") {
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
		if _, err := r.rig.core.RheaDismissOp(tCtx, got.ID); err == nil {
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

	// A union over the bound leaves dropped transactions unread, so the
	// current delivery's final evidence proves nothing about the account.
	r, id = rig(past)
	op, _ := r.rig.db.RheaOp("op")
	for i := range rheaMaxReportedHashes {
		op.Leg.ListedNearTxHashes = append(op.Leg.ListedNearTxHashes, fmt.Sprintf("h%d", i))
	}
	op.Leg.ListedNearTxHashes = append(op.Leg.ListedNearTxHashes, createTxHash)
	op.Leg.SawNearHashes, op.Leg.ListedComplete = true, true
	if err := r.rig.db.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
	held(t, "union over the bound", r, id, poll(r))

	r, id = rig(past)
	got := poll(r)
	if p := got.NoAccountProof; p == nil || p.DeliveryTx != createTxHash || p.BlockHeight != rheaTestBlockHeight || p.BlockHash != rheaTestBlockHash {
		t.Fatalf("no proof: %+v (%s)", got.NoAccountProof, got.Notes)
	}
	if err := r.eng.checkCreationGuard(id); err != nil {
		t.Fatalf("creation guard held after the proof: %v", err)
	}
	active, _ := r.rig.db.ActiveRheaOps()
	if err := supplyDelivering(active, "rhea000001.multica.near", "", rhea.Mainnet.AccountManager, usdtToken); err != nil {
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
	if _, err := r.rig.core.RheaDismissOp(tCtx, "op"); err != nil {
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

	// A foreign exec that can't be saved leaves the checkpoint where it
	// was, and the next walk records it.
	for _, fail := range []string{"operations read", "account store"} {
		r, op := submittedWithdraw(t)
		moved := r.op(t, op.ID)
		moved.MCA = "rhea000001.multica.near"
		if err := r.rig.db.StoreRheaOp(moved); err != nil {
			t.Fatal(err)
		}
		r.chain.execTx("below", rheaTestMCA, 89, true, true)
		r.chain.execTree("ourtx", execArgs(t, op.Relayer.SignedRequest), true, fullSteps)
		h := r.eng.history.(*fakeRheaHistory)
		h.add(rhea.HistoryTypeRelayer, "below")
		h.add(rhea.HistoryTypeRelayer, "ourtx")
		load := func() *db.RheaAccount {
			t.Helper()
			acct, err := r.rig.db.RheaAccount(rhea.Mainnet.AccountManager, 1, string(r.id))
			if err != nil {
				t.Fatal(err)
			}
			return acct
		}
		acct := load()
		acct.VerifiedBelow = 90
		if err := r.rig.db.StoreRheaAccount(acct); err != nil {
			t.Fatal(err)
		}
		r.rig.db.rheaMtx.Lock()
		if fail == "operations read" {
			r.rig.db.rheaOpsFails = 1
		} else {
			r.rig.db.rheaAccountStoreFails = 1
		}
		r.rig.db.rheaMtx.Unlock()
		if err := r.eng.walkNonces(tCtx, load(), 91); err == nil {
			t.Fatalf("%s failed: walk succeeded", fail)
		}
		if acct := load(); acct.VerifiedBelow != 90 || len(acct.ForeignExecs) != 0 {
			t.Fatalf("%s failed: checkpoint %d, foreign %+v", fail, acct.VerifiedBelow, acct.ForeignExecs)
		}
		if err := r.eng.walkNonces(tCtx, load(), 91); err != nil {
			t.Fatalf("%s failed, second walk: %v", fail, err)
		}
		if acct := load(); acct.VerifiedBelow != 91 || len(acct.ForeignExecs) != 1 || acct.ForeignExecs[0].Nonce != 90 {
			t.Fatalf("%s failed, second walk: checkpoint %d, foreign %+v", fail, acct.VerifiedBelow, acct.ForeignExecs)
		}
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
	if err := supplyDelivering(active, "rhea000001.multica.near", "", rhea.Mainnet.AccountManager, usdtToken); err == nil {
		t.Fatalf("sweep allowed on an empty list")
	}
	if _, err := r.rig.core.RheaDismissOp(tCtx, "op"); err == nil {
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
		if _, err := r.rig.core.RheaDismissOp(tCtx, op.ID); err == nil {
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
	sop, err := testSweepExecute(r.rig.core, tPW, usdcTokenForTest, sweepDest(), "", 4950000, sweepOutFee)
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
// operation that never saw SUCCESS: the refund ends the operation on the
// verifier-refund proof, or on 1Click's report once no listed transaction
// carries the delivery.
func TestRheaSupplyRefundFromProcessing(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	other := readRheaTestdata(t, "tx-supply-existing-Ey4MNC5d.json")
	msg := createTreeMsg(t, raw)
	// deposit, when set, is the receipt tree of the operation's own
	// deposit, read with the refund address as the sender.
	const depositSender = "wallet.near"
	var deposit []byte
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
		if deposit != nil {
			r.chain.txs["deposit-only"] = deposit
			r.chain.txSenders["deposit-only"] = depositSender
		}
		id := r.rig.core.rheaIdentities()[0]
		op := &RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusProcessing,
				CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour), DepositTxID: "deposit-only",
				RefundTo: depositSender,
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

	// Final evidence showing no delivery, a final transaction carrying no
	// delivery to the recipient (a refund payout) or a list holding only
	// the operation's own deposit read final, ends the operation on
	// 1Click's report: REFUNDED, no ledger events, and the creation guard
	// released.
	ended := func(name string, got *RheaOp) {
		t.Helper()
		if got.State != intents.StatusRefunded || got.Active() || got.ReportedEnd == nil ||
			got.ReportedEnd.Status != intents.StatusRefunded || len(got.Ledger) != 0 || got.Leg.CreditedTx != "" {
			t.Fatalf("%s: %s active %t end %+v ledger %d (%s)", name, got.State, got.Active(), got.ReportedEnd, len(got.Ledger), got.Notes)
		}
		if err := last.eng.checkCreationGuard(last.rig.core.rheaIdentities()[0]); err != nil {
			t.Fatalf("%s: creation guard held: %v", name, err)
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
	ended("refund payout", run("refund payout", payout, createTxHash))

	// The deposit is established like any other listed transaction: read
	// with its sender, final and fully reported. An unreadable or pending
	// deposit keeps the operation unresolved and the guard held.
	held := func(name string, got *RheaOp) {
		t.Helper()
		if got.State != db.RheaStateDeliveryUnresolved || !got.Active() || got.ReportedEnd != nil ||
			!strings.Contains(got.Notes, "deposit could not be established") {
			t.Fatalf("%s: %s active %t end %+v (%s)", name, got.State, got.Active(), got.ReportedEnd, got.Notes)
		}
		if err := last.eng.checkCreationGuard(last.rig.core.rheaIdentities()[0]); err == nil {
			t.Fatalf("%s: creation guard released", name)
		}
	}
	rehashed := func(final bool) []byte {
		var m map[string]any
		_ = json.Unmarshal(other, &m)
		m["transaction"].(map[string]any)["hash"] = "deposit-only"
		if !final {
			m["final_execution_status"] = "EXECUTED_OPTIMISTIC"
		}
		b, _ := json.Marshal(m)
		return b
	}
	held("unreadable deposit", run("unreadable deposit", nil, "deposit-only"))
	deposit = rehashed(false)
	held("pending deposit", run("pending deposit", nil, "deposit-only"))
	deposit = rehashed(true)
	ended("final deposit", run("final deposit", nil, "deposit-only"))
	deposit = nil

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

	// A corrected list naming only the returned delivery: the dropped,
	// unreadable transaction is still read, so the refund is not adopted.
	r.mock.setStatusIntents(supplyDepositAddr, intents.StatusRefunded, []string{createIntentHash}, "backtx")
	if got := poll(); got.State == intents.StatusRefunded || got.Leg.Received || got.Leg.VerifierRefunded ||
		!strings.Contains(got.Notes, createTxHash) {
		t.Fatalf("corrected list: %s received %t refunded %t (%s)", got.State, got.Leg.Received, got.Leg.VerifierRefunded, got.Notes)
	}
}

// TestRheaWithdrawSignerWalletCase attributes the operation's own business
// whose signer wallet the relayer re-emitted in upper case: the wallet
// binding is compared without regard to hex case.
func TestRheaWithdrawSignerWalletCase(t *testing.T) {
	r, op := submittedWithdraw(t)
	args := strings.Replace(string(execArgs(t, op.Relayer.SignedRequest)),
		`"signer_wallet":{"EVM":"`+string(r.id)+`"}`, `"signer_wallet":{"EVM":"`+strings.ToUpper(string(r.id))+`"}`, 1)
	if !strings.Contains(args, strings.ToUpper(string(r.id))) {
		t.Fatal("signer wallet not re-cased")
	}
	batchReports(r, "exectx")
	r.chain.execTree("exectx", []byte(args), true, fullSteps)
	r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
	r.eng.pollOps(tCtx)
	got := r.op(t, op.ID)
	if got.State != db.RheaStateDelivering || got.Relayer.TxHash != "exectx" {
		t.Fatalf("re-cased signer wallet: %s %s (%s)", got.State, got.Relayer.TxHash, got.Notes)
	}
	if _, err := r.rig.core.RheaDismissOp(tCtx, op.ID); err == nil {
		t.Fatalf("attributed withdrawal dismissed")
	}
}

// TestRheaWithdrawAmbiguousExec leaves a withdrawal unattributed, never on
// final evidence and never NOT_EXECUTED, when the exec admitted at its
// nonce is not provably a different business: the operation's business
// re-encoded with an extra member under the original signature, the same
// business under another signer wallet, and the same business under a
// signature that does not recover.
func TestRheaWithdrawAmbiguousExec(t *testing.T) {
	cases := map[string]func(t *testing.T, r *withdrawRig, op *RheaOp) []byte{
		"extra member": func(t *testing.T, r *withdrawRig, op *RheaOp) []byte {
			return execArgsWith(t, op.Relayer.SignedRequest, signatureOf(t, op.Relayer.SignedRequest), func(m map[string]any) {
				req := m["tx_requests"].([]any)[0].(map[string]any)
				req["FunctionCall"].(map[string]any)["memo"] = "re-encoded"
			})
		},
		"other signer wallet": func(t *testing.T, r *withdrawRig, op *RheaOp) []byte {
			return []byte(strings.Replace(string(execArgs(t, op.Relayer.SignedRequest)),
				`"signer_wallet":{"EVM":"`+string(r.id)+`"}`, `"signer_wallet":{"EVM":"0000000000000000000000000000000000000001"}`, 1))
		},
		"unrecoverable signature": func(t *testing.T, r *withdrawRig, op *RheaOp) []byte {
			return []byte(strings.Replace(string(execArgs(t, op.Relayer.SignedRequest)), `"signature":"`, `"signature":"00`, 1))
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			r, op := submittedWithdraw(t)
			args := build(t, r, op)
			if bytes.Equal(args, execArgs(t, op.Relayer.SignedRequest)) {
				t.Fatal("arguments unchanged")
			}
			// Named by the batch and found in the history, final and fully
			// reported.
			batchReports(r, "othertx")
			r.chain.execTree("othertx", args, true, fullSteps)
			r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
			r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "othertx")
			r.eng.pollOps(tCtx)
			got := r.op(t, op.ID)
			if got.State != db.RheaStateNonceConsumedUnattributed || got.EvidenceFinal || got.Relayer.SupersededBy != "" {
				t.Fatalf("%s %s final %t (%s)", got.State, got.Relayer.SupersededBy, got.EvidenceFinal, got.Notes)
			}
			if _, err := r.rig.core.RheaDismissOp(tCtx, op.ID); err == nil {
				t.Fatalf("ambiguous exec dismissed")
			}
		})
	}
}

// TestRheaSupersedeCorroborated ends a superseded withdrawal only once a
// quorum of endpoints reports the nonce consumed at a final block, on both
// the batch-named and the history-search paths.
func TestRheaSupersedeCorroborated(t *testing.T) {
	for _, viaBatch := range []bool{true, false} {
		r, op := submittedWithdraw(t)
		if viaBatch {
			batchReports(r, "othertx")
		}
		r.chain.execTree("othertx", supersedingArgs(t, r, op, func(m map[string]any) { m["deadline"] = "1" }), true, fullSteps)
		r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
		r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "othertx")

		// One endpoint still reports the nonce unconsumed.
		r.chain.allAnswers = []string{fmt.Sprintf(`"%d"`, op.Relayer.Nonce)}
		r.eng.pollOps(tCtx)
		if got := r.op(t, op.ID); got.State == db.RheaStateNotExecuted || got.Relayer.SupersededBy != "" {
			t.Fatalf("batch %t: superseded against a dissenting endpoint: %s (%s)", viaBatch, got.State, got.Notes)
		}
		// Too few endpoints answer.
		r.chain.allAnswers, r.chain.allErr = nil, errors.New("1 of 3 endpoints answered query, 2 needed")
		r.elapse(rheaAttrMaxDelay)
		r.eng.pollOps(tCtx)
		if got := r.op(t, op.ID); got.State == db.RheaStateNotExecuted {
			t.Fatalf("batch %t: superseded without a quorum: %s (%s)", viaBatch, got.State, got.Notes)
		}
		r.chain.allErr = nil
		r.chain.allAnswers = []string{fmt.Sprintf(`"%d"`, op.Relayer.Nonce+1)}
		r.elapse(rheaAttrMaxDelay)
		r.eng.pollOps(tCtx)
		if got := r.op(t, op.ID); got.State != db.RheaStateNotExecuted || got.Relayer.SupersededBy != "othertx" {
			t.Fatalf("batch %t: corroborated supersession: %s (%s)", viaBatch, got.State, got.Notes)
		}
	}
}

// TestRheaSupplyHashesThenTerminal keeps a supply unresolved when 1Click
// reports FAILED, or REFUNDED with an empty list, after it once listed NEAR
// transactions, even when an empty non-terminal status cleared the stored
// list in between and the engine restarted. The earlier list is not reused
// as proof: the kept delivery it named is never attributed. A supply that
// never listed NEAR transactions still ends on the reported status.
func TestRheaSupplyHashesThenTerminal(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	for _, terminal := range []string{intents.StatusFailed, intents.StatusRefunded} {
		for _, restart := range []bool{false, true} {
			name := fmt.Sprintf("%s restart %t", terminal, restart)
			r := newSupplyRig(t, false)
			r.chain.txs[createTxHash] = raw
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
			eng := r.eng
			poll := func(step string) *RheaOp {
				t.Helper()
				cur, err := r.rig.db.RheaOp("op")
				if err != nil {
					t.Fatal(err)
				}
				if err := eng.pollSupply(tCtx, cur); err != nil {
					t.Fatalf("%s, %s: %v", name, step, err)
				}
				got, err := r.rig.db.RheaOp("op")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, createTxHash)
			if got := poll("hashes"); !got.Leg.SawNearHashes || len(got.Leg.NearTxHashes) != 1 {
				t.Fatalf("%s: hashes not recorded: %+v", name, got.Leg)
			}
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing)
			if got := poll("empty"); !got.Leg.SawNearHashes || len(got.Leg.NearTxHashes) != 0 {
				t.Fatalf("%s: empty list: %+v", name, got.Leg)
			}
			if restart {
				eng = newRheaEngine(tLogger, rhea.Mainnet, r.chain, &fakeRheaHistory{}, r.rig.db, r.rig.core.rheaIdentities)
				eng.c, eng.notify, eng.oneClick, eng.tickerRates = r.eng.c, r.eng.notify, r.eng.oneClick, r.eng.tickerRates
			}
			r.mock.setStatus(supplyDepositAddr, terminal)
			got := poll("terminal")
			if !supplyAttributing(got) || !got.Active() || got.EvidenceFinal || got.Leg.Received ||
				got.Leg.CreditedTx != "" || len(got.Leg.NearTxHashes) != 0 {
				t.Fatalf("%s: %s final %t received %t credited %q hashes %v (%s)", name, got.State, got.EvidenceFinal,
					got.Leg.Received, got.Leg.CreditedTx, got.Leg.NearTxHashes, got.Notes)
			}
			// The earlier list is kept and read: its delivery, under no
			// intent on the current (empty) list, keeps it unresolved.
			if len(got.Leg.ListedNearTxHashes) != 1 || got.Leg.ListedNearTxHashes[0] != createTxHash ||
				!strings.Contains(got.Notes, createTxHash) {
				t.Fatalf("%s: listed %v (%s)", name, got.Leg.ListedNearTxHashes, got.Notes)
			}
			if _, err := r.rig.core.RheaDismissOp(tCtx, "op"); err == nil {
				t.Fatalf("%s: dismissed", name)
			}
		}

		// Never listed: the reported status ends the operation.
		r := newSupplyRig(t, false)
		op := &RheaOp{ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Leg: &db.RheaLeg{DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager,
				Status: intents.StatusProcessing, Deadline: time.Now().Add(time.Hour)}}
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		r.mock.setStatus(supplyDepositAddr, terminal)
		if err := r.eng.pollSupply(tCtx, op); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.rig.db.RheaOp("op"); got.State != terminal || got.Leg.SawNearHashes {
			t.Fatalf("%s without hashes: %s", terminal, got.State)
		}
	}
}

// TestRheaWithdrawSupersededByOtherWallet ends a withdrawal NOT_EXECUTED
// when a different business signed by another wallet registered on the MCA
// was admitted at its nonce: the signature recovers, over that business's
// own canonical bytes, to the exec's own signer wallet. The same business
// signed by that wallet but claiming the operation's identity as its
// signer wallet proves nothing.
func TestRheaWithdrawSupersededByOtherWallet(t *testing.T) {
	other, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	otherID := rhea.IdentityFromAddress(crypto.PubkeyToAddress(other.PublicKey))
	edit := func(m map[string]any) { m["deadline"] = "1" }
	for _, claimOwn := range []bool{true, false} {
		r, op := submittedWithdraw(t)
		claimed := otherID
		if !claimOwn {
			claimed = r.id
		}
		batchReports(r, "othertx")
		r.chain.execTree("othertx", otherWalletArgs(t, r, op, other, claimed, edit), true, fullSteps)
		r.chain.setView(rheaTestMCA, "get_nonce", `{}`, `"91"`)
		r.eng.history.(*fakeRheaHistory).add(rhea.HistoryTypeRelayer, "othertx")
		r.eng.pollOps(tCtx)
		got := r.op(t, op.ID)
		if claimOwn {
			if got.State != db.RheaStateNotExecuted || got.Relayer.SupersededBy != "othertx" {
				t.Fatalf("other wallet's business: %s (%s)", got.State, got.Notes)
			}
			continue
		}
		if got.State != db.RheaStateNonceConsumedUnattributed || got.EvidenceFinal || got.Relayer.SupersededBy != "" {
			t.Fatalf("signer wallet mismatch: %s final %t (%s)", got.State, got.EvidenceFinal, got.Notes)
		}
	}
}

// TestRheaSupplyHashesThenTimeout holds a supply for receipt attribution
// when its leg would end through local inference after 1Click listed NEAR
// transactions: an empty INCOMPLETE_DEPOSIT past the deadline is inferred
// FAILED, and an inferred FAILED stored that way (by an earlier binary,
// before a restart) reaches its retirement horizon. Neither ends the
// operation or releases the creation guard.
func TestRheaSupplyHashesThenTimeout(t *testing.T) {
	newOp := func(r *supplyRig) *RheaOp {
		id := r.rig.core.rheaIdentities()[0]
		return &RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			Leg: &db.RheaLeg{DepositAddress: supplyDepositAddr, Status: intents.StatusProcessing,
				Recipient: rhea.Mainnet.AccountManager, DepositTxID: "origin-deposit",
				Deadline: time.Now().Add(-intentsInferredHorizon - time.Hour)},
		}
	}
	held := func(t *testing.T, r *supplyRig, step string) {
		t.Helper()
		got, err := r.rig.db.RheaOp("op")
		if err != nil {
			t.Fatal(err)
		}
		if got.Terminal() || !got.Active() || !supplyAttributing(got) || got.EvidenceFinal {
			t.Fatalf("%s: %s inferred %t leg %s final %t", step, got.State, got.Leg.Inferred, got.Leg.Status, got.EvidenceFinal)
		}
		if err := r.eng.checkCreationGuard(r.rig.core.rheaIdentities()[0]); err == nil {
			t.Fatalf("%s: creation guard released", step)
		}
	}
	poll := func(t *testing.T, r *supplyRig) {
		t.Helper()
		cur, err := r.rig.db.RheaOp("op")
		if err != nil {
			t.Fatal(err)
		}
		if err := r.eng.pollSupply(tCtx, cur); err != nil {
			t.Fatal(err)
		}
	}

	// Hashes, then an empty INCOMPLETE_DEPOSIT past the deadline.
	r := newSupplyRig(t, false)
	if err := r.rig.db.StoreRheaOp(newOp(r)); err != nil {
		t.Fatal(err)
	}
	r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, "possible-delivery")
	poll(t, r)
	r.mock.setStatus(supplyDepositAddr, intents.StatusIncompleteDeposit)
	poll(t, r)
	held(t, r, "timeout")
	poll(t, r)
	held(t, r, "next pass")

	// An inferred FAILED stored with the flag set, past its horizon, after
	// a restart.
	r = newSupplyRig(t, false)
	op := newOp(r)
	op.State, op.Leg.Status, op.Leg.Inferred, op.Leg.InferredFrom = intents.StatusFailed, intents.StatusFailed, true, intents.StatusIncompleteDeposit
	op.Leg.SawNearHashes = true
	if err := r.rig.db.StoreRheaOp(op); err != nil {
		t.Fatal(err)
	}
	r.mock.setStatus(supplyDepositAddr, intents.StatusIncompleteDeposit)
	poll(t, r)
	held(t, r, "stored inference")
}

// TestRheaDismissCreatedAccount dismisses a creation supply whose delivery
// named an MCA only once a quorum reports the account manager binding the
// identity to that MCA, read outside the operation lock and rechecked
// under it. RheaOp.MCA alone (here as from a transfer to the new account
// that was refunded in full) is not enough. Once dismissed, the supply no
// longer blocks sweeps of its token on the MCA.
func TestRheaDismissCreatedAccount(t *testing.T) {
	r := newSweepRig(t)
	c := r.rig.core
	bindArgs := `{"wallet":{"EVM":"` + string(r.id) + `"}}`
	store := func() {
		t.Helper()
		if err := r.rig.db.StoreRheaOp(&RheaOp{ID: "creation", Kind: db.RheaOpSupply, State: db.RheaStateDeliveryUnresolved, Creation: true,
			EvidenceFinal: true, AccountManager: rhea.Mainnet.AccountManager, MCA: rheaTestMCA, Identity: string(r.id),
			TokenID: usdcTokenForTest, CreatedAt: time.Now(), Leg: &db.RheaLeg{DepositAddress: supplyDepositAddr, Received: true},
			Notes: "1000000 returned to the account manager"}); err != nil {
			t.Fatal(err)
		}
	}
	store()
	if _, err := c.RheaSweepPreview(tCtx, usdcTokenForTest, nil, ""); err == nil || !strings.Contains(err.Error(), "still being delivered") {
		t.Fatalf("sweep beside an unresolved creation supply: %v", err)
	}
	refused := func(step string) {
		t.Helper()
		if _, err := c.RheaDismissOp(tCtx, "creation"); err == nil || !strings.Contains(err.Error(), "may still create") {
			t.Fatalf("%s: dismissed: %v", step, err)
		}
		if got := r.op(t, "creation"); got.Dismissal != nil || !got.Active() {
			t.Fatalf("%s: %+v", step, got)
		}
	}
	// The account manager reports no account.
	r.chain.setView(rhea.Mainnet.AccountManager, "get_mca_by_wallet", bindArgs, `null`)
	refused("null binding")
	// One endpoint reports the MCA, another none or another account.
	r.chain.setView(rhea.Mainnet.AccountManager, "get_mca_by_wallet", bindArgs, `"`+rheaTestMCA+`"`)
	for _, other := range []string{`null`, `"rhea009999.multica.near"`} {
		r.chain.allAnswers = []string{other}
		refused("disagreeing endpoint " + other)
	}
	r.chain.allAnswers = nil
	// An endpoint answers at another block than the final block read.
	r.chain.allAnswers, r.chain.allAnswerBlock = []string{`"` + rheaTestMCA + `"`}, "otherblock"
	refused("answer at another block")
	r.chain.allAnswers, r.chain.allAnswerBlock = nil, ""
	// No quorum.
	r.chain.allErr = errors.New("1 of 3 endpoints answered")
	refused("no quorum")
	r.chain.allErr = nil
	// The operation changes while the binding is read.
	r.chain.quorumGate = func() {
		r.chain.quorumGate = nil
		if _, err := r.eng.updateOp("creation", func(o *RheaOp) bool {
			o.MCA = "rhea009999.multica.near"
			return true
		}); err != nil {
			t.Error(err)
		}
	}
	if _, err := c.RheaDismissOp(tCtx, "creation"); err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Fatalf("dismissed across a change: %v", err)
	}
	store()

	// Every endpoint binds the identity to the MCA at the final block.
	r.chain.allAnswers = []string{`"` + rheaTestMCA + `"`}
	got, err := c.RheaDismissOp(tCtx, "creation")
	if err != nil {
		t.Fatalf("RheaDismissOp: %v", err)
	}
	b := got.Dismissal.Binding
	if b == nil || b.MCA != rheaTestMCA || b.BlockHash != r.chain.block.Hash || b.BlockHeight != r.chain.block.Height ||
		!strings.Contains(got.Dismissal.Note, "binds the identity to "+rheaTestMCA) ||
		!strings.Contains(got.Dismissal.Note, "Last evidence: 1000000 returned to the account manager.") {
		t.Fatalf("dismissal %+v", got.Dismissal)
	}
	if _, err := c.RheaSweepPreview(tCtx, usdcTokenForTest, nil, ""); err != nil {
		t.Fatalf("sweep after the dismissal: %v", err)
	}
	if err := r.eng.checkCreationGuard(r.rig.core.rheaIdentities()[0]); err != nil {
		t.Fatalf("creation guard held after the dismissal: %v", err)
	}
}

// sweepSupplyMismatchTree scripts a sweep exec into supply whose evidence
// contradicts itself: amount sent to Burrow, used of it kept and the rest
// refunded into the MCA, while Burrow logs a deposit of one internal unit.
func (f *fakeRheaChain) sweepSupplyMismatchTree(hash string, args []byte, fee, amount, used string) {
	root, call := "r-"+hash, "call-"+hash
	u, _ := new(big.Int).SetString(used, 10)
	a, _ := new(big.Int).SetString(amount, 10)
	refund := new(big.Int).Sub(a, u)
	res := synthReceipt{id: "res-" + hash, parent: call, predecessor: usdcTokenForTest, receiver: usdcTokenForTest, method: "ft_resolve_transfer",
		args: []byte(`{"sender_id":"` + rheaTestMCA + `","receiver_id":"` + rhea.Mainnet.Burrow + `","amount":"` + amount + `"}`), result: `"` + used + `"`}
	if refund.Sign() > 0 {
		res.logs = []string{nep141Log(rhea.Mainnet.Burrow, rheaTestMCA, refund.String())}
	}
	f.synthTx(hash, rhea.Mainnet.Relayer, rheaTestMCA, "exec", args, true,
		synthReceipt{id: "gas-" + hash, parent: root, predecessor: rheaTestMCA, receiver: rhea.Mainnet.Relayer, transfer: fee},
		synthReceipt{id: call, parent: root, predecessor: rheaTestMCA, receiver: usdcTokenForTest, method: "ft_transfer_call",
			logs: []string{nep141Log(rheaTestMCA, rhea.Mainnet.Burrow, amount)}},
		synthReceipt{id: "otr-" + hash, parent: call, predecessor: usdcTokenForTest, receiver: rhea.Mainnet.Burrow, method: "ft_on_transfer",
			logs: []string{burrowLog(rhea.BurrowEventDeposit, rheaTestMCA, usdcTokenForTest, "1")}, result: `"` + refund.String() + `"`},
		res)
}

// TestRheaKeysAfterStateChange leaves no backoff or resubmission key behind
// for an operation that left the states using it while a pass was in
// flight: a Submit that returns after the poller moved the operation on,
// and an attribution pass that fails, holding an operation read before a
// dismissal or a terminal state change.
func TestRheaKeysAfterStateChange(t *testing.T) {
	key := func(r *withdrawRig, k string) bool {
		r.eng.attrMtx.Lock()
		defer r.eng.attrMtx.Unlock()
		_, ok := r.eng.attrNext[k]
		return ok
	}

	// Submit returns after the operation left the pending-business states.
	r := newWithdrawRig(t)
	entered, release := make(chan string), make(chan struct{})
	r.sub.gate = func() {
		ops, _ := r.rig.db.RheaOps()
		entered <- ops[0].ID
		<-release
	}
	done := make(chan error)
	go func() {
		_, err := testWithdrawExecute(r.rig.core, tPW, usdcTokenForTest, 0, "1000000", 4950000, "4750")
		done <- err
	}()
	id := <-entered
	if _, err := r.eng.updateOp(id, func(o *RheaOp) bool {
		o.State = db.RheaStateExecuted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if key(r, rheaResubmitKey(id)) {
		t.Fatal("resubmission interval started after the operation left the pending states")
	}
	// Control: a submission still pending starts the interval.
	r2, op2 := submittedWithdraw(t)
	if !key(r2, rheaResubmitKey(op2.ID)) {
		t.Fatal("no resubmission interval after a pending submission")
	}

	// A failed pass holding an operation read before its dismissal.
	r, op := submittedWithdraw(t)
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.State, o.EvidenceFinal = intents.StatusRefunded, true
		return true
	}); err != nil {
		t.Fatal(err)
	}
	stale := r.op(t, op.ID)
	if _, err := r.rig.core.RheaDismissOp(tCtx, op.ID); err != nil {
		t.Fatal(err)
	}
	_ = r.eng.backoffOnError(tCtx, stale, errors.New("read failed"))
	r.eng.deferAttribution(op.ID, "inconclusive")
	if key(r, op.ID) {
		t.Fatal("backoff scheduled after the dismissal")
	}

	// And one read before a terminal state change.
	r, op = submittedWithdraw(t)
	stale = r.op(t, op.ID)
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.State = db.RheaStateNotExecuted
		return true
	}); err != nil {
		t.Fatal(err)
	}
	_ = r.eng.backoffOnError(tCtx, stale, errors.New("read failed"))
	r.eng.deferAttribution(op.ID, "inconclusive")
	if key(r, op.ID) {
		t.Fatal("backoff scheduled after a terminal state change")
	}
	// And one read before a move to a state whose pass reads no backoff (a
	// 1Click leg in flight). Its stale schedule is not shown either.
	r, op = submittedWithdraw(t)
	stale = r.op(t, op.ID)
	if _, err := r.eng.updateOp(op.ID, func(o *RheaOp) bool {
		o.State = db.RheaStateDelivering
		return true
	}); err != nil {
		t.Fatal(err)
	}
	_ = r.eng.backoffOnError(tCtx, stale, errors.New("read failed"))
	r.eng.deferAttribution(op.ID, "inconclusive")
	if key(r, op.ID) {
		t.Fatal("backoff scheduled after the move to DELIVERING")
	}
	r.eng.attrMtx.Lock()
	r.eng.attrNext[op.ID] = time.Now().Add(time.Hour)
	r.eng.attrMtx.Unlock()
	ops, _ := r.rig.core.RheaOps()
	for _, o := range ops {
		if o.ID == op.ID && o.RetryAt != nil {
			t.Fatal("unused schedule shown for a DELIVERING operation")
		}
	}
	// Control: an active operation backs off.
	r, op = submittedWithdraw(t)
	_ = r.eng.backoffOnError(tCtx, r.op(t, op.ID), errors.New("read failed"))
	if !key(r, op.ID) {
		t.Fatal("no backoff for an active operation")
	}
}

// TestRheaSupplyListedUnion attributes a supply over every NEAR transaction
// 1Click has listed for it, not only the current list: a transaction it
// stopped listing must still be established and can only block, and a
// delivery is credited only from the current pair of lists.
func TestRheaSupplyListedUnion(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	other := readRheaTestdata(t, "tx-supply-existing-Ey4MNC5d.json")
	msg := createTreeMsg(t, raw)
	newOp := func(t *testing.T) (*supplyRig, func(string) *RheaOp) {
		r := newSupplyRig(t, false)
		r.chain.txs[createTxHash] = raw
		id := r.rig.core.rheaIdentities()[0]
		if err := r.rig.db.StoreRheaOp(&RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusProcessing,
				CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour), DepositTxID: "deposit-only",
			},
		}); err != nil {
			t.Fatal(err)
		}
		return r, func(step string) *RheaOp {
			t.Helper()
			r.elapse(rheaAttrMaxDelay)
			cur, _ := r.rig.db.RheaOp("op")
			_ = r.eng.pollSupply(tCtx, cur)
			got, _ := r.rig.db.RheaOp("op")
			return got
		}
	}

	// A dropped transaction is still read. One that cannot be read blocks
	// until it reads final with no delivery, or until every endpoint
	// reports it unknown past the quote deadline.
	for _, settle := range []string{"readable", "unknown everywhere"} {
		t.Run("dropped transaction still read, then "+settle, func(t *testing.T) {
			r, poll := newOp(t)
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
			poll("listed")
			r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
			got := poll("success")
			if got.State != db.RheaStateDeliveryUnresolved || !strings.Contains(got.Notes, existingTxHash) ||
				!sameStrings(got.Leg.ListedNearTxHashes, []string{existingTxHash, createTxHash}) || !sameStrings(got.Leg.NearTxHashes, []string{createTxHash}) {
				t.Fatalf("unreadable dropped transaction: %s listed %v (%s)", got.State, got.Leg.ListedNearTxHashes, got.Notes)
			}
			r.chain.mtx.Lock()
			if settle == "readable" {
				r.chain.txs[existingTxHash] = other
			} else {
				r.chain.unknownEverywhere[existingTxHash] = true
			}
			r.chain.mtx.Unlock()
			if got = poll(settle); got.State != db.RheaStateSupplied || got.Leg.CreditedTx != createTxHash {
				t.Fatalf("after the dropped transaction was settled: %s (%s)", got.State, got.Notes)
			}
			if unknown := settle != "readable"; unknown != (len(got.Leg.UnknownNearTxs) == 1) {
				t.Fatalf("unknown records %+v", got.Leg.UnknownNearTxs)
			}
		})
	}

	// A delivery is credited only from a transaction and an intent
	// reported together in the current lists. History pairs nothing: a
	// transaction listed without the intent, then the intent listed
	// without the transaction, never credits, and a transaction once
	// listed with its intent but since dropped only blocks.
	t.Run("never paired", func(t *testing.T) {
		r, poll := newOp(t)
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusProcessing, nil, createTxHash)
		poll("transaction only")
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusSuccess, []string{createIntentHash})
		got := poll("intent only")
		if got.State != db.RheaStateDeliveryUnresolved || got.Leg.CreditedTx != "" || got.Delivered != "" ||
			!strings.Contains(got.Notes, "no longer lists") {
			t.Fatalf("never-paired history credited: %s credited %q (%s)", got.State, got.Leg.CreditedTx, got.Notes)
		}
		// Reported together, it is credited.
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
		if got = poll("paired"); got.State != db.RheaStateSupplied || got.Leg.CreditedTx != createTxHash {
			t.Fatalf("current pair: %s (%s)", got.State, got.Notes)
		}
	})

	t.Run("paired then dropped", func(t *testing.T) {
		r, poll := newOp(t)
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusProcessing, []string{createIntentHash}, createTxHash)
		poll("paired")
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusSuccess, []string{createIntentHash})
		got := poll("dropped")
		if got.State != db.RheaStateDeliveryUnresolved || got.Leg.CreditedTx != "" || !strings.Contains(got.Notes, createTxHash) {
			t.Fatalf("dropped delivery credited: %s credited %q (%s)", got.State, got.Leg.CreditedTx, got.Notes)
		}
	})

	t.Run("union bound", func(t *testing.T) {
		r, poll := newOp(t)
		for i := range rheaMaxReportedHashes {
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, fmt.Sprintf("h%d", i))
			poll("listed")
		}
		r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
		got := poll("success")
		if got.State != db.RheaStateDeliveryUnresolved || len(got.Leg.ListedNearTxHashes) != rheaMaxReportedHashes+1 ||
			!strings.Contains(got.Notes, "more than") {
			t.Fatalf("union over the bound: %s %d listed (%s)", got.State, len(got.Leg.ListedNearTxHashes), got.Notes)
		}
		// The current list's final delivery makes it dismissible, keeping
		// the MCA it created, but credits nothing.
		if !got.EvidenceFinal || got.Leg.CreditedTx != "" || got.Supplied != "" || got.MCA == "" {
			t.Fatalf("over the bound: final %t credited %q supplied %q mca %q", got.EvidenceFinal, got.Leg.CreditedTx, got.Supplied, got.MCA)
		}
		if needBinding, err := dismissible(got); err != nil || !needBinding {
			t.Fatalf("over the bound not dismissible: binding %t %v", needBinding, err)
		}
		r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, "another")
		if got = poll("more"); len(got.Leg.ListedNearTxHashes) != rheaMaxReportedHashes+1 || got.EvidenceFinal {
			t.Fatalf("union grew past the bound: %d final %t", len(got.Leg.ListedNearTxHashes), got.EvidenceFinal)
		}
	})
}

// TestRheaSupplyReportedEnd ends a supply in the REFUNDED or FAILED state
// 1Click reports once every NEAR transaction it ever listed reads final
// and fully reported and none carries the delivery: no ledger events, the
// creation guard released and sweeps of the token unblocked, and the state
// kept across a restart. An inferred or retired status, a pending,
// unreadable or dropped delivery-carrying transaction, and a status or list
// change during the reads all leave it unresolved.
func TestRheaSupplyReportedEnd(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	other := readRheaTestdata(t, "tx-supply-existing-Ey4MNC5d.json")
	msg := createTreeMsg(t, raw)
	newOp := func(t *testing.T) (*supplyRig, func() *RheaOp) {
		t.Helper()
		r := newSupplyRig(t, false)
		r.chain.txs[createTxHash] = raw
		r.chain.txs[existingTxHash] = other
		id := r.rig.core.rheaIdentities()[0]
		if err := r.rig.db.StoreRheaOp(&RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusProcessing,
				CustomRecipientMsg: msg, Deadline: time.Now().Add(time.Hour), DepositTxID: "deposit-only",
			},
		}); err != nil {
			t.Fatal(err)
		}
		return r, func() *RheaOp {
			t.Helper()
			r.elapse(rheaAttrMaxDelay)
			cur, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			_ = r.eng.pollSupply(tCtx, cur)
			got, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
	}
	guardHeld := func(r *supplyRig) bool {
		return r.eng.checkCreationGuard(r.rig.core.rheaIdentities()[0]) != nil
	}
	sweepBlocked := func(t *testing.T, r *supplyRig) bool {
		t.Helper()
		active, err := r.rig.db.ActiveRheaOps()
		if err != nil {
			t.Fatal(err)
		}
		return supplyDelivering(active, "some.mca.near", "", rhea.Mainnet.AccountManager, usdtToken) != nil
	}
	unresolvedHeld := func(t *testing.T, r *supplyRig, step string, got *RheaOp) {
		t.Helper()
		if !supplyAttributing(got) || !got.Active() || got.ReportedEnd != nil || !guardHeld(r) || !sweepBlocked(t, r) {
			t.Fatalf("%s: %s active %t end %+v guard %t (%s)", step, got.State, got.Active(), got.ReportedEnd, guardHeld(r), got.Notes)
		}
	}

	for _, reported := range []string{intents.StatusRefunded} {
		t.Run(reported, func(t *testing.T) {
			r, poll := newOp(t)
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
			if got := poll(); !guardHeld(r) || !sameStrings(got.Leg.NearTxHashes, []string{existingTxHash}) || !got.Leg.ListedComplete {
				t.Fatalf("listed: %s hashes %v complete %t guard %t", got.State, got.Leg.NearTxHashes, got.Leg.ListedComplete, guardHeld(r))
			}
			// The terminal report empties the list; the dropped
			// transaction is still read.
			r.mock.setStatus(supplyDepositAddr, reported)
			got := poll()
			if got.State != reported || got.Active() || got.ReportedEnd == nil || got.ReportedEnd.Status != reported ||
				!sameStrings(got.ReportedEnd.NearTxHashes, []string{existingTxHash}) || len(got.Ledger) != 0 ||
				got.Delivered != "" || got.Leg.CreditedTx != "" || got.Leg.Status != reported {
				t.Fatalf("not ended: %s active %t end %+v ledger %d (%s)", got.State, got.Active(), got.ReportedEnd, len(got.Ledger), got.Notes)
			}
			if guardHeld(r) || sweepBlocked(t, r) {
				t.Fatalf("ended supply still holds the guard (%t) or blocks sweeps", guardHeld(r))
			}

			// A restart keeps it: polling it again, from a new engine,
			// with 1Click now reporting another terminal status, moves
			// nothing.
			eng := newRheaEngine(tLogger, rhea.Mainnet, r.chain, &fakeRheaHistory{}, r.rig.db, r.rig.core.rheaIdentities)
			eng.c, eng.notify, eng.oneClick, eng.tickerRates = r.eng.c, r.eng.notify, r.eng.oneClick, r.eng.tickerRates
			r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
			if err := eng.pollSupply(tCtx, got); err != nil {
				t.Fatal(err)
			}
			eng.pollOps(tCtx)
			after, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			if after.State != reported || after.ReportedEnd == nil || after.Active() {
				t.Fatalf("after a restart: %s end %+v", after.State, after.ReportedEnd)
			}
			if holdForAttribution(after) {
				t.Fatal("held for attribution after the ending")
			}
			setOpLeg(after, &intentsLeg{State: intents.StatusFailed})
			if after.State != reported {
				t.Fatalf("setOpLeg moved the ended supply to %s", after.State)
			}
		})
	}

	// A reported FAILED with the same evidence does not end the supply:
	// the deposit reached 1Click, and FAILED does not say it was returned.
	// It stays attributed and polled with its evidence final. A creation
	// supply keeps the guard and is not dismissible; a later delivery is
	// still credited.
	t.Run("FAILED creation", func(t *testing.T) {
		r, poll := newOp(t)
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusFailed)
		got := poll()
		if got.State != db.RheaStateDeliveryUnresolved || !got.Active() || !got.EvidenceFinal || got.ReportedEnd != nil ||
			got.NoAccountProof != nil || !guardHeld(r) || !sweepBlocked(t, r) || !strings.Contains(got.Notes, "FAILED") {
			t.Fatalf("FAILED: %s active %t final %t end %+v guard %t (%s)", got.State, got.Active(), got.EvidenceFinal,
				got.ReportedEnd, guardHeld(r), got.Notes)
		}
		if _, err := r.rig.core.RheaDismissOp(tCtx, "op"); err == nil {
			t.Fatal("FAILED creation supply with no account dismissed")
		}
		// 1Click recovers the swap and delivers.
		r.mock.setStatusIntents(supplyDepositAddr, intents.StatusSuccess, []string{createIntentHash}, createTxHash)
		if got = poll(); got.State != db.RheaStateSupplied || got.Leg.CreditedTx != createTxHash {
			t.Fatalf("recovered delivery: %s (%s)", got.State, got.Notes)
		}
	})

	// FAILED evidence rests on the recorded status: a pass recording
	// another status during the reads refuses the store.
	t.Run("FAILED status change", func(t *testing.T) {
		r, poll := newOp(t)
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusFailed)
		r.chain.mtx.Lock()
		r.chain.txGate = func() {
			if _, err := r.eng.updateOp("op", func(o *RheaOp) bool {
				o.Leg.Status = intents.StatusProcessing
				return true
			}); err != nil {
				t.Error(err)
			}
		}
		r.chain.mtx.Unlock()
		if got := poll(); got.EvidenceFinal || !supplyAttributing(got) {
			t.Fatalf("FAILED evidence stored over a changed status: %s final %t", got.State, got.EvidenceFinal)
		}
	})

	t.Run("FAILED existing account", func(t *testing.T) {
		r, poll := newOp(t)
		op, _ := r.rig.db.RheaOp("op")
		op.Creation, op.MCA = false, rheaTestMCA
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusFailed)
		if got := poll(); got.State != db.RheaStateDeliveryUnresolved || !got.EvidenceFinal || !got.Active() {
			t.Fatalf("FAILED: %s final %t (%s)", got.State, got.EvidenceFinal, got.Notes)
		}
		got, err := r.rig.core.RheaDismissOp(tCtx, "op")
		if err != nil || got.Dismissal == nil {
			t.Fatalf("FAILED supply to an existing account not dismissible: %v", err)
		}
	})

	// A supply that saw transactions before the union was kept has lost
	// its earlier lists. A reported REFUNDED naming a new final,
	// non-delivering transaction starts no complete history and never
	// ends it, over later polls and after a restart.
	t.Run("legacy history", func(t *testing.T) {
		r, poll := newOp(t)
		op, _ := r.rig.db.RheaOp("op")
		op.State, op.Leg.Status, op.Leg.SawNearHashes = db.RheaStateDeliveryUnresolved, intents.StatusProcessing, true
		if err := r.rig.db.StoreRheaOp(op); err != nil {
			t.Fatal(err)
		}
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded, existingTxHash)
		check := func(step string, got *RheaOp) {
			t.Helper()
			unresolvedHeld(t, r, step, got)
			if got.Leg.ListedComplete || !sameStrings(got.Leg.ListedNearTxHashes, []string{existingTxHash}) {
				t.Fatalf("%s: complete %t listed %v", step, got.Leg.ListedComplete, got.Leg.ListedNearTxHashes)
			}
		}
		check("first report", poll())
		check("later poll", poll())
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded)
		check("emptied", poll())
		prev := r.eng
		r.eng = newRheaEngine(tLogger, rhea.Mainnet, r.chain, &fakeRheaHistory{}, r.rig.db, r.rig.core.rheaIdentities)
		r.eng.c, r.eng.notify, r.eng.oneClick, r.eng.tickerRates = prev.c, prev.notify, prev.oneClick, prev.tickerRates
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded, existingTxHash)
		check("restart", poll())
	})

	// An inferred FAILED, or one retired from an inference, is not
	// 1Click's report: with 1Click reporting no terminal status, or no
	// status, the supply stays unresolved.
	for _, retired := range []bool{false, true} {
		t.Run(fmt.Sprintf("inferred retired %t", retired), func(t *testing.T) {
			r, poll := newOp(t)
			op, _ := r.rig.db.RheaOp("op")
			op.State = db.RheaStateDelivered
			op.Leg.Status, op.Leg.Inferred, op.Leg.InferredFrom = intents.StatusFailed, !retired, intents.StatusIncompleteDeposit
			if retired {
				op.Leg.InferredFrom = ""
			}
			op.Leg.SawNearHashes, op.Leg.NearTxHashes = true, []string{existingTxHash}
			op.Leg.ListedNearTxHashes = []string{existingTxHash}
			if err := r.rig.db.StoreRheaOp(op); err != nil {
				t.Fatal(err)
			}
			unresolvedHeld(t, r, "no status", poll())
			r.mock.setStatus(supplyDepositAddr, intents.StatusIncompleteDeposit, existingTxHash)
			unresolvedHeld(t, r, "incomplete deposit", poll())
		})
	}

	// A pending or unreadable transaction, or a dropped one carrying the
	// delivery, keeps a reported REFUNDED from ending the supply.
	pending := func() []byte {
		var m map[string]any
		_ = json.Unmarshal(other, &m)
		m["final_execution_status"] = "EXECUTED_OPTIMISTIC"
		b, _ := json.Marshal(m)
		return b
	}()
	for _, tc := range []struct {
		name   string
		listed string
		setup  func(r *supplyRig)
		note   string
	}{
		{"pending", existingTxHash, func(r *supplyRig) { r.chain.txs[existingTxHash] = pending }, "not final"},
		{"unreadable", "unknownhash", func(*supplyRig) {}, "unknownhash"},
		{"dropped delivery", createTxHash, func(*supplyRig) {}, "no longer lists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, poll := newOp(t)
			tc.setup(r)
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, tc.listed)
			poll()
			r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded)
			got := poll()
			unresolvedHeld(t, r, tc.name, got)
			if !strings.Contains(got.Notes, tc.note) {
				t.Fatalf("%s: note %q", tc.name, got.Notes)
			}
		})
	}

	// A pass that records a changed status or list while the transactions
	// are read refuses the ending, and so does a history no longer marked
	// complete (rechecked under opMtx, though nothing clears the mark).
	for _, tc := range []struct {
		name   string
		status string
		hashes []string
		clear  bool
	}{
		{"status change", intents.StatusSuccess, nil, false},
		{"list change", intents.StatusRefunded, []string{"newhash"}, false},
		{"history incomplete", intents.StatusRefunded, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, poll := newOp(t)
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, existingTxHash)
			poll()
			r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded)
			r.chain.mtx.Lock()
			r.chain.txGate = func() {
				if tc.clear {
					if _, err := r.eng.updateOp("op", func(o *RheaOp) bool {
						o.Leg.ListedComplete = false
						return true
					}); err != nil {
						t.Error(err)
					}
					return
				}
				r.mock.setStatus(supplyDepositAddr, tc.status, tc.hashes...)
				cur, err := r.rig.db.RheaOp("op")
				if err != nil {
					t.Error(err)
					return
				}
				if err := r.eng.pollSupply(tCtx, cur); err != nil {
					t.Error(err)
				}
			}
			r.chain.mtx.Unlock()
			cur, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			if err := r.eng.pollSupply(tCtx, cur); err != nil {
				t.Fatal(err)
			}
			got, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			unresolvedHeld(t, r, tc.name, got)
		})
	}
}

// TestRheaSupplyDroppedUnknown releases a dropped transaction from
// attribution once every regular and archival endpoint reports it unknown
// after the quote deadline. The observation is recorded with its check time
// and the 1Click status and lists it was made under, and the transaction is
// not read again while it stays dropped. Before the deadline, while any
// endpoint serves it, or after a read failure other than
// UNKNOWN_TRANSACTION, it blocks. A transaction listed again is read for
// real, and a change to the exclusions during the reads refuses the store.
func TestRheaSupplyDroppedUnknown(t *testing.T) {
	raw := readRheaTestdata(t, "tx-create-supply-1aqcDa8Y.json")
	msg := createTreeMsg(t, raw)
	const ghost = "GhostTxNeverLanded"
	newOp := func(t *testing.T, deadline time.Duration) (*supplyRig, func() *RheaOp) {
		t.Helper()
		r := newSupplyRig(t, false)
		r.chain.txs[createTxHash] = raw
		id := r.rig.core.rheaIdentities()[0]
		if err := r.rig.db.StoreRheaOp(&RheaOp{
			ID: "op", Kind: db.RheaOpSupply, State: intents.StatusProcessing, TokenID: usdtToken, Creation: true,
			AccountManager: rhea.Mainnet.AccountManager, CreatedAt: time.Now(),
			Identity: string(id.Identity), DerivationVersion: uint32(id.Version),
			Leg: &db.RheaLeg{
				DepositAddress: supplyDepositAddr, Recipient: rhea.Mainnet.AccountManager, Status: intents.StatusProcessing,
				CustomRecipientMsg: msg, Deadline: time.Now().Add(deadline), DepositTxID: "deposit-only",
			},
		}); err != nil {
			t.Fatal(err)
		}
		return r, func() *RheaOp {
			t.Helper()
			r.elapse(rheaAttrMaxDelay)
			cur, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			_ = r.eng.pollSupply(tCtx, cur)
			got, err := r.rig.db.RheaOp("op")
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
	}
	sweeps := func(r *supplyRig) int {
		r.chain.mtx.Lock()
		defer r.chain.mtx.Unlock()
		return r.chain.sweeps
	}
	// listThenDeliver lists the ghost, then reports SUCCESS with only the
	// delivery on the list.
	listThenDeliver := func(r *supplyRig, poll func() *RheaOp) *RheaOp {
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, ghost)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
		return poll()
	}

	// FAILED evidence resting on an exclusion is not a final tree: an
	// overridden creation supply whose only listed transaction was excluded
	// as unknown keeps blocking sweeps of an MCA bound since, while one
	// whose listed transaction read final no longer does.
	t.Run("FAILED over an exclusion keeps blocking sweeps", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			hash    string
			unknown bool
		}{
			{"excluded as unknown", ghost, true},
			{"read final", existingTxHash, false},
		} {
			r, poll := newOp(t, -96*time.Hour)
			r.chain.txs[existingTxHash] = readRheaTestdata(t, "tx-supply-existing-Ey4MNC5d.json")
			r.chain.unknownEverywhere[ghost] = true
			if _, err := r.eng.updateOp("op", func(o *RheaOp) bool {
				o.Override = &db.RheaOverride{Kind: db.RheaOverrideCreationGuard, At: time.Now()}
				return true
			}); err != nil {
				t.Fatal(err)
			}
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, tc.hash)
			poll()
			r.mock.setStatus(supplyDepositAddr, intents.StatusFailed)
			got := poll()
			if !got.EvidenceFinal || got.MCA != "" || (len(got.Leg.UnknownNearTxs) == 1) != tc.unknown {
				t.Fatalf("%s: final %t MCA %q unknown %+v (%s)", tc.name, got.EvidenceFinal, got.MCA, got.Leg.UnknownNearTxs, got.Notes)
			}
			err := supplyDelivering([]*RheaOp{got}, rheaTestMCA, got.Identity, got.AccountManager, got.TokenID)
			if tc.unknown && err == nil {
				t.Fatalf("%s: sweep unblocked on an exclusion", tc.name)
			}
			if !tc.unknown && err != nil {
				t.Fatalf("%s: sweep blocked on final trees: %v", tc.name, err)
			}
		}
	})

	t.Run("unknown everywhere after the deadline", func(t *testing.T) {
		r, poll := newOp(t, time.Hour)
		r.chain.unknownEverywhere[ghost] = true
		got := listThenDeliver(r, poll)
		if got.State != db.RheaStateSupplied || got.Leg.CreditedTx != createTxHash || len(got.Leg.UnknownNearTxs) != 1 {
			t.Fatalf("not credited: %s credited %q unknown %+v (%s)", got.State, got.Leg.CreditedTx, got.Leg.UnknownNearTxs, got.Notes)
		}
		u := got.Leg.UnknownNearTxs[0]
		if u.Hash != ghost || u.CheckedAt.IsZero() || u.Status != intents.StatusSuccess ||
			!sameStrings(u.NearTxHashes, []string{createTxHash}) || !sameStrings(u.IntentHashes, got.Leg.IntentHashes) {
			t.Fatalf("observation %+v", u)
		}
	})

	t.Run("before the deadline", func(t *testing.T) {
		r, poll := newOp(t, 24*time.Hour)
		r.chain.unknownEverywhere[ghost] = true
		got := listThenDeliver(r, poll)
		if got.State != db.RheaStateDeliveryUnresolved || len(got.Leg.UnknownNearTxs) != 0 || sweeps(r) != 0 ||
			!strings.Contains(got.Notes, ghost) {
			t.Fatalf("before the deadline: %s sweeps %d (%s)", got.State, sweeps(r), got.Notes)
		}
	})

	t.Run("served by an endpoint", func(t *testing.T) {
		r, poll := newOp(t, time.Hour)
		got := listThenDeliver(r, poll)
		if got.State != db.RheaStateDeliveryUnresolved || len(got.Leg.UnknownNearTxs) != 0 || sweeps(r) == 0 {
			t.Fatalf("not unknown everywhere: %s sweeps %d (%s)", got.State, sweeps(r), got.Notes)
		}
	})

	t.Run("read failure", func(t *testing.T) {
		r, poll := newOp(t, time.Hour)
		r.chain.unknownEverywhere[ghost] = true
		r.chain.txErr[ghost] = errors.New("connection refused")
		got := listThenDeliver(r, poll)
		if got.State != db.RheaStateDeliveryUnresolved || len(got.Leg.UnknownNearTxs) != 0 || sweeps(r) != 0 {
			t.Fatalf("transport failure: %s sweeps %d (%s)", got.State, sweeps(r), got.Notes)
		}
	})

	// A REFUNDED report: the pass that records the observation stores it,
	// and the next ends the supply without reading the ghost again.
	t.Run("refunded", func(t *testing.T) {
		r, poll := newOp(t, time.Hour)
		r.chain.unknownEverywhere[ghost] = true
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, ghost)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded)
		if got := poll(); !supplyAttributing(got) || len(got.Leg.UnknownNearTxs) != 1 {
			t.Fatalf("observation pass: %s unknown %+v (%s)", got.State, got.Leg.UnknownNearTxs, got.Notes)
		}
		r.chain.mtx.Lock()
		calls, swept := r.chain.txCalls, r.chain.sweeps
		r.chain.mtx.Unlock()
		got := poll()
		if got.State != intents.StatusRefunded || got.ReportedEnd == nil ||
			!sameStrings(got.ReportedEnd.UnknownNearTxHashes, []string{ghost}) {
			t.Fatalf("not ended: %s end %+v (%s)", got.State, got.ReportedEnd, got.Notes)
		}
		r.chain.mtx.Lock()
		defer r.chain.mtx.Unlock()
		if r.chain.txCalls != calls || r.chain.sweeps != swept {
			t.Fatalf("excluded transaction read again: %d reads, %d sweeps", r.chain.txCalls-calls, r.chain.sweeps-swept)
		}
	})

	// Listed again, it is read for real and its record dropped.
	t.Run("listed again", func(t *testing.T) {
		r, poll := newOp(t, time.Hour)
		r.chain.unknownEverywhere[ghost] = true
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, ghost)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded, ghost)
		got := poll()
		if got.State != db.RheaStateDeliveryUnresolved || len(got.Leg.UnknownNearTxs) != 0 || got.ReportedEnd != nil ||
			!strings.Contains(got.Notes, ghost) {
			t.Fatalf("listed again: %s unknown %+v (%s)", got.State, got.Leg.UnknownNearTxs, got.Notes)
		}
	})

	// The exclusions or the current list change while the transactions
	// are read: nothing is stored, and the next pass attributes.
	for _, tc := range []struct {
		name   string
		change func(o *RheaOp)
	}{
		{"exclusions", func(o *RheaOp) {
			o.Leg.UnknownNearTxs = append(o.Leg.UnknownNearTxs, db.RheaUnknownTx{Hash: "other", CheckedAt: time.Now()})
		}},
		{"intent list", func(o *RheaOp) { o.Leg.IntentHashes = []string{createIntentHash} }},
	} {
		t.Run(tc.name+" change during the reads", func(t *testing.T) {
			r, poll := newOp(t, time.Hour)
			r.chain.unknownEverywhere[ghost] = true
			r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, ghost)
			poll()
			r.mock.setStatus(supplyDepositAddr, intents.StatusSuccess, createTxHash)
			r.chain.mtx.Lock()
			r.chain.txGate = func() {
				if _, err := r.eng.updateOp("op", func(o *RheaOp) bool {
					tc.change(o)
					return true
				}); err != nil {
					t.Error(err)
				}
			}
			r.chain.mtx.Unlock()
			got := poll()
			if got.State != db.RheaStateDelivered || got.Leg.CreditedTx != "" {
				t.Fatalf("stored over a changed %s: %s credited %q", tc.name, got.State, got.Leg.CreditedTx)
			}
		})
	}

	// The same for the REFUNDED ending: an exclusion recorded while the
	// remaining transactions are read refuses it.
	t.Run("exclusions change before the ending", func(t *testing.T) {
		r, poll := newOp(t, time.Hour)
		r.chain.txs[existingTxHash] = readRheaTestdata(t, "tx-supply-existing-Ey4MNC5d.json")
		r.chain.unknownEverywhere[ghost] = true
		r.mock.setStatus(supplyDepositAddr, intents.StatusProcessing, ghost, existingTxHash)
		poll()
		r.mock.setStatus(supplyDepositAddr, intents.StatusRefunded)
		poll()
		r.chain.mtx.Lock()
		r.chain.txGate = func() {
			if _, err := r.eng.updateOp("op", func(o *RheaOp) bool {
				o.Leg.UnknownNearTxs = append(o.Leg.UnknownNearTxs, db.RheaUnknownTx{Hash: "other", CheckedAt: time.Now()})
				return true
			}); err != nil {
				t.Error(err)
			}
		}
		r.chain.mtx.Unlock()
		if got := poll(); got.ReportedEnd != nil || !supplyAttributing(got) {
			t.Fatalf("ended over a changed exclusion set: %s", got.State)
		}
		if got := poll(); got.State != intents.StatusRefunded {
			t.Fatalf("next pass: %s (%s)", got.State, got.Notes)
		}
	})
}
