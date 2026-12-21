//go:build !live

package appserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bisoncraft/caribou/wallet/appserver/locales"
)

// postLocale sends lang to s.apiLocale and returns the recorded answer.
func postLocale(t *testing.T, s *AppServer, lang string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(lang)
	req, err := http.NewRequest("POST", "/api/locale", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("error creating request: %v", err)
	}
	rec := httptest.NewRecorder()
	s.apiLocale(rec, req)
	return rec
}

// decodeDictionary decodes an /api/locale answer, requiring a flat object of
// strings: a null value fails rather than reading as "".
func decodeDictionary(t *testing.T, b []byte) map[string]string {
	t.Helper()
	var raw map[string]*string
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("answer is not a flat object of strings: %v", err)
	}
	dict := make(map[string]string, len(raw))
	for k, v := range raw {
		if v == nil {
			t.Fatalf("answer has null for %q", k)
		}
		dict[k] = *v
	}
	return dict
}

// TestAPILocale pins the /api/locale answer the UI's loader accepts: a flat
// object of strings holding every English key, with the language's own text
// where it has some, and the standard error body for an unknown language.
func TestAPILocale(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()
	english, err := locales.Entries(locales.English)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("English", func(t *testing.T) {
		rec := postLocale(t, s, "en-US")
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("status %d, content type %q", rec.Code, rec.Header().Get("Content-Type"))
		}
		dict := decodeDictionary(t, rec.Body.Bytes())
		if len(dict) != len(english) {
			t.Fatalf("answer has %d entries, wanted %d", len(dict), len(english))
		}
		for k, v := range english {
			got, ok := dict[k]
			if !ok || got != v {
				t.Fatalf("%q = %q (present %v), wanted %q", k, got, ok, v)
			}
		}
		// A sentence key is served with "", which the client reads as "the
		// text is the key"; a short key with its text.
		if got, ok := dict["Send"]; !ok || got != "" {
			t.Fatalf(`"Send" = %q (present %v), wanted ""`, got, ok)
		}
		if got := dict["language_desc"]; got == "" {
			t.Fatal(`"language_desc" has no text`)
		}
	})

	// Every other language is served as English overlaid with the language's
	// own entries, whichever keys it has translated so far. TestMerge in the
	// locales package covers the overlay itself on synthetic files: an
	// untranslated sentence key served as "", an untranslated short key as
	// its English text, a translated key as its translation.
	for _, lang := range locales.Languages() {
		if lang == locales.English {
			continue
		}
		t.Run(lang, func(t *testing.T) {
			own, err := locales.Entries(lang)
			if err != nil {
				t.Fatal(err)
			}
			rec := postLocale(t, s, lang)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			dict := decodeDictionary(t, rec.Body.Bytes())
			if len(dict) != len(english) {
				t.Fatalf("answer has %d entries, wanted every English key (%d)", len(dict), len(english))
			}
			for k, v := range english {
				want := v
				if text := own[k]; text != "" {
					want = text
				}
				if got, ok := dict[k]; !ok || got != want {
					t.Fatalf("%q = %q (present %v), wanted %q", k, got, ok, want)
				}
			}
		})
	}

	t.Run("unknown language", func(t *testing.T) {
		var resp standardResponse
		if err := json.Unmarshal(postLocale(t, s, "xx").Body.Bytes(), &resp); err != nil {
			t.Fatalf("error decoding answer: %v", err)
		}
		if resp.OK || resp.Msg != `no locale for language "xx"` {
			t.Fatalf("answer = %+v, wanted the unknown-language error", resp)
		}
	})

	t.Run("internal failure", func(t *testing.T) {
		realDictionary := dictionary
		defer func() { dictionary = realDictionary }()
		dictionary = func(string) ([]byte, error) { return nil, errors.New("decoding en-US.json: broken") }
		rec := postLocale(t, s, "en-US")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status %d, wanted %d", rec.Code, http.StatusInternalServerError)
		}
		var resp standardResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("error decoding answer: %v", err)
		}
		if resp.OK || strings.Contains(resp.Msg, "no locale") {
			t.Fatalf("answer = %+v, reported as an unknown language", resp)
		}
	})

	t.Run("language list", func(t *testing.T) {
		if !slices.Equal(s.langs, locales.Languages()) {
			t.Fatalf("AppServer.langs = %v, wanted %v", s.langs, locales.Languages())
		}
	})
}
