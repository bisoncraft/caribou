// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package intents

import (
	"errors"
	"fmt"
	"testing"
)

func TestQuoteMinimum(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		min  string
		ok   bool
	}{
		{"minimum", &apiError{Message: "Amount is too low for bridge, try at least 1264000", StatusCode: 400}, "1264000", true},
		{"wrapped", fmt.Errorf("quote: %w", &apiError{Message: "Amount is too low for bridge, try at least 7", StatusCode: 400}), "7", true},
		{"full stop", &apiError{Message: "Amount is too low for bridge, try at least 1264000.", StatusCode: 400}, "1264000", true},
		{"then words", &apiError{Message: "Amount is too low for bridge, try at least 1264000 units", StatusCode: 400}, "1264000", true},
		{"grouped", &apiError{Message: "Amount is too low for bridge, try at least 1,264,000", StatusCode: 400}, "", false},
		{"fraction", &apiError{Message: "Amount is too low for bridge, try at least 1.25", StatusCode: 400}, "", false},
		{"exponent", &apiError{Message: "Amount is too low for bridge, try at least 1e6", StatusCode: 400}, "", false},
		{"underscore", &apiError{Message: "Amount is too low for bridge, try at least 1_000", StatusCode: 400}, "", false},
		{"letters", &apiError{Message: "Amount is too low for bridge, try at least 1000abc", StatusCode: 400}, "", false},
		{"full stop then letter", &apiError{Message: "Amount is too low for bridge, try at least 1000.x", StatusCode: 400}, "", false},
		{"bracket", &apiError{Message: "Amount is too low for bridge (try at least 1264000)", StatusCode: 400}, "1264000", true},
		{"comma, more", &apiError{Message: "Amount is too low for bridge, try at least 1264000, or more", StatusCode: 400}, "1264000", true},
		{"fraction, full stop", &apiError{Message: "Amount is too low for bridge, try at least 1.25.", StatusCode: 400}, "", false},
		{"no figure", &apiError{Message: "Amount is too low for bridge", StatusCode: 400}, "", false},
		{"other refusal", &apiError{Message: "Failed to get quote", StatusCode: 400}, "", false},
		{"not the service", errors.New("Amount is too low for bridge, try at least 5"), "", false},
	} {
		min, ok := QuoteMinimum(tt.err)
		if min != tt.min || ok != tt.ok {
			t.Errorf("%s: %q, %t", tt.name, min, ok)
		}
	}
}
