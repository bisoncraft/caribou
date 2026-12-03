// Copyright (c) 2026 The Caribou Developers
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package electrum

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/utxowallet/bisonwire"
	"github.com/bisoncraft/caribou/wallet/utxowallet/netparams"
)

// testCert is a self-signed certificate for key, valid over [from, until].
type testCert struct {
	tls  tls.Certificate
	leaf *x509.Certificate
}

func newTestKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return key
}

var certSerial atomic.Int64

func newTestCert(t *testing.T, key *ecdsa.PrivateKey, from, until time.Time) testCert {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(certSerial.Add(1)),
		Subject:      pkix.Name{CommonName: "electrum test"},
		NotBefore:    from,
		NotAfter:     until,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	return testCert{tls: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, leaf: leaf}
}

// presenter is a fake TLS server's certificate source: whatever is current.
type presenter struct {
	mtx  sync.Mutex
	cert testCert
}

func (p *presenter) set(c testCert) {
	p.mtx.Lock()
	p.cert = c
	p.mtx.Unlock()
}

func (p *presenter) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	p.mtx.Lock()
	defer p.mtx.Unlock()
	c := p.cert.tls
	return &c, nil
}

// enableLoopbackTOFU applies trust on first use to loopback fakes for the
// test's lifetime.
func enableLoopbackTOFU(t *testing.T) {
	t.Helper()
	old := tofuEndpoint
	tofuEndpoint = func(_ string, mainnet bool) bool { return mainnet }
	t.Cleanup(func() { tofuEndpoint = old })
}

// pinnedNetwork builds an unstarted mainnet network whose only server is sv,
// with its data under dataDir and the pool clock reading *clock.
func pinnedNetwork(t *testing.T, params *netparams.ChainParams, sv *ServerAddr,
	dataDir string, clock *time.Time) *Network {

	t.Helper()
	params.Name = "mainnet"
	chainCfg, err := NewChainConfig(bisonwire.ChainBTC, params)
	if err != nil {
		t.Fatalf("NewChainConfig: %v", err)
	}
	n, err := NewNetwork(&Config{Chain: chainCfg, TrustedServer: sv, DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewNetwork: %v", err)
	}
	n.ctx, n.cancel = context.WithCancel(t.Context())
	t.Cleanup(n.cancel)
	n.pool.now = func() time.Time { return *clock }
	return n
}

// dialOnce dials the network's server through dialServer, closing any node.
func dialOnce(t *testing.T, n *Network, sv *ServerAddr) error {
	t.Helper()
	node, err := n.dialServer(&ServerAddr{Proto: sv.Proto, Addr: normalizeAddr(sv.Addr),
		SkipVerify: sv.SkipVerify, Cert: sv.Cert})
	if node != nil {
		node.Close()
	}
	return err
}

// storedPin returns the pin for addr in the pool database on disk.
func storedPin(t *testing.T, dataDir, addr string) certPin {
	t.Helper()
	p, err := newServerPool(filepath.Join(dataDir, "electrum", "btc"), nil)
	if err != nil {
		t.Fatalf("reload pool: %v", err)
	}
	e := p.entries[normalizeAddr(addr)]
	if e == nil {
		return certPin{}
	}
	return e.pin()
}

func (n *Network) pinFor(addr string) certPin {
	n.pool.mtx.Lock()
	defer n.pool.mtx.Unlock()
	if e := n.pool.entries[normalizeAddr(addr)]; e != nil {
		return e.pin()
	}
	return certPin{}
}

// TestTOFURotation drives a fake TLS server through the life of a learned
// pin: first use pins the key; the same key renewed early is continuity and
// extends the pin; an older certificate with that key never shortens it; a
// new key is refused before the pinned expiry and pinned after it.
func TestTOFURotation(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	keyA, keyB := newTestKey(t), newTestKey(t)
	a1 := newTestCert(t, keyA, now.Add(-time.Hour), now.Add(24*time.Hour))
	a2 := newTestCert(t, keyA, now.Add(-time.Hour), now.Add(48*time.Hour))
	b1 := newTestCert(t, keyB, now.Add(-time.Hour), now.Add(96*time.Hour))
	pres := &presenter{cert: a1}
	f, params := newFakeTLSServer(t, 3, pres.get)
	dataDir := t.TempDir()
	sv := f.addr()
	n := pinnedNetwork(t, params, sv, dataDir, &clock)

	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if got := n.pinFor(sv.Addr); got.spki != spkiHash(a1.leaf) || !got.notAfter.Equal(a1.leaf.NotAfter) {
		t.Fatal("first use did not pin the presented key")
	}
	if got := storedPin(t, dataDir, sv.Addr); got.spki != spkiHash(a1.leaf) {
		t.Fatal("first-use pin not persisted")
	}

	pres.set(a2) // the same key, renewed early
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("same key renewed early: %v", err)
	}
	if got := n.pinFor(sv.Addr); !got.notAfter.Equal(a2.leaf.NotAfter) {
		t.Fatalf("pin expiry %s, want the renewal's %s", got.notAfter, a2.leaf.NotAfter)
	}

	pres.set(a1) // an older certificate with the same key
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("older certificate with the pinned key: %v", err)
	}
	if got := n.pinFor(sv.Addr); !got.notAfter.Equal(a2.leaf.NotAfter) {
		t.Fatal("an older certificate shortened the pin")
	}

	pres.set(b1) // a new key before the pinned expiry
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("new key before expiry: got %v, want errCertPinMismatch", err)
	}
	if got := n.pinFor(sv.Addr); got.spki != spkiHash(a1.leaf) {
		t.Fatal("refused key changed the pin")
	}

	clock = a2.leaf.NotAfter.Add(time.Hour) // past the pinned expiry
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("new key after expiry: %v", err)
	}
	if got := storedPin(t, dataDir, sv.Addr); got.spki != spkiHash(b1.leaf) {
		t.Fatal("new key not pinned after the old expiry")
	}

	// A certificate offered for a new pin must be currently valid.
	clock = b1.leaf.NotAfter.Add(time.Hour)
	expired := newTestCert(t, newTestKey(t), now.Add(-2*time.Hour), now.Add(-time.Hour))
	pres.set(expired)
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertNotCurrent) {
		t.Fatalf("expired certificate offered for enrollment: got %v, want errCertNotCurrent", err)
	}
}

// TestLearnedPinIdleLapse: a learned pin binds only while its key keeps being
// presented. A certificate that runs for ten years does not hold the pin that
// long: a new key is refused until the pinned key has gone unseen for
// learnedPinIdle, each connection presenting the pinned key starts that
// period over, and a pin that lapsed is revived by its own key.
func TestLearnedPinIdleLapse(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	const day = 24 * time.Hour
	tenYears := now.Add(3650 * day)
	a := newTestCert(t, newTestKey(t), now.Add(-time.Hour), tenYears)
	b := newTestCert(t, newTestKey(t), now.Add(-time.Hour), tenYears)
	pres := &presenter{cert: a}
	f, params := newFakeTLSServer(t, 3, pres.get)
	dataDir := t.TempDir()
	sv := f.addr()
	n := pinnedNetwork(t, params, sv, dataDir, &clock)

	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("first use: %v", err)
	}
	pinned := n.pinFor(sv.Addr)
	if want := now.Add(learnedPinIdle); !pinned.until().Equal(want) {
		t.Fatalf("pin lapses %s, want %s: the idle period, not the certificate's ten years",
			pinned.until(), want)
	}

	// Seen again on day 60, so the period runs from there.
	clock = now.Add(60 * day)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("pinned key on day 60: %v", err)
	}
	if got := storedPin(t, dataDir, sv.Addr); !got.seenAt.Equal(clock) || !got.pinnedAt.Equal(pinned.pinnedAt) {
		t.Fatalf("stored pin seen %s pinned %s, want seen %s with the pin time unchanged",
			got.seenAt, got.pinnedAt, clock)
	}
	pres.set(b)
	clock = now.Add(120 * day) // past the first period, inside the second
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("new key 60 days after the pinned key was seen: got %v, want errCertPinMismatch", err)
	}

	// A lapsed pin is revived by its own key and binds again.
	pres.set(a)
	clock = now.Add(60*day + learnedPinIdle + time.Hour)
	if n.pinFor(sv.Addr).activeAt(clock) {
		t.Fatal("pin still active past the idle period")
	}
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("pinned key after its pin lapsed: %v", err)
	}
	if got := n.pinFor(sv.Addr); got.spki != spkiHash(a.leaf) || !got.pinnedAt.Equal(pinned.pinnedAt) ||
		!got.activeAt(clock) {
		t.Fatalf("revived pin %+v, want the first key, pinned when it first was, active", got)
	}
	pres.set(b)
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("new key against the revived pin: got %v, want errCertPinMismatch", err)
	}

	// Unseen for the whole period, the pin lapses and the new key is pinned.
	clock = clock.Add(learnedPinIdle + time.Hour)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("new key after the pin lapsed: %v", err)
	}
	if got := storedPin(t, dataDir, sv.Addr); got.spki != spkiHash(b.leaf) || !got.pinnedAt.Equal(clock) {
		t.Fatal("new key not pinned after the old pin lapsed")
	}

	// A record stored without the sighting time counts from its pin time.
	old := certPin{spki: [32]byte{1}, notAfter: tenYears, pinnedAt: now}
	if !old.activeAt(now.Add(learnedPinIdle)) || old.activeAt(now.Add(learnedPinIdle+time.Second)) {
		t.Fatal("a pin without a sighting time does not lapse learnedPinIdle after it was pinned")
	}
	// The certificate's expiry still ends a pin that is seen every day.
	short := certPin{spki: [32]byte{2}, notAfter: now.Add(day), pinnedAt: now, seenAt: now.Add(day)}
	if short.activeAt(now.Add(day + time.Second)) {
		t.Fatal("pin active past its certificate's expiry")
	}
}

// TestPinSightingWrites: connections presenting the pinned key write the
// database at most once per pinSeenGranularity.
func TestPinSightingWrites(t *testing.T) {
	now := time.Now()
	clock := now
	c := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(3650*24*time.Hour))
	sv := &ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}
	p := mustServerPool(t, t.TempDir(), []*ServerAddr{sv})
	p.now = func() time.Time { return clock }
	dial := func() {
		t.Helper()
		if err := p.recordPin("a:1", p.tlsPolicy(sv, true), c.leaf); err != nil {
			t.Fatalf("recordPin: %v", err)
		}
	}
	dial() // first use
	saves := p.saveCount
	clock = now.Add(pinSeenGranularity - time.Minute)
	dial()
	if p.saveCount != saves {
		t.Fatal("a sighting inside the granularity wrote the database")
	}
	clock = now.Add(pinSeenGranularity)
	dial()
	if p.saveCount != saves+1 || !p.entries["a:1"].pin().seenAt.Equal(clock) {
		t.Fatalf("%d writes with the pin seen %s, want one write recording %s",
			p.saveCount-saves, p.entries["a:1"].pin().seenAt, clock)
	}
	dial()
	if p.saveCount != saves+1 {
		t.Fatal("a second sighting at the same time wrote the database again")
	}
}

// TestTOFUConcurrentEnrollment: two dials that both start unpinned and
// handshake with different keys commit as a compare-and-set. Exactly one key
// is pinned; the other dial is refused and its node never handed out.
func TestTOFUConcurrentEnrollment(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	certs := []testCert{
		newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(24*time.Hour)),
		newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(24*time.Hour)),
	}
	// Each handshake waits until both have begun, so both dials snapshot
	// the unpinned state before either commits.
	var arrived atomic.Int32
	both := make(chan struct{})
	getCert := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		i := arrived.Add(1)
		if i == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(5 * time.Second):
		}
		c := certs[(i-1)%2].tls
		return &c, nil
	}
	f, params := newFakeTLSServer(t, 3, getCert)
	sv := f.addr()
	n := pinnedNetwork(t, params, sv, t.TempDir(), &clock)

	type result struct {
		node *Node
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			node, err := n.dialServer(&ServerAddr{Proto: "ssl", Addr: normalizeAddr(sv.Addr), SkipVerify: true})
			results <- result{node, err}
		}()
	}
	var won *Node
	var lost error
	for range 2 {
		r := <-results
		switch {
		case r.err == nil && won == nil:
			won = r.node
		case r.err != nil && lost == nil:
			lost = r.err
		default:
			t.Fatalf("want one success and one refusal; got node %v err %v", r.node, r.err)
		}
	}
	defer won.Close()
	if !errors.Is(lost, errCertPinMismatch) {
		t.Fatalf("losing dial: got %v, want errCertPinMismatch", lost)
	}
	if got := n.pinFor(sv.Addr); got.spki != spkiHash(won.peerLeaf()) {
		t.Fatal("pinned key is not the winning dial's")
	}
}

// TestPinPersistFailureAndRestart: a first-use pin that cannot be written
// refuses the connection and leaves nothing pinned, before and after a
// restart. A same-key renewal that cannot be written keeps the connection,
// holds the later expiry in memory (so no dial reopens first use on the stale
// one), and is written on a later connection; a restart in between sees the
// older expiry.
func TestPinPersistFailureAndRestart(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	key := newTestKey(t)
	c1 := newTestCert(t, key, now.Add(-time.Hour), now.Add(24*time.Hour))
	c2 := newTestCert(t, key, now.Add(-time.Hour), now.Add(72*time.Hour))
	pres := &presenter{cert: c1}
	f, params := newFakeTLSServer(t, 3, pres.get)
	dataDir := t.TempDir()
	sv := f.addr()
	n := pinnedNetwork(t, params, sv, dataDir, &clock)
	failing := func(string, []byte) error { return errors.New("injected write failure") }
	setWriter := func(w func(string, []byte) error) {
		n.pool.mtx.Lock()
		n.pool.writeFile = w
		n.pool.mtx.Unlock()
	}

	setWriter(failing)
	if err := dialOnce(t, n, sv); err == nil || errors.Is(err, errCertPinMismatch) {
		t.Fatalf("first use with a failing write: got %v, want a persistence error", err)
	}
	if !n.pinFor(sv.Addr).isZero() {
		t.Fatal("unwritten first-use pin left in memory")
	}
	if !storedPin(t, dataDir, sv.Addr).isZero() {
		t.Fatal("unwritten first-use pin found after restart")
	}

	setWriter(atomicWriteFile)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("first use: %v", err)
	}
	setWriter(failing)
	pres.set(c2)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("same-key renewal with a failing write must keep the connection: %v", err)
	}
	if got := n.pinFor(sv.Addr); !got.notAfter.Equal(c2.leaf.NotAfter) {
		t.Fatal("renewed expiry not held in memory")
	}
	// Past the stored expiry but within the renewal, a new key is still
	// refused: the in-memory expiry governs.
	clock = c1.leaf.NotAfter.Add(time.Hour)
	pres.set(newTestCert(t, newTestKey(t), now, now.Add(96*time.Hour)))
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("new key within the renewed expiry: got %v, want errCertPinMismatch", err)
	}
	if got := storedPin(t, dataDir, sv.Addr); !got.notAfter.Equal(c1.leaf.NotAfter) {
		t.Fatal("restart before the retry should see the older expiry")
	}

	setWriter(atomicWriteFile)
	pres.set(c1)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("retry connection: %v", err)
	}
	if got := storedPin(t, dataDir, sv.Addr); !got.notAfter.Equal(c2.leaf.NotAfter) {
		t.Fatal("renewed expiry not written on the next connection")
	}
}

// TestShippedPinUpgrade: an install whose stored entry for a server is a
// SkipVerify one with a learned pin picks up a newly shipped certificate. The
// unexpired shipped pin wins over the learned one; once it expires, with no
// connection having presented the shipped key, the still-valid learned pin
// wins (as a continuation, not a new enrollment); once both expire, a new key
// is pinned and survives a restart.
func TestShippedPinUpgrade(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	learnedKey, shippedKey, laterKey := newTestKey(t), newTestKey(t), newTestKey(t)
	learned := newTestCert(t, learnedKey, now.Add(-time.Hour), now.Add(240*time.Hour))
	shipped := newTestCert(t, shippedKey, now.Add(-time.Hour), now.Add(48*time.Hour))
	pres := &presenter{cert: learned}
	f, params := newFakeTLSServer(t, 3, pres.get)
	dataDir := t.TempDir()
	poolDir := filepath.Join(dataDir, "electrum", "btc")
	if err := os.MkdirAll(poolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	addr := normalizeAddr(f.addr().Addr)

	// The stored database from before the release: a SkipVerify entry
	// with a learned pin.
	old, err := newServerPool(poolDir, []*ServerAddr{{Proto: "ssl", Addr: addr, SkipVerify: true}})
	if err != nil {
		t.Fatal(err)
	}
	old.mtx.Lock()
	old.entries[addr].setPin(certPin{spki: spkiHash(learned.leaf), notAfter: learned.leaf.NotAfter, pinnedAt: now})
	if err := old.saveLocked(); err != nil {
		t.Fatal(err)
	}
	old.mtx.Unlock()

	sv := &ServerAddr{Proto: "ssl", Addr: addr, Cert: shipped.tls.Certificate[0]}
	n := pinnedNetwork(t, params, sv, dataDir, &clock)
	n.pool.mtx.Lock()
	cfg := n.pool.entries[addr].Server
	n.pool.mtx.Unlock()
	if len(cfg.Cert) == 0 || cfg.SkipVerify {
		t.Fatal("stored SkipVerify configuration survived the shipped pin")
	}

	pres.set(learned)
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("learned key under an unexpired shipped pin: got %v, want errCertPinMismatch", err)
	}

	clock = shipped.leaf.NotAfter.Add(time.Hour) // shipped expired, learned valid
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("learned key after the shipped pin expired: %v", err)
	}
	if got := n.pinFor(addr); got.spki != spkiHash(learned.leaf) || !got.pinnedAt.Equal(now) {
		t.Fatal("learned key re-enrolled instead of continuing its pin")
	}
	pres.set(shipped)
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("shipped key after it expired, with a valid learned pin: got %v, want errCertPinMismatch", err)
	}

	clock = learned.leaf.NotAfter.Add(time.Hour) // both expired
	later := newTestCert(t, laterKey, clock.Add(-time.Hour), clock.Add(240*time.Hour))
	pres.set(later)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("new key after both pins expired: %v", err)
	}
	restarted := pinnedNetwork(t, params, sv, dataDir, &clock)
	if got := restarted.pinFor(addr); got.spki != spkiHash(later.leaf) {
		t.Fatal("re-pin did not survive a restart")
	}
	if err := dialOnce(t, restarted, sv); err != nil {
		t.Fatalf("re-pinned key after restart: %v", err)
	}
}

// TestShippedPinRecordsNothing: a connection under a shipped pin records no
// learned pin. A later release that drops the shipped certificate and marks
// the server SkipVerify leaves no older key behind, so a server that changed
// keys is pinned on first use; and once a shipped pin expires, the next
// connection is first use.
func TestShippedPinRecordsNothing(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	shipped := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(24*time.Hour))
	rotated := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(240*time.Hour))
	pres := &presenter{cert: shipped}
	f, params := newFakeTLSServer(t, 3, pres.get)
	addr := normalizeAddr(f.addr().Addr)
	dataDir := t.TempDir()

	pinnedSV := &ServerAddr{Proto: "ssl", Addr: addr, Cert: shipped.tls.Certificate[0]}
	n := pinnedNetwork(t, params, pinnedSV, dataDir, &clock)
	if err := dialOnce(t, n, pinnedSV); err != nil {
		t.Fatalf("shipped key: %v", err)
	}
	if got := n.pinFor(addr); !got.isZero() {
		t.Fatal("a shipped pin recorded a learned pin")
	}

	// The next release drops the certificate; the server has rotated keys.
	pres.set(rotated)
	skipSV := &ServerAddr{Proto: "ssl", Addr: addr, SkipVerify: true}
	next := pinnedNetwork(t, params, skipSV, dataDir, &clock)
	if err := dialOnce(t, next, skipSV); err != nil {
		t.Fatalf("rotated key after the release dropped the shipped pin: %v", err)
	}
	if got := next.pinFor(addr); got.spki != spkiHash(rotated.leaf) {
		t.Fatal("rotated key not pinned on first use")
	}

	// A shipped pin past its expiry falls to first use.
	other := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(240*time.Hour))
	f2, params2 := newFakeTLSServer(t, 3, (&presenter{cert: other}).get)
	addr2 := normalizeAddr(f2.addr().Addr)
	expiredSV := &ServerAddr{Proto: "ssl", Addr: addr2, Cert: shipped.tls.Certificate[0]}
	clock = shipped.leaf.NotAfter.Add(time.Hour)
	n2 := pinnedNetwork(t, params2, expiredSV, t.TempDir(), &clock)
	if err := dialOnce(t, n2, expiredSV); err != nil {
		t.Fatalf("new key after the shipped pin expired: %v", err)
	}
	if got := n2.pinFor(addr2); got.spki != spkiHash(other.leaf) {
		t.Fatal("key after the shipped expiry not pinned on first use")
	}
}

// TestTLSPolicyPrecedence pins the check each server configuration gets.
func TestTLSPolicyPrecedence(t *testing.T) {
	now := time.Now()
	key := newTestKey(t)
	shippedLive := newTestCert(t, key, now.Add(-time.Hour), now.Add(time.Hour))
	shippedDead := newTestCert(t, key, now.Add(-2*time.Hour), now.Add(-time.Hour))
	active := certPin{spki: [32]byte{1}, notAfter: now.Add(time.Hour), pinnedAt: now.Add(-time.Hour)}
	expired := certPin{spki: [32]byte{2}, notAfter: now.Add(-time.Minute), pinnedAt: now.Add(-time.Hour)}
	idle := certPin{spki: [32]byte{3}, notAfter: now.Add(3650 * 24 * time.Hour),
		pinnedAt: now.Add(-2 * learnedPinIdle), seenAt: now.Add(-learnedPinIdle - time.Minute)}
	for _, tc := range []struct {
		name      string
		sv        ServerAddr
		pin       certPin
		learnable bool
		want      pinMode
	}{
		{"tcp", ServerAddr{Proto: "tcp", Addr: "a:1"}, certPin{}, true, pinNone},
		{"CA", ServerAddr{Proto: "ssl", Addr: "a:1"}, active, true, pinNone},
		{"skip, testnet or loopback", ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}, active, false, pinNone},
		{"skip, active pin", ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}, active, true, pinLearned},
		{"skip, expired pin", ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}, expired, true, pinEnroll},
		{"skip, pin unseen too long", ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}, idle, true, pinEnroll},
		{"skip, first use", ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}, certPin{}, true, pinEnroll},
		{"shipped, unexpired", ServerAddr{Proto: "ssl", Addr: "a:1", Cert: shippedLive.tls.Certificate[0]}, active, true, pinShipped},
		{"shipped, expired, active pin", ServerAddr{Proto: "ssl", Addr: "a:1", Cert: shippedDead.tls.Certificate[0]}, active, true, pinLearned},
		{"shipped, expired, no pin", ServerAddr{Proto: "ssl", Addr: "a:1", Cert: shippedDead.tls.Certificate[0]}, certPin{}, true, pinEnroll},
		{"shipped, expired, not learnable", ServerAddr{Proto: "ssl", Addr: "a:1", Cert: shippedDead.tls.Certificate[0]}, active, false, pinShipped},
	} {
		p := mustServerPool(t, t.TempDir(), []*ServerAddr{&tc.sv})
		p.now = func() time.Time { return now }
		p.entries["a:1"].setPin(tc.pin)
		if got := p.tlsPolicy(&tc.sv, tc.learnable).mode; got != tc.want {
			t.Errorf("%s: mode %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestRecordPinCompareAndSet exercises recordPin's compare-and-set directly.
func TestRecordPinCompareAndSet(t *testing.T) {
	now := time.Now()
	a := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(time.Hour))
	b := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(time.Hour))
	p := mustServerPool(t, t.TempDir(), []*ServerAddr{{Proto: "ssl", Addr: "a:1", SkipVerify: true}})
	p.now = func() time.Time { return now }
	snap := &tlsPolicy{mode: pinEnroll, now: now} // both dials saw nothing pinned

	if err := p.recordPin("a:1", snap, a.leaf); err != nil {
		t.Fatalf("first commit: %v", err)
	}
	if err := p.recordPin("a:1", snap, b.leaf); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("racing commit with another key: got %v, want errCertPinMismatch", err)
	}
	saves := p.saveCount
	if err := p.recordPin("a:1", snap, a.leaf); err != nil {
		t.Fatalf("racing commit with the winning key: %v", err)
	}
	if p.saveCount != saves {
		t.Fatal("a racing commit with the winning key and no later expiry wrote the database")
	}

	// Racing commits of one key with different expiries keep the later
	// one, whichever lands first, and a new key stays refused until it.
	key := newTestKey(t)
	short := newTestCert(t, key, now.Add(-time.Hour), now.Add(time.Hour))
	long := newTestCert(t, key, now.Add(-time.Hour), now.Add(24*time.Hour))
	q := mustServerPool(t, t.TempDir(), []*ServerAddr{{Proto: "ssl", Addr: "a:1", SkipVerify: true}})
	q.now = func() time.Time { return now }
	if err := q.recordPin("a:1", snap, short.leaf); err != nil {
		t.Fatalf("first commit: %v", err)
	}
	if err := q.recordPin("a:1", snap, long.leaf); err != nil {
		t.Fatalf("racing same-key commit: %v", err)
	}
	if got := q.entries["a:1"].pin(); !got.notAfter.Equal(long.leaf.NotAfter) {
		t.Fatal("racing same-key commit lost its later expiry")
	}
	q.now = func() time.Time { return short.leaf.NotAfter.Add(time.Hour) }
	if mode := q.tlsPolicy(&ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}, true).mode; mode != pinLearned {
		t.Fatalf("after the shorter expiry the pin must still bind: mode %d", mode)
	}
}

// TestServerPoolLoadErrors: a database that does not parse is moved aside
// and the pool starts fresh; one that cannot be read is left in place, and
// the pool runs in memory with the shipped servers, writes nothing, and
// refuses a first-use pin.
func TestServerPoolLoadErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, serverDBName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := newServerPool(dir, []*ServerAddr{{Proto: "ssl", Addr: "ship:1"}})
	if err != nil {
		t.Fatalf("corrupt database: %v", err)
	}
	if len(p.entries) != 1 {
		t.Fatalf("%d entries after a corrupt load, want the shipped one", len(p.entries))
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("corrupt database left in place")
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("%d set-aside files, want 1", len(matches))
	}
	if raw, _ := os.ReadFile(matches[0]); string(raw) != "{not json" {
		t.Fatal("set-aside file does not hold the corrupt content")
	}

	unreadable := t.TempDir()
	if err := os.Mkdir(filepath.Join(unreadable, serverDBName), 0o700); err != nil {
		t.Fatal(err)
	}
	ro, err := newServerPool(unreadable, []*ServerAddr{{Proto: "ssl", Addr: "ship:1"}})
	if err != nil {
		t.Fatalf("unreadable database: %v", err)
	}
	if !ro.readOnly || len(ro.entries) != 1 {
		t.Fatalf("read-only %v with %d entries, want a read-only pool of the shipped server",
			ro.readOnly, len(ro.entries))
	}
	ro.recordFailure("ship:1")
	ro.flush()
	leaf := newTestCert(t, newTestKey(t), time.Now().Add(-time.Hour), time.Now().Add(time.Hour)).leaf
	enroll := ro.tlsPolicy(&ServerAddr{Proto: "ssl", Addr: "tofu:1", SkipVerify: true}, true)
	if err := ro.recordPin("tofu:1", enroll, leaf); err == nil {
		t.Fatal("first-use pin accepted with nothing persisted")
	}
	if fi, err := os.Stat(filepath.Join(unreadable, serverDBName)); err != nil || !fi.IsDir() {
		t.Fatal("an unreadable database was moved or replaced")
	}
}

// TestServerPoolRecordsAndMerge: a record that does not parse, or whose pin
// is malformed, loses only itself or its pin; records whose addresses collide
// after normalization merge, the earlier pin winning.
func TestServerPoolRecordsAndMerge(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	good := certPin{spki: [32]byte{7}, notAfter: now.Add(time.Hour), pinnedAt: now}
	early := certPin{spki: [32]byte{8}, notAfter: now.Add(time.Hour), pinnedAt: now.Add(-time.Hour)}
	entry := func(addr string, pin certPin, successes, failures int, quarantined time.Time) json.RawMessage {
		e := &poolEntry{Server: &ServerAddr{Proto: "ssl", Addr: addr, SkipVerify: true}, FirstSeen: now,
			LastSeen: now, Successes: successes, Failures: failures, QuarantinedUntil: quarantined}
		e.setPin(pin)
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	badPin := json.RawMessage(strings.Replace(string(entry("bad.example:1", good, 4, 0, time.Time{})),
		encodePinHex(good.spki), "zz", 1))
	records := []json.RawMessage{
		entry("good.example:1", good, 1, 0, time.Time{}),
		badPin,
		json.RawMessage(`{"server": 5}`),
		entry("Merge.Example.:050002", good, 0, 2, time.Time{}),
		entry("merge.example:50002", early, 3, 0, now.Add(time.Hour)),
		entry("Same.Example:1", certPin{spki: [32]byte{9}, notAfter: now.Add(2 * time.Hour), pinnedAt: now}, 0, 0, time.Time{}),
		entry("same.example.:1", certPin{spki: [32]byte{9}, notAfter: now.Add(time.Hour), pinnedAt: now.Add(-time.Hour)}, 0, 0, time.Time{}),
		entry("Seen.Example:1", certPin{spki: [32]byte{10}, notAfter: now.Add(time.Hour),
			pinnedAt: now.Add(-3 * time.Hour), seenAt: now.Add(-time.Hour)}, 0, 0, time.Time{}),
		entry("seen.example.:1", certPin{spki: [32]byte{10}, notAfter: now.Add(time.Hour),
			pinnedAt: now.Add(-2 * time.Hour), seenAt: now.Add(-30 * time.Minute)}, 0, 0, time.Time{}),
	}
	raw, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, serverDBName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	p := mustServerPool(t, dir, nil)
	if e := p.entries["good.example:1"]; e == nil || e.pin().spki != good.spki {
		t.Fatal("unaffected pin lost")
	}
	if e := p.entries["bad.example:1"]; e == nil || !e.pin().isZero() || e.Successes != 4 {
		t.Fatal("malformed pin must be dropped and the record kept")
	}
	merged := p.entries["merge.example:50002"]
	if merged == nil || len(p.entries) != 5 {
		t.Fatalf("entries %v, want five with the spellings merged", len(p.entries))
	}
	// Neither record carries a sighting time, so each counts as seen when it
	// was pinned and the later of the two stands.
	if same := p.entries["same.example:1"].pin(); !same.notAfter.Equal(now.Add(2*time.Hour)) ||
		!same.pinnedAt.Equal(now.Add(-time.Hour)) || !same.lastSeen().Equal(now) {
		t.Fatalf("same-key merge %+v, want the later expiry, the earlier pin time and the later sighting", same)
	}
	if seen := p.entries["seen.example:1"].pin(); !seen.pinnedAt.Equal(now.Add(-3*time.Hour)) ||
		!seen.seenAt.Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("same-key merge %+v, want the earlier pin time and the later sighting", seen)
	}
	if merged.pin().spki != early.spki || merged.Successes != 3 || merged.Failures != 2 ||
		!merged.QuarantinedUntil.Equal(now.Add(time.Hour)) {
		t.Fatalf("merged entry %+v", merged)
	}
}

// TestNormalizeAndEndpointClass pins address normalization and the literal
// loopback and mainnet classification.
func TestNormalizeAndEndpointClass(t *testing.T) {
	for in, want := range map[string]string{
		"Electrum.Example.COM.:050002": "electrum.example.com:50002",
		"[::FFFF:127.0.0.1]:80":        "127.0.0.1:80",
		"[0:0:0:0:0:0:0:1]:50002":      "[::1]:50002",
		"host:1":                       "host:1",
	} {
		if got := normalizeAddr(in); got != want {
			t.Errorf("normalizeAddr(%q) = %q, want %q", in, got, want)
		}
	}
	p := mustServerPool(t, t.TempDir(), []*ServerAddr{
		{Proto: "ssl", Addr: "Ship.Example:1"}, {Proto: "ssl", Addr: "ship.example.:01"},
	})
	if len(p.shipped) != 1 || p.shipped[0].Addr != "ship.example:1" {
		t.Errorf("shipped spellings not merged: %v", p.shipped)
	}
	for addr, applies := range map[string]bool{
		"127.0.0.1:1":        false,
		"127.9.9.9:1":        false,
		"localhost:1":        false,
		"[::1]:1":            false,
		"127.0.0.1.nip.io:1": true,
		"example.com:1":      true,
		"10.0.0.1:1":         true,
	} {
		if got := tofuEndpoint(addr, true); got != applies {
			t.Errorf("mainnet %s: %v, want %v", addr, got, applies)
		}
		if tofuEndpoint(addr, false) {
			t.Errorf("testnet %s: trust on first use applies", addr)
		}
	}
}

// TestObserverCandidatesPreferAuthenticated: within a health partition,
// servers a dial authenticates come first.
func TestObserverCandidatesPreferAuthenticated(t *testing.T) {
	resetServerHealth()
	now := time.Now()
	unpinned := &ServerAddr{Proto: "ssl", Addr: "unpinned:1", SkipVerify: true}
	expiredCert := newTestCert(t, newTestKey(t), now.Add(-2*time.Hour), now.Add(-time.Hour))
	expiredShipped := &ServerAddr{Proto: "ssl", Addr: "expired:1", Cert: expiredCert.tls.Certificate[0]}
	ca := &ServerAddr{Proto: "ssl", Addr: "ca:1"}
	pinned := &ServerAddr{Proto: "ssl", Addr: "pinned:1", SkipVerify: true}
	p := mustServerPool(t, t.TempDir(), []*ServerAddr{expiredShipped, unpinned, ca, pinned})
	p.now = func() time.Time { return now }
	p.entries["pinned:1"].setPin(certPin{spki: [32]byte{1}, notAfter: now.Add(time.Hour), pinnedAt: now})
	var got []string
	for _, sv := range p.observerCandidates() {
		got = append(got, sv.Addr)
	}
	// An expired shipped pin on a learnable endpoint would accept a
	// first-use certificate, so it ranks with the unauthenticated.
	if strings.Join(got, ",") != "ca:1,pinned:1,expired:1,unpinned:1" {
		t.Fatalf("observer order %v", got)
	}
}

// TestAtomicWriteFile: the file is replaced whole and no temporary file is
// left behind.
func TestAtomicWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db.json")
	for _, content := range []string{"first", "second"} {
		if err := atomicWriteFile(path, []byte(content)); err != nil {
			t.Fatalf("atomicWriteFile: %v", err)
		}
		if raw, _ := os.ReadFile(path); string(raw) != content {
			t.Fatalf("content %q, want %q", raw, content)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("%d files in the directory, want 1", len(entries))
	}
}

// newCASignedCert returns a certificate for 127.0.0.1 under a fresh key,
// signed by caCert.
func newCASignedCert(t *testing.T, caCert *x509.Certificate, caKey *ecdsa.PrivateKey, from, until time.Time) testCert {
	t.Helper()
	key := newTestKey(t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(certSerial.Add(1)),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    from,
		NotAfter:     until,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	return testCert{tls: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, leaf: leaf}
}

// TestSkipVerifyCAVerifiedFirst: a SkipVerify server whose certificate
// verifies against the CA roots for its host is accepted ahead of first use
// and gets a CA mark, extended by a renewal under a new key even when the
// write fails. While the mark is active, across a restart, a self-signed
// certificate is refused instead of pinned. Once it lapses, a self-signed
// certificate is pinned on first use. A CA-verified certificate under another
// key then replaces that active pin with a CA mark: the operator moved to a
// CA-issued certificate.
func TestSkipVerifyCAVerifiedFirst(t *testing.T) {
	enableLoopbackTOFU(t)
	resetServerHealth()
	now := time.Now()
	clock := now
	caKey := newTestKey(t)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(certSerial.Add(1)),
		Subject:               pkix.Name{CommonName: "electrum test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(240 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	old := caRoots
	caRoots = roots
	t.Cleanup(func() { caRoots = old })

	first := newCASignedCert(t, caCert, caKey, now.Add(-time.Hour), now.Add(12*time.Hour))
	pres := &presenter{cert: first}
	f, params := newFakeTLSServer(t, 3, pres.get)
	sv := f.addr()
	addr := normalizeAddr(sv.Addr)
	dataDir := t.TempDir()
	caUntil := func(n *Network) time.Time {
		n.pool.mtx.Lock()
		defer n.pool.mtx.Unlock()
		return n.pool.entries[addr].CertCAUntil
	}

	n := pinnedNetwork(t, params, sv, dataDir, &clock)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("CA-verified certificate: %v", err)
	}
	if !n.pinFor(addr).isZero() || !caUntil(n).Equal(first.leaf.NotAfter) {
		t.Fatal("CA-verified certificate did not record a CA mark at its expiry without a pin")
	}
	n.pool.mtx.Lock()
	authed := n.pool.authenticatedLocked(&ServerAddr{Proto: "ssl", Addr: addr, SkipVerify: true}, clock)
	n.pool.writeFile = func(string, []byte) error { return errors.New("injected write failure") }
	n.pool.mtx.Unlock()
	if !authed {
		t.Fatal("server with an active CA mark not ranked as authenticated")
	}
	renewed := newCASignedCert(t, caCert, caKey, now.Add(-time.Hour), now.Add(48*time.Hour))
	pres.set(renewed)
	if err := dialOnce(t, n, sv); err != nil {
		t.Fatalf("CA-verified renewal under a new key with a failing write: %v", err)
	}
	if !caUntil(n).Equal(renewed.leaf.NotAfter) {
		t.Fatal("renewal did not extend the CA mark")
	}
	n.pool.mtx.Lock()
	n.pool.writeFile = atomicWriteFile
	n.pool.mtx.Unlock()

	impostor := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(240*time.Hour))
	pres.set(impostor)
	if err := dialOnce(t, n, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("self-signed certificate under an active CA mark: got %v, want errCertPinMismatch", err)
	}
	restarted := pinnedNetwork(t, params, sv, dataDir, &clock)
	if err := dialOnce(t, restarted, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("self-signed certificate under a CA mark after a restart: got %v, want errCertPinMismatch", err)
	}
	if !restarted.pinFor(addr).isZero() {
		t.Fatal("self-signed certificate pinned under an active CA mark")
	}

	clock = now.Add(49 * time.Hour) // the CA mark has lapsed
	if err := dialOnce(t, restarted, sv); err != nil {
		t.Fatalf("self-signed certificate after the CA mark lapsed: %v", err)
	}
	if got := restarted.pinFor(addr); got.spki != spkiHash(impostor.leaf) {
		t.Fatal("self-signed certificate not pinned on first use after the CA mark lapsed")
	}
	if !restarted.pinFor(addr).activeAt(clock) {
		t.Fatal("fixture: the learned pin is not active")
	}
	moved := newCASignedCert(t, caCert, caKey, clock.Add(-time.Hour), clock.Add(48*time.Hour))
	pres.set(moved)
	if err := dialOnce(t, restarted, sv); err != nil {
		t.Fatalf("CA-verified certificate under an active learned pin: %v", err)
	}
	if !restarted.pinFor(addr).isZero() || !caUntil(restarted).Equal(moved.leaf.NotAfter) {
		t.Fatal("CA-verified certificate did not replace the learned pin with a CA mark")
	}
	if got := storedPin(t, dataDir, addr); !got.isZero() {
		t.Fatal("replaced learned pin still in the database")
	}
	// The mark now binds: the old self-signed key is refused.
	pres.set(impostor)
	if err := dialOnce(t, restarted, sv); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("replaced self-signed key under the CA mark: got %v, want errCertPinMismatch", err)
	}
}

// TestCAMarkWinsConcurrentEnroll: of two first-use dials committing at once,
// one CA-verified and one self-signed, the CA mark wins in either order.
func TestCAMarkWinsConcurrentEnroll(t *testing.T) {
	now := time.Now()
	ca := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(24*time.Hour))
	self := newTestCert(t, newTestKey(t), now.Add(-time.Hour), now.Add(240*time.Hour))
	sv := &ServerAddr{Proto: "ssl", Addr: "a:1", SkipVerify: true}
	setup := func() (*serverPool, *tlsPolicy, *tlsPolicy) {
		p := mustServerPool(t, t.TempDir(), []*ServerAddr{sv})
		p.now = func() time.Time { return now }
		caPol, selfPol := p.tlsPolicy(sv, true), p.tlsPolicy(sv, true)
		if caPol.mode != pinEnroll {
			t.Fatalf("fixture: mode %d, want pinEnroll", caPol.mode)
		}
		caPol.caVerified.Store(true)
		return p, caPol, selfPol
	}

	p, caPol, selfPol := setup()
	if err := p.recordPin("a:1", selfPol, self.leaf); err != nil {
		t.Fatalf("self-signed first: %v", err)
	}
	if err := p.recordPin("a:1", caPol, ca.leaf); err != nil {
		t.Fatalf("CA-verified second: %v", err)
	}
	if e := p.entries["a:1"]; !e.pin().isZero() || !e.CertCAUntil.Equal(ca.leaf.NotAfter) {
		t.Fatal("CA-verified commit did not replace the concurrent first-use pin")
	}

	p, caPol, selfPol = setup()
	if err := p.recordPin("a:1", caPol, ca.leaf); err != nil {
		t.Fatalf("CA-verified first: %v", err)
	}
	if err := p.recordPin("a:1", selfPol, self.leaf); !errors.Is(err, errCertPinMismatch) {
		t.Fatalf("self-signed after a CA mark: got %v, want errCertPinMismatch", err)
	}
	if !p.entries["a:1"].pin().isZero() {
		t.Fatal("self-signed key pinned over a CA mark")
	}
}
