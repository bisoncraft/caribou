// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package engine

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bisoncraft/caribou/util/kvstore"
)

// visit is one entry an iteration visited: its primary key and position.
type visit struct {
	k   string
	pos []byte
}

func visits(t *testing.T, iterate func(func(kvstore.StoreIter) error) error) []visit {
	t.Helper()
	var got []visit
	if err := iterate(func(it kvstore.StoreIter) error {
		k, err := it.K()
		if err != nil {
			return err
		}
		got = append(got, visit{string(k), it.Position()})
		return nil
	}); err != nil {
		t.Fatalf("Iterate: %v", err)
	}
	return got
}

func keysOfVisits(vs []visit) []string {
	ks := make([]string, len(vs))
	for i, v := range vs {
		ks[i] = v.k
	}
	return ks
}

// afterFixture is a table whose index entry is the value's first byte (a
// group) and whose keys extend one another within a group, so entries tie on
// the index value and, on engines whose suffix is the primary key, positions
// extend one another as well.
func afterFixture(t *testing.T) (kvstore.StoreTable, kvstore.StoreIndex) {
	t.Helper()
	tbl, err := newTestStore(t).Table("t")
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	idx, err := tbl.AddIndex("byGroup", func(_, v kvstore.KV) ([]byte, error) {
		return v.([]byte)[:1], nil
	})
	if err != nil {
		t.Fatalf("AddIndex: %v", err)
	}
	for _, row := range []struct{ k, v string }{
		{"a", "\x01"}, {"ab", "\x01"}, {"abc", "\x01"}, {"b", "\x01"},
		{"c", "\x02"}, {"ca", "\x02"}, {"d", "\x02"},
		{"e", "\x03"}, {"ea", "\x03"},
	} {
		mustSet(t, tbl, row.k, row.v)
	}
	return tbl, idx
}

// TestPositionContract pins StoreIter.Position: for an index it equals what
// Seeker returns for the row, for a table it is the primary key, and it is a
// copy that outlives the callback.
func TestPositionContract(t *testing.T) {
	tbl, idx := afterFixture(t)
	for _, dir := range []kvstore.IterationOption{kvstore.WithForward(), kvstore.WithReverse()} {
		vs := visits(t, func(f func(kvstore.StoreIter) error) error { return idx.Iterate(nil, f, dir) })
		if len(vs) != 9 {
			t.Fatalf("index visited %d rows, want 9", len(vs))
		}
		for _, v := range vs {
			seek, err := idx.Seeker([]byte(v.k))
			if err != nil {
				t.Fatalf("Seeker(%q): %v", v.k, err)
			}
			if !bytes.Equal(v.pos, seek) {
				t.Fatalf("index Position for %q = %x, Seeker = %x", v.k, v.pos, seek)
			}
		}
		vs = visits(t, func(f func(kvstore.StoreIter) error) error { return tbl.Iterate(nil, f, dir) })
		for _, v := range vs {
			if string(v.pos) != v.k {
				t.Fatalf("table Position = %q, want the primary key %q", v.pos, v.k)
			}
		}
	}
}

// TestAfterContract pins WithAfter: iteration starts strictly after the given
// position, in both directions, for every row as the cursor, for an index and
// a table, with and without a prefix scope. Entries whose positions extend the
// cursor's are visited going forward and never in reverse.
func TestAfterContract(t *testing.T) {
	tbl, idx := afterFixture(t)
	for _, src := range []struct {
		name    string
		iterate func(prefix []byte, f func(kvstore.StoreIter) error, opts ...kvstore.IterationOption) error
		prefix  []byte
	}{
		{"index", func(p []byte, f func(kvstore.StoreIter) error, o ...kvstore.IterationOption) error {
			return idx.Iterate(p, f, o...)
		}, nil},
		{"index in group 2", func(p []byte, f func(kvstore.StoreIter) error, o ...kvstore.IterationOption) error {
			return idx.Iterate(p, f, o...)
		}, []byte{2}},
		{"table", func(p []byte, f func(kvstore.StoreIter) error, o ...kvstore.IterationOption) error {
			return tbl.Iterate(p, f, o...)
		}, nil},
		{"table under a", func(p []byte, f func(kvstore.StoreIter) error, o ...kvstore.IterationOption) error {
			return tbl.Iterate(p, f, o...)
		}, []byte("a")},
	} {
		t.Run(src.name, func(t *testing.T) {
			run := func(opts ...kvstore.IterationOption) []visit {
				return visits(t, func(f func(kvstore.StoreIter) error) error { return src.iterate(src.prefix, f, opts...) })
			}
			fwd := run(kvstore.WithForward())
			rev := run(kvstore.WithReverse())
			if len(fwd) == 0 {
				t.Fatal("no rows in scope")
			}
			backwards := func(vs []visit) []string {
				ks := keysOfVisits(vs)
				slices.Reverse(ks)
				return ks
			}
			if got := keysOfVisits(rev); !eq(got, backwards(fwd)...) {
				t.Fatalf("reverse = %v, want forward backwards %v", got, backwards(fwd))
			}
			// Every position in scope, from both directions, leaves exactly the
			// rows past it.
			for i, v := range fwd {
				if got := keysOfVisits(run(kvstore.WithForward(), kvstore.WithAfter(v.pos))); !eq(got, keysOfVisits(fwd[i+1:])...) {
					t.Fatalf("forward after %q = %v, want %v", v.k, got, keysOfVisits(fwd[i+1:]))
				}
				if got := keysOfVisits(run(kvstore.WithReverse(), kvstore.WithAfter(v.pos))); !eq(got, backwards(fwd[:i])...) {
					t.Fatalf("reverse after %q = %v, want %v", v.k, got, backwards(fwd[:i]))
				}
			}
		})
	}

	// A position below every scoped entry, with group 1's entries between it
	// and the scope, and one above them all, with group 3's entries between.
	idxAll := func(opts ...kvstore.IterationOption) []string {
		return keysOfVisits(visits(t, func(f func(kvstore.StoreIter) error) error { return idx.Iterate([]byte{2}, f, opts...) }))
	}
	below, above := []byte{1}, []byte{4}
	if got := idxAll(kvstore.WithForward(), kvstore.WithAfter(below)); !eq(got, idxAll(kvstore.WithForward())...) {
		t.Fatalf("forward after a position below the scope = %v, want the whole scope", got)
	}
	if got := idxAll(kvstore.WithReverse(), kvstore.WithAfter(below)); len(got) != 0 {
		t.Fatalf("reverse after a position below the scope = %v, want nothing", got)
	}
	if got := idxAll(kvstore.WithReverse(), kvstore.WithAfter(above)); !eq(got, idxAll(kvstore.WithReverse())...) {
		t.Fatalf("reverse after a position above the scope = %v, want the whole scope", got)
	}
	if got := idxAll(kvstore.WithForward(), kvstore.WithAfter(above)); len(got) != 0 {
		t.Fatalf("forward after a position above the scope = %v, want nothing", got)
	}
}

// TestAfterRemovedAndTruncated resumes after the position of a removed row,
// which still works, and after a truncated position, which is an exact key and
// not a prefix: a reverse iteration does not visit the entries that extend it.
func TestAfterRemovedAndTruncated(t *testing.T) {
	tbl, idx := afterFixture(t)
	seek, err := idx.Seeker([]byte("ab"))
	if err != nil {
		t.Fatalf("Seeker: %v", err)
	}
	if err := tbl.Delete([]byte("ab")); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	keys := func(opts ...kvstore.IterationOption) []string {
		return keysOfVisits(visits(t, func(f func(kvstore.StoreIter) error) error { return idx.Iterate(nil, f, opts...) }))
	}
	rev := keys(kvstore.WithReverse())
	fwd := keys(kvstore.WithForward())
	ia := slices.Index(fwd, "a")
	// "ab" sat right after "a" in index order on both engines (same group,
	// later key or later KeyID).
	if got := keys(kvstore.WithForward(), kvstore.WithAfter(seek)); !eq(got, fwd[ia+1:]...) {
		t.Fatalf("forward after removed ab = %v, want %v", got, fwd[ia+1:])
	}
	ra := slices.Index(rev, "a")
	if got := keys(kvstore.WithReverse(), kvstore.WithAfter(seek)); !eq(got, rev[ra:]...) {
		t.Fatalf("reverse after removed ab = %v, want %v", got, rev[ra:])
	}

	// One byte short of "c"'s position: every entry from "c" on in group 2
	// extends it on bbolt, or follows it on Badger. Reverse visits only what
	// is below it.
	cPos, err := idx.Seeker([]byte("c"))
	if err != nil {
		t.Fatalf("Seeker: %v", err)
	}
	short := cPos[:len(cPos)-1]
	for _, k := range keys(kvstore.WithReverse(), kvstore.WithAfter(short)) {
		if p, _ := idx.Seeker([]byte(k)); bytes.Compare(p, short) >= 0 {
			t.Fatalf("reverse after a truncated position visited %q at %x, not below %x", k, p, short)
		}
	}
	for _, k := range keys(kvstore.WithForward(), kvstore.WithAfter(short)) {
		if p, _ := idx.Seeker([]byte(k)); bytes.Compare(p, short) <= 0 {
			t.Fatalf("forward after a truncated position visited %q at %x, not above %x", k, p, short)
		}
	}
}

// TestAfterManyExtensions puts thousands of entries whose positions extend the
// cursor's above it, and checks that a reverse iteration after the cursor
// visits none of them: its first visit is the row below the cursor.
func TestAfterManyExtensions(t *testing.T) {
	tbl, err := newTestStore(t).Table("t")
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	idx, err := tbl.AddIndex("byGroup", func(_, v kvstore.KV) ([]byte, error) {
		return v.([]byte)[:1], nil
	})
	if err != nil {
		t.Fatalf("AddIndex: %v", err)
	}
	const n = 3000
	entries := []kvstore.BatchEntry{{K: []byte("0"), V: []byte{1}}, {K: []byte("a"), V: []byte{1}}}
	for i := 0; i < n; i++ {
		entries = append(entries, kvstore.BatchEntry{K: []byte(fmt.Sprintf("a%04d", i)), V: []byte{1}})
	}
	if err := tbl.SetBatch(entries); err != nil {
		t.Fatalf("SetBatch: %v", err)
	}
	cursor, err := idx.Seeker([]byte("a"))
	if err != nil {
		t.Fatalf("Seeker: %v", err)
	}
	var visited []string
	if err := idx.Iterate(nil, func(it kvstore.StoreIter) error {
		k, _ := it.K()
		visited = append(visited, string(k))
		return nil
	}, kvstore.WithReverse(), kvstore.WithAfter(cursor)); err != nil {
		t.Fatalf("Iterate: %v", err)
	}
	// On Badger the rows stored after "a" in the batch have higher KeyIDs and
	// sort above it; on bbolt their keys extend "a" and sort above it. Either
	// way only "0" is below.
	if !eq(visited, "0") {
		t.Fatalf("reverse after a visited %d rows (first %q), want [0]", len(visited), strings.Join(visited[:min(len(visited), 3)], ","))
	}
}
