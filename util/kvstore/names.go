// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package kvstore

import (
	"fmt"
	"strings"
)

// IndexNameSeparator joins a table name and an index name into the name an
// index is registered under (util/lexi stores an index's key prefix under it).
// The joined name must split back into exactly one table and one index, so the
// separator is reserved: it may not appear in a table or index name, and a
// table and index name may not form it again where they meet. Both engines
// apply the same rule, so a name accepted on one is accepted on the other.
const IndexNameSeparator = "__idx__"

// CheckTableName reports whether name may be used as a table name.
func CheckTableName(name string) error {
	if name == "" {
		return fmt.Errorf("empty table name")
	}
	if strings.Contains(name, IndexNameSeparator) {
		return fmt.Errorf("table name %q contains the reserved separator %q", name, IndexNameSeparator)
	}
	return nil
}

// IndexRegistryName returns the name an index named index on table table is
// registered under, or an error when that name would not split back into the
// same table and index. Index "idx__y" on table "x" and index "y" on table
// "x__idx" would both join to "x__idx__idx__y", which is why the separator
// must occur exactly once, counting occurrences that overlap.
func IndexRegistryName(table, index string) (string, error) {
	if index == "" {
		return "", fmt.Errorf("empty index name")
	}
	if err := CheckTableName(table); err != nil {
		return "", err
	}
	joined := table + IndexNameSeparator + index
	if n := countOverlapping(joined, IndexNameSeparator); n != 1 {
		return "", fmt.Errorf("index name %q on table %q forms the reserved separator %q more than once", index, table, IndexNameSeparator)
	}
	return joined, nil
}

// countOverlapping counts the occurrences of sub in s, including ones that
// overlap.
func countOverlapping(s, sub string) (n int) {
	for i := 0; ; {
		j := strings.Index(s[i:], sub)
		if j < 0 {
			return n
		}
		n++
		i += j + 1
	}
}
