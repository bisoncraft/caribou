//go:build !live

package appserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// postLocale sends lang to s.apiLocale and returns the raw answer.
func postLocale(t *testing.T, s *AppServer, lang string) []byte {
	t.Helper()
	body, _ := json.Marshal(lang)
	req, err := http.NewRequest("POST", "/api/locale", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("error creating request: %v", err)
	}
	w := new(TWriter)
	s.apiLocale(w, req)
	return w.b
}

// TestAPILocale pins the /api/locale answer the UI's loader accepts: a flat
// object of strings holding every English key, with the language's own text
// where it has some, and the standard error body for an unknown language.
func TestAPILocale(t *testing.T) {
	s, _, shutdown := newTServer(t, false)
	defer shutdown()
	english := localesMap["en-US"]

	t.Run("English", func(t *testing.T) {
		var dict map[string]string
		if err := json.Unmarshal(postLocale(t, s, "en-US"), &dict); err != nil {
			t.Fatalf("answer is not a flat object of strings: %v", err)
		}
		if len(dict) != len(english) {
			t.Fatalf("answer has %d entries, wanted %d", len(dict), len(english))
		}
		for k, tr := range english {
			if dict[k] != tr.T {
				t.Fatalf("%q = %q, wanted %q", k, dict[k], tr.T)
			}
		}
	})

	t.Run("sparse language", func(t *testing.T) {
		ptBR := localesMap["pt-BR"]
		if len(ptBR) >= len(english) {
			t.Fatalf("pt-BR has %d entries, no longer a sparse language", len(ptBR))
		}
		var dict map[string]string
		if err := json.Unmarshal(postLocale(t, s, "pt-BR"), &dict); err != nil {
			t.Fatalf("answer is not a flat object of strings: %v", err)
		}
		if len(dict) != len(english) {
			t.Fatalf("answer has %d entries, wanted every English key (%d)", len(dict), len(english))
		}
		for k, tr := range english {
			want := tr.T
			if own, ok := ptBR[k]; ok {
				want = own.T
			}
			if dict[k] != want {
				t.Fatalf("%q = %q, wanted %q", k, dict[k], want)
			}
		}
		if dict["Swap"] != "Troca" {
			t.Fatalf(`"Swap" = %q, wanted the pt-BR text`, dict["Swap"])
		}
	})

	t.Run("unknown language", func(t *testing.T) {
		var resp standardResponse
		if err := json.Unmarshal(postLocale(t, s, "xx"), &resp); err != nil {
			t.Fatalf("error decoding answer: %v", err)
		}
		if resp.OK || !strings.Contains(resp.Msg, `no locale for language "xx"`) {
			t.Fatalf("answer = %+v, wanted the unknown-language error", resp)
		}
	})
}
