// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package txdb

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/util/kvstore"
)

// ErrBadCursor is returned by Feed for a cursor it cannot use.
const ErrBadCursor = util.ErrorKind("invalid feed cursor")

const (
	// FeedScanLimit is the most time index entries one Feed request checks.
	// No index orders transactions by type and time, so a rare type can
	// need a scan of the whole history to fill a page. A request stops at
	// this many entries and returns what it found, with its cursor at the
	// last entry checked.
	FeedScanLimit = 2000
	// FeedMaxRows is the most transactions one Feed request returns. A
	// request for more, or for none, gets this many.
	FeedMaxRows = 100

	feedCursorVersion = 1
	// maxFeedPosition bounds a time index position: bbolt keys are at most
	// 32,768 bytes, and Badger positions are 16. A cursor is checked against
	// this bound before it is decoded.
	maxFeedPosition = 32768
	// minFeedPosition is a time followed by at least one byte of the
	// engine's suffix.
	minFeedPosition = 8 + 1
)

// maxFeedCursorLen is the longest encoded cursor Feed decodes.
var maxFeedCursorLen = base64.RawURLEncoding.EncodedLen(1 + maxFeedPosition)

// FeedRequest is a request for one page of the transaction feed: the history of
// a set of assets across all networks, newest first. A transaction is ordered
// by its timestamp, or without one by its last known time (see FeedTx).
type FeedRequest struct {
	// Assets is the set of assets to include. An empty set returns nothing.
	Assets []uint32
	// Types, when not nil, is the set of transaction types to include. A nil
	// Types includes all types; an empty, non-nil Types returns nothing.
	Types []TransactionType
	// Cursor is the Cursor of the previous page, or empty for the first page.
	Cursor string
	// N is the most transactions to return, capped at FeedMaxRows. N <= 0
	// means FeedMaxRows.
	N int
}

// FeedTx is a transaction in the feed with the time it is ordered by: its
// timestamp, or for one without a timestamp its last known time (the time it
// was first stored, or the block time it kept after a reorganization).
type FeedTx struct {
	*WalletTransaction
	Time uint64 `json:"time"`
}

// FeedResponse is one page of the transaction feed.
type FeedResponse struct {
	// Txs are the matching transactions, newest first. A page can be short,
	// or empty, while more remain.
	Txs []*FeedTx
	// Cursor is the opaque position of the last entry checked, to pass as
	// the next request's Cursor. It is empty only when nothing has been
	// checked yet. Whenever More is set, it differs from the request's
	// cursor.
	Cursor string
	// CursorTime is the time of the entry at Cursor. Every transaction on
	// later pages is ordered at or before it. Zero when Cursor is empty.
	CursorTime uint64
	// More is set when the request stopped at its row or scan limit, so
	// further entries may remain. The page that follows can be empty.
	More bool
}

func encodeFeedCursor(pos []byte) string {
	b := make([]byte, 1+len(pos))
	b[0] = feedCursorVersion
	copy(b[1:], pos)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeFeedCursor returns the time index position in a cursor. Its length is
// checked before it is decoded.
func decodeFeedCursor(cursor string) ([]byte, error) {
	if len(cursor) > maxFeedCursorLen {
		return nil, fmt.Errorf("%w: %d characters, at most %d", ErrBadCursor, len(cursor), maxFeedCursorLen)
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadCursor, err)
	}
	if len(b) == 0 || b[0] != feedCursorVersion {
		return nil, fmt.Errorf("%w: unknown version", ErrBadCursor)
	}
	pos := b[1:]
	if len(pos) < minFeedPosition || len(pos) > maxFeedPosition {
		return nil, fmt.Errorf("%w: position of %d bytes", ErrBadCursor, len(pos))
	}
	return pos, nil
}

// Feed returns one page of the history of a set of assets, across every
// network, newest first, read from the time index. Each page resumes strictly
// after the previous page's cursor, which is an index position rather than a
// transaction, so it still works when the transaction there has since moved or
// been removed. A transaction that moves to a time above the cursor between
// pages is not returned by later pages; a caller learns of such changes from
// the change handler (see SetChangeHandler) and reloads from the top.
func (db *TxDB) Feed(req *FeedRequest) (*FeedResponse, error) {
	var after []byte
	if req.Cursor != "" {
		var err error
		if after, err = decodeFeedCursor(req.Cursor); err != nil {
			return nil, err
		}
	}
	resp := &FeedResponse{Txs: make([]*FeedTx, 0), Cursor: req.Cursor}
	if after != nil {
		resp.CursorTime = binary.BigEndian.Uint64(after[:8])
	}
	if len(req.Assets) == 0 || (req.Types != nil && len(req.Types) == 0) {
		return resp, nil
	}
	assets := make(map[uint32]bool, len(req.Assets))
	for _, a := range req.Assets {
		assets[a] = true
	}
	var types map[TransactionType]bool
	if req.Types != nil {
		types = make(map[TransactionType]bool, len(req.Types))
		for _, t := range req.Types {
			types[t] = true
		}
	}
	n := req.N
	if n <= 0 || n > FeedMaxRows {
		n = FeedMaxRows
	}

	var last []byte // position of the last entry checked
	var lastTime uint64
	var scanned int
	opts := []IterationOption{WithReverse()}
	if after != nil {
		opts = append(opts, kvstore.WithAfter(after))
	}
	err := db.timeIndex.Iterate(nil, func(it StoreIter) error {
		// The time is read from the entry the index function stored, which
		// must be exactly a time. Reading it from the position would take a
		// short entry's suffix bytes as part of the time.
		var effTime uint64
		if err := it.Entry(func(e []byte) error {
			if len(e) != 8 {
				return fmt.Errorf("time index entry of %d bytes, want 8", len(e))
			}
			effTime = binary.BigEndian.Uint64(e)
			return nil
		}); err != nil {
			return err
		}
		pos := it.Position()
		if len(pos) < minFeedPosition {
			return fmt.Errorf("time index position of %d bytes", len(pos))
		}
		last, lastTime = pos, effTime
		scanned++
		match, err := feedMatch(it, assets, types)
		if err != nil {
			return err
		}
		if match {
			wt, err := decodeIter(it)
			if err != nil {
				return fmt.Errorf("failed to decode wallet transaction: %w", err)
			}
			resp.Txs = append(resp.Txs, &FeedTx{WalletTransaction: wt, Time: effTime})
		}
		if len(resp.Txs) == n || scanned == FeedScanLimit {
			resp.More = true
			return ErrEndIteration
		}
		return nil
	}, opts...)
	if err != nil {
		return nil, err
	}
	if last != nil {
		resp.Cursor = encodeFeedCursor(last)
		resp.CursorTime = lastTime
	}
	return resp, nil
}

// feedMatch reports whether the entry's transaction is of one of the assets
// and, when types is not nil, one of the types. Both are read from the row's
// other index entries, without decoding the record.
func feedMatch(it StoreIter, assets map[uint32]bool, types map[TransactionType]bool) (bool, error) {
	// assetTime entry: assetID(4) || effTime(8) || primary key.
	a, err := it.CrossIndex(assetTimeIndexName)
	if err != nil {
		return false, fmt.Errorf("error reading asset entry: %w", err)
	}
	if len(a) < 12 {
		return false, fmt.Errorf("asset entry of %d bytes", len(a))
	}
	if !assets[binary.BigEndian.Uint32(a[:4])] {
		return false, nil
	}
	if types == nil {
		return true, nil
	}
	// txType entry: type(2).
	t, err := it.CrossIndex(txTypeIndexName)
	if err != nil {
		return false, fmt.Errorf("error reading type entry: %w", err)
	}
	if len(t) != 2 {
		return false, fmt.Errorf("type entry of %d bytes", len(t))
	}
	return types[TransactionType(binary.BigEndian.Uint16(t))], nil
}
