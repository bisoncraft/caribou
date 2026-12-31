package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bisoncraft/caribou/wallet/appserver/locales"
)

func TestWriteWorksheetsStopsOnRegistrationError(t *testing.T) {
	realRegister := registerUI
	defer func() { registerUI = realRegister }()
	registerUI = func() error { return errors.New("UI dictionary: decoding de-DE.json: broken") }

	dir := filepath.Join(t.TempDir(), "worksheets")
	err := writeWorksheets(dir)
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("error = %v, wanted the registration error", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worksheets directory exists after a failed registration (stat error %v)", err)
	}
}

// TestWriteWorksheets checks each language's worksheet against its file: the
// UI rows are exactly the English keys the language lacks, none at all for a
// language that lacks none, each with its English text.
func TestWriteWorksheets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "worksheets")
	if err := writeWorksheets(dir); err != nil {
		t.Fatal(err)
	}
	english, err := locales.Entries(locales.English)
	if err != nil {
		t.Fatal(err)
	}
	// rows holds every language's UI rows, for the cases below.
	rows := make(map[string]map[string]*WorksheetEntry)
	for _, lang := range locales.Languages() {
		if lang == locales.English {
			continue
		}
		own, err := locales.Entries(lang)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		// The worksheet is a JSON array, [] for a language that lacks nothing;
		// null fails -format.
		var raw []json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil || raw == nil {
			t.Fatalf("%s: worksheet is not a JSON array (error %v): %.40q", lang, err, b)
		}
		// Every fresh row has a blank translation, so the reader reports
		// exactly one empty translation per row and nothing else.
		entries, problems := readWorksheet(b)
		if len(entries) != len(raw) {
			t.Fatalf("%s: reader returned %d of %d rows", lang, len(entries), len(raw))
		}
		wantProblems := make([]string, 0, len(entries))
		for i, e := range entries {
			if e.Translation != "" {
				t.Fatalf("%s: row %d (%q) has translation %q in a fresh worksheet", lang, i+1, e.ID, e.Translation)
			}
			wantProblems = append(wantProblems, fmt.Sprintf("row %d (id %+q): empty translation", i+1, e.ID))
		}
		if !slices.Equal(problems, wantProblems) {
			t.Fatalf("%s: reader problems %q, wanted only the %d empty translations", lang, problems, len(entries))
		}
		got := make(map[string]*WorksheetEntry)
		for _, e := range entries {
			if e.Context != "js" {
				continue
			}
			if _, dup := got[e.ID]; dup {
				t.Fatalf("%s: %q listed twice", lang, e.ID)
			}
			got[e.ID] = e
		}
		rows[lang] = got
		for k, v := range english {
			_, listed := got[k]
			if lacks := own[k] == ""; listed != lacks {
				t.Fatalf("%s: %q listed %v, wanted %v", lang, k, listed, lacks)
			}
			// The English column is the text: the value, or the key when the
			// value is "" (a sentence key).
			want := v
			if want == "" {
				want = k
			}
			if listed && got[k].English != want {
				t.Fatalf("%s: %q has English %q, wanted %q", lang, k, got[k].English, want)
			}
		}
		if len(got) != len(english)-len(own) {
			t.Fatalf("%s: %d rows, wanted %d English keys less %d translated", lang, len(got), len(english), len(own))
		}
	}

	// The cases take their example keys from the current files, so a
	// translation added later moves the example rather than failing the
	// test; a case no key satisfies is skipped.
	keys := slices.Sorted(maps.Keys(english))
	find := func(want func(lang, key string) bool) (string, string) {
		for _, lang := range locales.Languages() {
			for _, k := range keys {
				if lang != locales.English && want(lang, k) {
					return lang, k
				}
			}
		}
		return "", ""
	}
	listed := func(lang, k string) bool { return rows[lang][k] != nil }
	t.Run("untranslated sentence key", func(t *testing.T) {
		lang, k := find(func(lang, k string) bool { return english[k] == "" && listed(lang, k) })
		if lang == "" {
			t.Skip("every language translates every sentence key")
		}
		if got := rows[lang][k].English; got != k {
			t.Fatalf("%s: %q has English %q, wanted the key", lang, k, got)
		}
	})
	t.Run("untranslated short key", func(t *testing.T) {
		lang, k := find(func(lang, k string) bool { return english[k] != "" && listed(lang, k) })
		if lang == "" {
			t.Skip("every language translates every short key")
		}
		if got := rows[lang][k].English; got != english[k] || got == k {
			t.Fatalf("%s: %q has English %q, wanted its text %q", lang, k, got, english[k])
		}
	})
	t.Run("translated key", func(t *testing.T) {
		lang, k := find(func(lang, k string) bool { return !listed(lang, k) })
		if lang == "" {
			t.Skip("no language translates any key")
		}
		own, err := locales.Entries(lang)
		if err != nil {
			t.Fatal(err)
		}
		if own[k] == "" {
			t.Fatalf("%s: %q is not on the worksheet but has no translation", lang, k)
		}
	})
}

// writeReport writes a worksheet named for pt-BR and returns its path.
func writeReport(t *testing.T, rows string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pt-BR.json")
	if err := os.WriteFile(p, []byte(rows), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFormatReportRejectsBadRows(t *testing.T) {
	rows := `[
		"Send",
		{"id": "", "context": "js", "english": "A", "translation": "A"},
		{"id": "Dup", "context": "js", "english": "Dup", "translation": "D1"},
		{"id": "Dup", "context": "js", "english": "Dup", "translation": "D2"},
		{"id": "NoContext", "english": "x", "translation": "y"},
		{"id": "Odd", "context": "core", "english": "x", "translation": "y"},
		{"id": "Blank", "context": "js", "english": "Blank", "translation": ""},
		{"id": 7, "context": "js", "english": "x", "translation": "y"},
		{"id": "NoEnglish", "context": "js", "translation": "y"}
	]`
	var out bytes.Buffer
	err := formatReport(writeReport(t, rows), &out)
	if err == nil {
		t.Fatal("no error for a worksheet with bad rows")
	}
	for _, want := range []string{
		"row 1: not an object",
		"row 2: empty id",
		`row 4 (id "Dup"): duplicate id in its context`,
		`row 5 (id "NoContext"): missing context`,
		`row 6 (id "Odd"): unknown context "core"`,
		`row 7 (id "Blank"): empty translation`,
		"row 8: json: cannot unmarshal number",
		`row 9 (id "NoEnglish"): empty english`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not list %q:\n%v", want, err)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("printed output for a rejected worksheet:\n%s", out.String())
	}

	for _, notArray := range []string{`{"id": "Send"}`, `null`, ` null `} {
		if err := formatReport(writeReport(t, notArray), &out); err == nil || !strings.Contains(err.Error(), "not a JSON array") {
			t.Fatalf("%s: error = %v, wanted a rejected non-array worksheet", notArray, err)
		}
	}
	if err := formatReport(writeReport(t, `[]`), &out); err != nil {
		t.Fatalf("empty worksheet: %v", err)
	}
}

// TestReadWorksheetIDsByContext checks that an id must be unique within its
// context only: the UI and notification dictionaries are separate.
func TestReadWorksheetIDsByContext(t *testing.T) {
	_, problems := readWorksheet([]byte(`[
		{"id": "A subject", "context": "js", "english": "A subject", "translation": "x"},
		{"id": "A subject", "context": "notifications", "translation": "y"}
	]`))
	if len(problems) != 0 {
		t.Fatalf("the same id in two contexts was rejected: %v", problems)
	}
	_, problems = readWorksheet([]byte(`[
		{"id": "A subject", "context": "notifications", "translation": "x"},
		{"id": "A subject", "context": "notifications", "translation": "y"}
	]`))
	if len(problems) != 1 || !strings.Contains(problems[0], `row 2 (id "A subject"): duplicate id in its context`) {
		t.Fatalf("problems = %v, want the repeated notification id", problems)
	}
}

// TestReadWorksheetEncoding checks that text encoding/json would replace with
// U+FFFD is rejected rather than printed.
func TestReadWorksheetEncoding(t *testing.T) {
	bad := map[string]string{
		"invalid UTF-8":     "[{\"id\": \"Send\", \"context\": \"js\", \"translation\": \"Envi\xe1r\"}]",
		"lone surrogate id": `[{"id": "\udc00", "context": "js", "english": "\udc00", "translation": "x"}]`,
		"lone surrogate":    `[{"id": "Send", "context": "js", "english": "Send", "translation": "Enviar \ud800"}]`,
		"literal U+FFFD":    `[{"id": "Send", "context": "js", "english": "Send", "translation": "Enviar \ufffd"}]`,
	}
	for name, rows := range bad {
		var out bytes.Buffer
		err := formatReport(writeReport(t, rows), &out)
		if err == nil || !(strings.Contains(err.Error(), "U+FFFD") || strings.Contains(err.Error(), "not valid UTF-8")) {
			t.Errorf("%s: error = %v, want the encoding named", name, err)
		}
		if out.Len() != 0 {
			t.Errorf("%s: printed output for a rejected worksheet:\n%s", name, out.String())
		}
	}
	entries, problems := readWorksheet([]byte(`[{"id": "Smile", "context": "js", "english": "Smile", "translation": "\ud83d\ude00"}]`))
	if len(problems) != 0 || entries[0].Translation != "\U0001F600" {
		t.Fatalf("valid surrogate pair: %v, %v", entries, problems)
	}
}

func TestFormatReportPrintsJSONMembers(t *testing.T) {
	want := map[string]string{
		`Say "hi"`:         `Diga "oi"`,
		`back\slash`:       `barra\invertida`,
		"<b>bold</b> & co": "<b>negrito</b> & cia",
		"Network":          "Rede\tdupla\nlinha ünï",
	}
	var rows []WorksheetEntry
	for k, v := range want {
		rows = append(rows, WorksheetEntry{ID: k, Context: "js", English: k, Translation: v})
	}
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := formatReport(writeReport(t, string(b)), &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "wallet/appserver/locales/pt-BR.json") {
		t.Fatalf("heading does not name the language file:\n%s", text)
	}
	if strings.Contains(text, `\u003c`) || strings.Contains(text, `\u0026`) {
		t.Fatalf("HTML characters escaped:\n%s", text)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(jsBlockObject(t, text)), &got); err != nil {
		t.Fatalf("printed block in braces is not JSON: %v\n%s", err, text)
	}
	if len(got) != len(want) {
		t.Fatalf("printed %d members, want %d:\n%s", len(got), len(want), text)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%q printed as %q, want %q", k, got[k], v)
		}
	}
}

// jsBlockObject returns the printed UI block wrapped in braces, as it would be
// pasted into an empty dictionary file.
func jsBlockObject(t *testing.T, text string) string {
	t.Helper()
	return blockObject(t, text, "/pt-BR.json\n------------\n")
}

// blockObject returns the block printed under the heading that ends with
// marker, up to the next heading, wrapped in braces.
func blockObject(t *testing.T, text, marker string) string {
	t.Helper()
	_, block, ok := strings.Cut(text, marker)
	if !ok {
		t.Fatalf("no block under %q in:\n%s", marker, text)
	}
	block, _, _ = strings.Cut(block, "\n\n")
	if block != "" && !strings.HasSuffix(block, "\n") {
		block += "\n"
	}
	return "{\n" + block + "}"
}

// TestFormatReportPrintsSources checks that the short-key rows, and only
// those, are printed again with their English text for the source file.
func TestFormatReportPrintsSources(t *testing.T) {
	rows := `[{"id": "Send", "context": "js", "english": "Send", "translation": "Enviar"},
		{"id": "swap_refunded", "context": "js", "english": "Refunded to <b>{{ address }}</b>", "translation": "Reembolsado para <b>{{ address }}</b>"},
		{"id": "fee_note", "context": "js", "english": "Paid \"once\"", "translation": "Pago \"uma vez\""}]`
	var out bytes.Buffer
	if err := formatReport(writeReport(t, rows), &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	var got map[string]string
	obj := blockObject(t, text, "/pt-BR.source.json\n------------\n")
	if err := json.Unmarshal([]byte(obj), &got); err != nil {
		t.Fatalf("source block in braces is not JSON: %v\n%s", err, text)
	}
	want := map[string]string{"swap_refunded": "Refunded to <b>{{ address }}</b>", "fee_note": `Paid "once"`}
	if !maps.Equal(got, want) {
		t.Fatalf("source block = %v, want %v", got, want)
	}
	if strings.Contains(obj, `\u003c`) {
		t.Fatalf("HTML characters escaped:\n%s", obj)
	}
	var ui map[string]string
	if err := json.Unmarshal([]byte(jsBlockObject(t, text)), &ui); err != nil || len(ui) != 3 {
		t.Fatalf("UI block = %v, %v, want three members\n%s", ui, err, text)
	}

	out.Reset()
	if err := formatReport(writeReport(t, `[{"id": "Send", "context": "js", "english": "Send", "translation": "Enviar"}]`), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "source.json") {
		t.Fatalf("source block printed with no short-key row:\n%s", out.String())
	}
}

// TestFormatReportMemberSeparators checks that the block is a JSON object
// once wrapped in braces, with no comma after the last member, for zero, one
// and two rows.
func TestFormatReportMemberSeparators(t *testing.T) {
	for _, tc := range []struct {
		rows string
		want string
	}{
		{`[]`, "{\n}"},
		{`[{"id": "Send", "context": "js", "english": "Send", "translation": "Enviar"}]`, "{\n  \"Send\": \"Enviar\"\n}"},
		{`[{"id": "Send", "context": "js", "english": "Send", "translation": "Enviar"},
		   {"id": "Swap", "context": "js", "english": "Swap", "translation": "Troca"}]`, "{\n  \"Send\": \"Enviar\",\n  \"Swap\": \"Troca\"\n}"},
	} {
		var out bytes.Buffer
		if err := formatReport(writeReport(t, tc.rows), &out); err != nil {
			t.Fatal(err)
		}
		obj := jsBlockObject(t, out.String())
		if obj != tc.want {
			t.Fatalf("block = %q, want %q", obj, tc.want)
		}
		if !json.Valid([]byte(obj)) {
			t.Fatalf("block in braces is not JSON: %q", obj)
		}
	}
}
