package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

func TestWriteWorksheets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "worksheets")
	if err := writeWorksheets(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "pt-BR.json"))
	if err != nil {
		t.Fatal(err)
	}
	entries, problems := readWorksheet(b)
	if len(problems) == 0 {
		t.Fatal("a fresh worksheet has empty translations, which -format must reject")
	}
	var swap, send bool
	for _, e := range entries {
		if e.Context != "js" {
			continue
		}
		switch e.ID {
		case "Swap":
			swap = true // pt-BR has it
		case "Send":
			send = e.English == "Send"
		}
	}
	if swap || !send {
		t.Fatalf("pt-BR worksheet: Swap listed %v, Send listed with its English text %v", swap, send)
	}
	// The English column is the text: the value, or the key when the value is
	// "" (a sentence key).
	english, err := locales.Entries(locales.English)
	if err != nil {
		t.Fatal(err)
	}
	if english["Send"] != "" {
		t.Fatalf(`en-US "Send" = %q, wanted "" so this test covers a sentence key`, english["Send"])
	}
	var shortKeys int
	for _, e := range entries {
		if e.Context != "js" {
			continue
		}
		want, ok := english[e.ID]
		if !ok {
			t.Fatalf("worksheet row %q is not an English key", e.ID)
		}
		if want == "" {
			want = e.ID
		} else {
			shortKeys++
		}
		if e.English != want {
			t.Fatalf("worksheet row %q has English %q, wanted %q", e.ID, e.English, want)
		}
	}
	if shortKeys == 0 {
		t.Fatal("no worksheet row with English text distinct from its key")
	}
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
		{"id": 7, "context": "js", "english": "x", "translation": "y"}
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
		{"id": "A subject", "context": "js", "translation": "x"},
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
		"lone surrogate id": `[{"id": "\udc00", "context": "js", "translation": "x"}]`,
		"lone surrogate":    `[{"id": "Send", "context": "js", "translation": "Enviar \ud800"}]`,
		"literal U+FFFD":    `[{"id": "Send", "context": "js", "translation": "Enviar \ufffd"}]`,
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
	entries, problems := readWorksheet([]byte(`[{"id": "Smile", "context": "js", "translation": "\ud83d\ude00"}]`))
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
	_, block, ok := strings.Cut(text, "/pt-BR.json\n------------\n")
	if !ok {
		t.Fatalf("no UI block in:\n%s", text)
	}
	return "{\n" + block + "}"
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
		{`[{"id": "Send", "context": "js", "translation": "Enviar"}]`, "{\n  \"Send\": \"Enviar\"\n}"},
		{`[{"id": "Send", "context": "js", "translation": "Enviar"},
		   {"id": "Swap", "context": "js", "translation": "Troca"}]`, "{\n  \"Send\": \"Enviar\",\n  \"Swap\": \"Troca\"\n}"},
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
