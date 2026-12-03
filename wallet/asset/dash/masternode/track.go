// Copyright 2026 The Caribou Developers.
// Use of this source code is governed by an ISC license that can be found in
// the LICENSE file.

package masternode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/btcsuite/btcd/chaincfg/chainhash"

	"github.com/bisoncraft/caribou/wallet/utxowallet/electrum"
)

// A shared masternode is found without reading the history of the shared
// collateral script, which every shared masternode on the network adds to and a
// server refuses past its limit:
//
//   - A registration the wallet has the transaction of is added with Track, and
//     proven by a merkle proof once it is mined. The wallet has it, as the
//     registration spends its own funds.
//   - A dissolution pays the refund script of every share but the actor's,
//     which Dash Core enforces, so Refresh reads the history of the refund
//     scripts of the shares of the masternodes the wallet holds. That finds a
//     dissolution that the wallet's share is the actor of and pays itself
//     nothing, through the other shares' scripts. A dissolution that pays a
//     wallet address is also added with Track when the wallet records it.
//
// A known limit: the dissolution that the wallet's own share is the actor of
// and pays itself nothing is found only in the other shares' refund scripts. If
// a server always refuses the history of every one of them, as it does a script
// that is too busy, the wallet cannot prove it, and the error says which
// masternodes are not watched. Electrum has no call that gives the spender of
// a collateral without a history. Such a masternode that the server does not
// know is listed as MaybeDissolved, and stays staked.
//
// Discover is the only thing that reads the shared script, to restore a wallet
// that has no transaction to give.

// Track adds a transaction of the wallet's, a shared registration or a
// dissolution, to be proven by Refresh once it is mined. height is the height
// of its block if it is known, and 0 if not. It is saved while the transaction
// is tracked, and a wrong one costs a request. It makes no network call.
//
// A registration is kept only if one of its share owner keys is the wallet's,
// which may derive keys, so it can fail on a locked wallet that has not cached
// them; any other is ErrNotOurs. A dissolution is kept until Refresh proves it
// as the spend of a masternode of the wallet's, and stays tracked until then:
// Untrack removes one that is not wanted.
func (m *Manager) Track(raw []byte, height int32) error {
	return m.track(raw, height, false)
}

// TrackWallet is Track for a transaction the wallet has, which the caller
// untracks once the wallet no longer does.
func (m *Manager) TrackWallet(raw []byte, height int32) error {
	return m.track(raw, height, true)
}

// track tracks raw. fromWallet is for a transaction the wallet has, which the
// caller may untrack once the wallet no longer does.
func (m *Manager) track(raw []byte, height int32, fromWallet bool) error {
	id, err := trackable(raw)
	if err != nil {
		return err
	}
	tx, err := decodeTx(raw)
	if err != nil {
		return err
	}
	up := Update{Track: [][]byte{raw}}
	if fromWallet {
		up.Wallet = []chainhash.Hash{id}
	}
	if tx.Type == txTypeProReg {
		snap, err := m.store.Load()
		if err != nil {
			return err
		}
		mn, err := RegistrationMN(tx, 1)
		if err != nil {
			return err
		}
		ours, newIDs, minNext, err := m.matchOwners(snap, []*candidate{{tx: tx, mn: mn}})
		if err != nil {
			return err
		}
		if !isOurs(mn, ours) {
			return ErrNotOurs
		}
		up.OwnerKeyIDs, up.MinNextOwner = newIDs, minNext
	}
	if height > 0 {
		up.TrackHeights = map[chainhash.Hash]int32{id: height}
	}
	if err := m.store.Save(up); err != nil {
		return err
	}
	if height > 0 {
		m.mu.Lock()
		m.hints[id] = height
		delete(m.hintTried, id)
		m.mu.Unlock()
	}
	return nil
}

// TrackTxID fetches the transaction with id and tracks it, for a registration
// that is known by its id and not by its bytes. The bytes are the server's
// word, but a registration is only taken once Refresh has proven them by a
// merkle proof, so a server cannot make the wallet hold one it did not mine.
func (m *Manager) TrackTxID(ctx context.Context, id chainhash.Hash) error {
	rawHex, err := m.chain.GetRawTransaction(ctx, id.String())
	if err != nil {
		return fmt.Errorf("transaction %s: %w", id, err)
	}
	raw, err := hex.DecodeString(rawHex)
	if err != nil {
		return fmt.Errorf("transaction %s: %w", id, err)
	}
	if len(raw) == 64 {
		return fmt.Errorf("transaction %s is 64 bytes", id)
	}
	tx, err := decodeTx(raw)
	if err != nil {
		return fmt.Errorf("transaction %s: %w", id, err)
	}
	if tx.TxHash() != id {
		return fmt.Errorf("transaction %s is served as %s", id, tx.TxHash())
	}
	return m.track(raw, 0, false)
}

// Untrack stops waiting for a transaction, such as one the wallet has dropped
// because another spent its inputs. It does nothing for a transaction that is
// not tracked, and does not touch one that has been proven.
func (m *Manager) Untrack(id chainhash.Hash) error {
	m.mu.Lock()
	delete(m.hints, id)
	delete(m.hintTried, id)
	m.mu.Unlock()
	return m.store.Save(Update{Untrack: []chainhash.Hash{id}})
}

// Refresh proves the wallet's tracked transactions that are mined, and finds
// the dissolutions of its masternodes in the history of the refund scripts of
// its shares. It does not read the history of the shared collateral script.
//
// What is stored stays while the block that proved it is still in the chain,
// whatever a server says now: a server that leaves a masternode out, or a spend
// out, cannot make the wallet forget it. A registration whose block is gone is
// tracked again and proven by the block it is in now. A dissolution whose block
// is gone is found again in the history of the refund scripts, or tracked with Track.
//
// A tracked transaction that cannot be proven yet stays tracked. Every error is
// returned, joined, once what could be proven is saved. A transaction below the
// headers cannot be proven ever, and is reported once, as ErrUnprovable, and
// no longer tracked.
func (m *Manager) Refresh(ctx context.Context) error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	snap, err := m.store.Load()
	if err != nil {
		return err
	}
	tip := m.chain.Tip()
	if m.chain.HeaderByHeight(tip) == nil {
		return fmt.Errorf("no header at tip %d", tip)
	}
	stored, err := parseRegistrations(snap)
	if err != nil {
		return err
	}
	up := Update{Dissolutions: make(map[chainhash.Hash]Spend), TrackHeights: make(map[chainhash.Hash]int32)}
	live, known := m.reconcile(snap, stored, &up)

	// What is waiting to be proven: the stored ones, and those just dropped.
	tracked := make(map[chainhash.Hash][]byte, len(snap.Tracked)+len(up.Track))
	for id, raw := range snap.Tracked {
		tracked[id] = raw
	}
	for _, raw := range up.Track {
		tx, err := decodeTx(raw)
		if err != nil {
			return err
		}
		tracked[tx.TxHash()] = raw
	}
	ids := make([]chainhash.Hash, 0, len(tracked))
	for id := range tracked {
		ids = append(ids, id)
	}
	// A fixed order makes a scan repeatable.
	slices.SortFunc(ids, func(a, b chainhash.Hash) int { return slices.Compare(a[:], b[:]) })

	var errs []error
	unprovable := 0
	var dissolutions []*candidate
	for _, id := range ids {
		// Already proven and stored, so there is nothing to wait for.
		if _, ok := known[id]; ok {
			up.Untrack = append(up.Untrack, id)
			continue
		}
		raw := tracked[id]
		tx, err := decodeTx(raw)
		if err != nil {
			return err
		}
		c := &candidate{txid: id, raw: raw, tx: tx}
		if tx.Type != txTypeProReg {
			dissolutions = append(dissolutions, c)
			continue
		}
		if c.mn, err = RegistrationMN(tx, 1); err != nil {
			return err
		}
		height, block, found, err := m.proveMined(ctx, id, raw, tip, 0)
		switch {
		case errors.Is(err, errBelowHeaders):
			unprovable++
			up.Untrack = append(up.Untrack, id)
		case err != nil:
			errs = append(errs, err)
		case found:
			c.mn, err = RegistrationMN(tx, height)
			if err != nil {
				return err
			}
			up.Registrations = append(up.Registrations, Registration{Height: height, Block: block, Tx: raw})
			live[id] = c.mn
			known[id] = struct{}{}
			delete(m.unknownSince, id)
		default:
			// Not mined. One the server has not known for a day's blocks was
			// dropped, such as when another participant spent their
			// contribution, which the wallet may never see, and is not waited
			// for.
			at, asked := m.asked[id]
			if !asked {
				delete(m.unknownSince, id)
				break
			}
			if _, ok := m.unknownSince[id]; !ok {
				m.unknownSince[id] = at
			}
			if tip-m.unknownSince[id] >= unknownLimit {
				up.Untrack = append(up.Untrack, id)
				delete(m.unknownSince, id)
				delete(m.asked, id)
			}
		}
	}

	// A dissolution is found in the history of the refund scripts of the shares
	// of the wallet's that are held.
	held := func() map[chainhash.Hash]*SharedMN {
		out := make(map[chainhash.Hash]*SharedMN, len(live))
		for h, mn := range live {
			if _, gone := up.Dissolutions[h]; !gone {
				out[h] = mn
			}
		}
		return out
	}
	found, err := m.refundHistory(ctx, held(), known, tip)
	if err != nil {
		errs = append(errs, err)
	}
	dissolutions = append(dissolutions, found...)

	for _, c := range dissolutions {
		matched := false
		for h, mn := range held() {
			if !mn.SpendsCollateral(c.tx) {
				continue
			}
			matched = true
			height, block, ok, err := m.proveMined(ctx, c.txid, c.raw, tip, c.height)
			switch {
			case errors.Is(err, errBelowHeaders):
				unprovable++
				up.Untrack = append(up.Untrack, c.txid)
				// Reported once: a refund history lists it again.
				m.seen[c.txid] = struct{}{}
			case err != nil:
				errs = append(errs, err)
				if c.height > 0 {
					// Found in a history, which is not read again for a while.
					m.readAgainSoon(tip)
				}
			case ok:
				up.Dissolutions[h] = Spend{Height: height, Block: block, TxID: c.txid, Tx: c.raw}
			}
		}
		// A tracked dissolution may be of a masternode that is not proven yet,
		// but not forever: one that spends nothing the wallet holds for a
		// day's blocks is not waited for.
		if _, tracked := snap.Tracked[c.txid]; tracked {
			switch {
			case matched:
				delete(m.idle, c.txid)
			default:
				if m.idle[c.txid]++; m.idle[c.txid] > idleLimit {
					up.Untrack = append(up.Untrack, c.txid)
					delete(m.idle, c.txid)
				}
			}
		}
	}

	if err := m.store.Save(up); err != nil {
		return err
	}
	after, err := m.store.Load()
	if err != nil {
		return err
	}
	if err := m.install(after); err != nil {
		return err
	}
	// A hint has done its work once the transaction is proven or given up.
	m.mu.Lock()
	drop := func(id chainhash.Hash) {
		delete(m.hints, id)
		delete(m.hintTried, id)
		delete(m.asked, id)
		delete(m.unknownSince, id)
	}
	for _, id := range up.Untrack {
		drop(id)
	}
	// What is not waited for any more, because Untrack was called for it, is
	// not remembered as asked.
	waiting := make(map[chainhash.Hash]struct{}, len(tracked)+len(dissolutions))
	for id := range tracked {
		waiting[id] = struct{}{}
	}
	for _, c := range dissolutions {
		waiting[c.txid] = struct{}{}
	}
	for id := range m.asked {
		if _, ok := waiting[id]; !ok {
			delete(m.asked, id)
		}
	}
	for id := range m.unknownSince {
		if _, ok := waiting[id]; !ok {
			delete(m.unknownSince, id)
		}
	}
	for _, r := range up.Registrations {
		if tx, err := decodeTx(r.Tx); err == nil {
			drop(tx.TxHash())
		}
	}
	for _, sp := range up.Dissolutions {
		drop(sp.TxID)
	}
	m.mu.Unlock()
	if unprovable > 0 {
		errs = append(errs, fmt.Errorf("%w: %d skipped and no longer tracked", ErrUnprovable, unprovable))
	}
	return errors.Join(errs...)
}

// refundHistory reads the history of the refund script of every share of the
// wallet's in mns, and returns the transactions in it that spend a collateral
// of mns. A transaction that is not a dissolution is remembered, as what it
// spends cannot change. Entries that are not mined, or are above the headers, are left for a
// later Refresh. known are the transactions already stored.
func (m *Manager) refundHistory(ctx context.Context, mns map[chainhash.Hash]*SharedMN, known map[chainhash.Hash]struct{}, tip int32) ([]*candidate, error) {
	// A dissolution pays the refund script of every share but the actor's, and
	// the actor's is paid or not as it chooses. So the history of the scripts
	// of all the shares has every dissolution, including one that the wallet's
	// share is the actor of and pays itself nothing.
	scripts := make(map[string]struct{})
	// owners are the masternodes each script is a share's of, to say which a
	// refused script leaves unwatched.
	owners := make(map[string][]chainhash.Hash)
	// A masternode that was not held at the last read is read at once, not
	// when the next read is due.
	fresh := false
	for h := range mns {
		if _, ok := m.refundSeen[h]; !ok {
			fresh = true
		}
	}
	if tip-m.refundAt < refundEvery && !fresh {
		return nil, nil
	}
	minHeight := int32(0)
	for _, mn := range mns {
		for i := range mn.Shares {
			sh := scriptHash(mn.Shares[i].RefundScript)
			scripts[sh] = struct{}{}
			if !slices.Contains(owners[sh], mn.ProTxHash) {
				owners[sh] = append(owners[sh], mn.ProTxHash)
			}
			if minHeight == 0 || mn.RegisteredHeight < minHeight {
				minHeight = mn.RegisteredHeight
			}
		}
	}
	if len(scripts) == 0 {
		return nil, nil
	}
	m.refundAt = tip
	m.refundWasFailing, m.refundFailing = m.refundFailing, false
	m.refundSeen = make(map[chainhash.Hash]struct{}, len(mns))
	for h := range mns {
		m.refundSeen[h] = struct{}{}
	}
	hashes := make([]string, 0, len(scripts))
	for sh := range scripts {
		hashes = append(hashes, sh)
	}
	slices.Sort(hashes)
	// A script of a masternode that is no longer held is not waited on.
	for sh := range m.refundFailed {
		if _, ok := scripts[sh]; !ok {
			delete(m.refundFailed, sh)
		}
	}

	var cands []*candidate
	var errs []error
	listed := make(map[chainhash.Hash]struct{})
	for _, sh := range hashes {
		// A script that a server refuses for its size is not asked for again
		// for a while.
		if last, ok := m.refundFailed[sh]; ok && tip-last < refundBackoff {
			continue
		}
		history, err := m.chain.GetHistory(ctx, sh)
		if err != nil {
			// The others are still read: one script that a server will not
			// give does not hide the rest.
			// Only a refusal is backed off: it will be refused again, and leaves
			// the masternodes unwatched. Any other failure is asked again at the
			// next read.
			if historyTooLarge(err) {
				m.refundFailed[sh] = tip
				errs = append(errs, fmt.Errorf("refund script history of masternodes %v is not watched: %w", owners[sh], err))
			} else {
				errs = append(errs, fmt.Errorf("refund script history: %w", err))
				m.readAgainSoon(tip)
			}
			continue
		}
		delete(m.refundFailed, sh)
		for _, e := range history {
			if e.Height <= 0 || e.Height > tip || e.Height < minHeight {
				continue
			}
			id, err := chainhash.NewHashFromStr(e.TxHash)
			if err != nil {
				errs = append(errs, fmt.Errorf("history txid %q: %w", e.TxHash, err))
				continue
			}
			if _, ok := known[*id]; ok {
				continue
			}
			if _, ok := m.seen[*id]; ok {
				continue
			}
			if _, ok := listed[*id]; ok {
				continue
			}
			listed[*id] = struct{}{}
			rawHex, err := m.chain.GetRawTransaction(ctx, e.TxHash)
			if err != nil {
				errs = append(errs, fmt.Errorf("transaction %s: %w", e.TxHash, err))
				m.readAgainSoon(tip)
				continue
			}
			raw, err := hex.DecodeString(rawHex)
			if err != nil {
				errs = append(errs, fmt.Errorf("transaction %s: %w", e.TxHash, err))
				continue
			}
			tx, err := decodeTx(raw)
			if err != nil {
				errs = append(errs, fmt.Errorf("transaction %s: %w", e.TxHash, err))
				continue
			}
			// The proof is of the id, so the bytes must be the transaction with it.
			if tx.TxHash() != *id {
				errs = append(errs, fmt.Errorf("transaction %s is served as %s", e.TxHash, tx.TxHash()))
				continue
			}
			spends := false
			for _, mn := range mns {
				if mn.SpendsCollateral(tx) {
					spends = true
					break
				}
			}
			if !spends {
				// Only a dissolution can spend a shared collateral, and one may
				// belong to a masternode that is not held yet, so only what is
				// not one is remembered.
				if tx.Type != txTypeProDis {
					m.seen[*id] = struct{}{}
				}
				continue
			}
			cands = append(cands, &candidate{height: e.Height, txid: *id, raw: raw, tx: tx})
		}
	}
	// A masternode whose spend was just found is not in doubt.
	unspent := make(map[chainhash.Hash]*SharedMN, len(mns))
	for h, mn := range mns {
		if !slices.ContainsFunc(cands, func(c *candidate) bool { return mn.SpendsCollateral(c.tx) }) {
			unspent[h] = mn
		}
	}
	errs = append(errs, m.checkUnwatched(ctx, unspent))
	return cands, errors.Join(errs...)
}

// checkUnwatched asks the server about each masternode of mns whose dissolution
// by the wallet's own share could go unseen: one whose other shares' refund
// scripts are all refused, or all of its scripts if every share is the
// wallet's. One the server does not know is marked as maybe dissolved, and
// reported when it is first marked. A request that fails otherwise leaves the
// mark as it was, and a server without protx is not reported.
func (m *Manager) checkUnwatched(ctx context.Context, mns map[chainhash.Hash]*SharedMN) error {
	var unwatched []chainhash.Hash
	m.mu.Lock()
	for h, mn := range mns {
		others, othersRefused, refused := 0, 0, 0
		for i := range mn.Shares {
			_, failed := m.refundFailed[scriptHash(mn.Shares[i].RefundScript)]
			if failed {
				refused++
			}
			if _, ours := m.owned[mn.Shares[i].KeyIDOwner]; !ours {
				others++
				if failed {
					othersRefused++
				}
			}
		}
		if (others > 0 && othersRefused == others) || refused == len(mn.Shares) {
			unwatched = append(unwatched, h)
		}
	}
	for h := range m.maybeDissolved {
		if !slices.Contains(unwatched, h) {
			delete(m.maybeDissolved, h)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(unwatched, func(a, b chainhash.Hash) int { return slices.Compare(a[:], b[:]) })

	var errs []error
	for _, h := range unwatched {
		_, err := m.chain.ProTxInfo(ctx, h)
		switch {
		case err == nil:
			m.mu.Lock()
			delete(m.maybeDissolved, h)
			m.mu.Unlock()
		case errors.Is(err, electrum.ErrProTxNotFound):
			m.mu.Lock()
			_, marked := m.maybeDissolved[h]
			m.maybeDissolved[h] = struct{}{}
			m.mu.Unlock()
			if !marked {
				errs = append(errs, fmt.Errorf("masternode %s may be dissolved: the server does not know it, and refuses the history that would prove it", h))
			}
		case errors.Is(err, electrum.ErrProTxUnsupported):
			// The server cannot say, and never will.
		default:
			errs = append(errs, fmt.Errorf("protx info of unwatched masternode %s: %w", h, err))
		}
	}
	return errors.Join(errs...)
}

// readAgainSoon brings the next read of the refund scripts forward to refundRetry
// blocks from tip, for a history that could not be read, or a dissolution found
// in one that could not be fetched or proven, which is not seen again until the
// scripts are read.
func (m *Manager) readAgainSoon(tip int32) {
	m.refundFailing = true
	// Only the first of a run of failing reads is followed by an early one, so
	// an entry that never fetches costs a read every refundEvery blocks.
	if m.refundWasFailing {
		return
	}
	m.refundAt = min(m.refundAt, tip-refundEvery+refundRetry)
}

// errBelowHeaders is returned by proveMined for a transaction in a block below
// the headers the chain holds, which cannot be proven.
var errBelowHeaders = errors.New("transaction is below the chain's headers")

// proveMined finds the block that holds the transaction and proves it by a
// merkle proof against the header the chain holds. found is false if it is not
// mined, or its block is not among the headers yet, and then it is looked for
// again. A height the wallet has from its own transactions or a history, given
// or told to Track, is tried first and kept if it does not prove, and one below
// the headers is final: nothing can be proven there, which is errBelowHeaders.
// Otherwise the server says which block, which is its word and only says where
// to ask: the proof decides, and a block the chain has no header for is not yet
// synced to, whatever the server says of how deep it is, so it never gives a
// transaction up. A server that does not know the transaction is asked again
// only every askAgain blocks.
func (m *Manager) proveMined(ctx context.Context, id chainhash.Hash, raw []byte, tip, height int32) (int32, chainhash.Hash, bool, error) {
	hint := height
	// A height from a history is tried at every read; one from Track is the
	// only one the wallet has, and is tried again only every askAgain blocks.
	tracked := hint == 0
	if tracked {
		m.mu.RLock()
		hint = m.hints[id]
		m.mu.RUnlock()
	}
	start := m.chain.StartHeight()
	if hint > 0 && hint < start {
		return 0, chainhash.Hash{}, false, errBelowHeaders
	}
	if hint >= start && hint > 0 && hint <= tip {
		m.mu.RLock()
		last, tried := m.hintTried[id]
		m.mu.RUnlock()
		if !tracked || !tried || tip-last >= askAgain {
			block, err := m.prove(ctx, id, raw, hint)
			if err == nil {
				return hint, block, true, nil
			}
			// A proof that failed does not make the wallet's height wrong: the
			// request may have timed out, or the server be a block behind, and
			// nothing gives the height again. It is kept and tried again after
			// askAgain blocks, and the server is asked which block now.
			if tracked {
				m.mu.Lock()
				m.hintTried[id] = tip
				m.mu.Unlock()
			}
		}
	}
	if last, ok := m.asked[id]; ok && tip-last < askAgain {
		return 0, chainhash.Hash{}, false, nil
	}
	v, err := m.chain.GetTransactionVerbose(ctx, id.String())
	if err != nil {
		if unknownTx(err) {
			m.asked[id] = tip
			return 0, chainhash.Hash{}, false, nil
		}
		return 0, chainhash.Hash{}, false, fmt.Errorf("transaction %s: %w", id, err)
	}
	delete(m.asked, id)
	if v.BlockHash == "" {
		return 0, chainhash.Hash{}, false, nil
	}
	bh, err := chainhash.NewHashFromStr(v.BlockHash)
	if err != nil {
		return 0, chainhash.Hash{}, false, fmt.Errorf("transaction %s: block hash %q: %w", id, v.BlockHash, err)
	}
	height, _, ok := m.chain.HeaderByHash(bh)
	if !ok {
		return 0, chainhash.Hash{}, false, nil
	}
	if height > tip {
		return 0, chainhash.Hash{}, false, nil
	}
	block, err := m.prove(ctx, id, raw, height)
	if err != nil {
		return 0, chainhash.Hash{}, false, err
	}
	return height, block, true, nil
}

// scriptHash is the electrum scripthash of a script: the sha256 of it, reversed,
// in hex.
func scriptHash(script []byte) string {
	sum := sha256.Sum256(script)
	slices.Reverse(sum[:])
	return hex.EncodeToString(sum[:])
}

// historyTooLarge reports whether err is a server refusing to give the history
// of a script for its size, as ElectrumX does.
func historyTooLarge(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "history too large")
}

// unknownTx reports whether err is a server saying it has no such transaction,
// which a transaction that was dropped or double spent is.
func unknownTx(err error) bool {
	var rpc electrum.RPCError
	if !errors.As(err, &rpc) {
		var p *electrum.RPCError
		if !errors.As(err, &p) {
			return false
		}
		rpc = *p
	}
	msg := strings.ToLower(rpc.Message)
	return strings.Contains(msg, "no such") || strings.Contains(msg, "not found") || strings.Contains(msg, "unknown")
}

const (
	// askAgain is how many blocks pass before a server that did not know a
	// transaction is asked again.
	askAgain = 10
	// refundEvery is how many blocks pass between reads of the refund scripts.
	// The wallet is told of a dissolution that pays its own share, which it
	// subscribes to, so this is for one that does not, and for a restore.
	refundEvery = 10
	// refundRetry is how many blocks pass before the refund scripts are read
	// again after a dissolution in one could not be fetched or proven.
	refundRetry = 2
	// refundBackoff is how many blocks pass before a refund script that the
	// server refused for its size is asked for again.
	refundBackoff = 60
	// idleLimit is how many Refreshes a tracked dissolution spends nothing the
	// wallet holds before it is no longer tracked.
	idleLimit = 144
	// unknownLimit is how many blocks a tracked registration that the server
	// does not know is waited for.
	unknownLimit = 144
)
