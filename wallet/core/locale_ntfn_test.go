// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"maps"
	"slices"
	"testing"

	uilocales "github.com/bisoncraft/caribou/wallet/appserver/locales"
)

// TestLocalesMatchUI requires the notification languages to be the languages
// the UI has a dictionary for. The UI starts only in a language it has a
// dictionary for, and the language it is given comes from core, so a language
// core accepts and the UI lacks would end startup on the failure screen.
func TestLocalesMatchUI(t *testing.T) {
	got := slices.Sorted(maps.Keys(locales))
	want := uilocales.Languages()
	if !slices.Equal(got, want) {
		t.Fatalf("core notification languages %v, UI dictionary languages %v", got, want)
	}
}
