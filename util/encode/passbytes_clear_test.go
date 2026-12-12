// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package encode

import (
	"encoding/json"
	"testing"
)

// TestPassBytesDeferredClear checks that a Clear deferred before a password is
// decoded into a form zeroes the decoded password, the pattern the API
// handlers use.
func TestPassBytesDeferredClear(t *testing.T) {
	form := new(struct {
		Pass PassBytes `json:"pass"`
	})
	var decoded []byte
	func() {
		defer form.Pass.Clear()
		if err := json.Unmarshal([]byte(`{"pass":"hunter22"}`), form); err != nil {
			t.Fatal(err)
		}
		decoded = form.Pass
		if string(decoded) != "hunter22" {
			t.Fatalf("decoded %q", decoded)
		}
	}()
	for i, b := range decoded {
		if b != 0 {
			t.Fatalf("byte %d of the password is %q after Clear", i, b)
		}
	}

	var nilPB *PassBytes
	nilPB.Clear() // must not panic
}
