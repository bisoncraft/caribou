// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package appserver

import (
	"fmt"

	"github.com/bisoncraft/caribou/wallet/appserver/locales"
	"github.com/bisoncraft/caribou/wallet/intl"
)

// dictionary answers /api/locale. Tests replace it to exercise the handler's
// failure path.
var dictionary = locales.Dictionary

// RegisterTranslations registers the UI dictionary's entries with the intl
// package for translator worksheet preparation. Each language registers the
// entries its file holds, not the merged dictionary, so a missing translation
// shows as missing. An English entry's text is its value, or its key when the
// value is empty; a non-English entry with an empty value is skipped.
func RegisterTranslations() error {
	const callerID = "js"

	for _, lang := range locales.Languages() {
		entries, err := locales.Entries(lang)
		if err != nil {
			return fmt.Errorf("UI dictionary: %w", err)
		}
		r := intl.NewRegistrar(callerID, lang, len(entries))
		for k, v := range entries {
			if v == "" {
				if lang != locales.English {
					continue
				}
				v = k
			}
			r.Register(k, &intl.Translation{T: v})
		}
	}
	return nil
}
