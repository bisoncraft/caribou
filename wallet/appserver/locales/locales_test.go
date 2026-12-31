package locales

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/language"
)

var update = flag.Bool("update", false, "rewrite each dictionary file in canonical form after it decodes strictly")

var wantLanguages = []string{"ar", "de-DE", "en-US", "pl-PL", "pt-BR", "zh-CN"}

func TestLanguages(t *testing.T) {
	got := Languages()
	if !slices.Equal(got, wantLanguages) {
		t.Fatalf("Languages() = %v, want %v", got, wantLanguages)
	}
	if !slices.Contains(got, English) {
		t.Fatalf("Languages() lacks %s", English)
	}
	for _, lang := range got {
		if _, err := language.Parse(lang); err != nil {
			t.Fatalf("%q is not a language tag: %v", lang, err)
		}
	}
	got[0] = "xx"
	if Languages()[0] != wantLanguages[0] {
		t.Fatal("Languages() returned its own slice, not a copy")
	}
}

func TestUnknownLanguage(t *testing.T) {
	for _, lang := range []string{"xx", "", "en-us", "en", "en-US.json", "../en-US"} {
		if _, err := Entries(lang); !errors.Is(err, ErrUnknownLanguage) {
			t.Fatalf("Entries(%q) error = %v, want ErrUnknownLanguage", lang, err)
		}
		if _, err := Dictionary(lang); !errors.Is(err, ErrUnknownLanguage) {
			t.Fatalf("Dictionary(%q) error = %v, want ErrUnknownLanguage", lang, err)
		}
	}
}

// TestFiles decodes every embedded dictionary file, and every source file on
// disk, strictly and checks it is in canonical form. With -update it instead
// rewrites each of those files on disk in canonical form; see canonicalize.
func TestFiles(t *testing.T) {
	for _, lang := range wantLanguages {
		names := []string{fileName(lang)}
		if _, err := os.Stat(sourceFileName(lang)); err == nil {
			names = append(names, sourceFileName(lang))
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		for _, name := range names {
			if *update {
				changed, err := canonicalize(name)
				if err != nil {
					t.Fatal(err)
				}
				if changed {
					t.Logf("rewrote %s in canonical form", name)
				}
				continue
			}
			var b []byte
			var err error
			if name == fileName(lang) {
				b, err = files.ReadFile(name)
			} else {
				b, err = os.ReadFile(name)
			}
			if err != nil {
				t.Fatal(err)
			}
			m, err := decode(b)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			canon, err := encode(m)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(b, canon) {
				t.Errorf("%s is not in canonical form; run go test ./wallet/appserver/locales -update", name)
			}
		}
	}
}

// canonicalize rewrites the dictionary file at path in canonical form,
// reporting whether it changed. It reads the file from disk, not the embedded
// copy, which is fixed when the test binary is built and can be older than
// the file. A file that does not decode strictly is left as it is.
func canonicalize(path string) (changed bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	m, err := decode(b)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	canon, err := encode(m)
	if err != nil {
		return false, err
	}
	if bytes.Equal(b, canon) {
		return false, nil
	}
	return true, os.WriteFile(path, canon, 0644)
}

func TestCanonicalize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName("pt-BR"))

	// A file edited after the test binary embedded it is canonicalized from
	// its current contents.
	if err := os.WriteFile(path, []byte(`{"to":"para","Swap":"Troca","new <b>&</b>":"novo"}`), 0644); err != nil {
		t.Fatal(err)
	}
	changed, err := canonicalize(path)
	if err != nil || !changed {
		t.Fatalf("canonicalize = %v, %v", changed, err)
	}
	want := "{\n  \"Swap\": \"Troca\",\n  \"new <b>&</b>\": \"novo\",\n  \"to\": \"para\"\n}\n"
	if b, _ := os.ReadFile(path); string(b) != want {
		t.Fatalf("rewritten file = %q, want %q", b, want)
	}
	if changed, err := canonicalize(path); err != nil || changed {
		t.Fatalf("second canonicalize = %v, %v, want no change", changed, err)
	}

	// A file that does not decode is left byte for byte as it was.
	for _, bad := range []string{
		"{\"Swap\": \"Troca\xff\"}",
		`{"Swap": "\ud800"}`,
		`{"\udc00": "Troca"}`,
		`{"Swap": "Troca", "Swap": "x"}`,
	} {
		if err := os.WriteFile(path, []byte(bad), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := canonicalize(path); err == nil {
			t.Fatalf("canonicalize(%q) succeeded", bad)
		}
		if b, _ := os.ReadFile(path); string(b) != bad {
			t.Fatalf("rejected file changed from %q to %q", bad, b)
		}
	}
}

func TestDecode(t *testing.T) {
	good := map[string]map[string]string{
		`{}`:                      {},
		`{"a": "A", "b": ""}`:     {"a": "A", "b": ""},
		"  {\"<b>\": \"&\"}\n  ":  {"<b>": "&"},
		`{"Receive": "Erhalte "}`: {"Receive": "Erhalte "},
		// A valid surrogate pair is one character.
		`{"a": "\ud83d\ude00"}`: {"a": "\U0001F600"},
		// An escaped backslash before u is text, not an escape.
		`{"a": "\\ud800"}`: {"a": `\ud800`},
	}
	for in, want := range good {
		got, err := decode([]byte(in))
		if err != nil {
			t.Fatalf("decode(%q): %v", in, err)
		}
		if !maps.Equal(got, want) {
			t.Fatalf("decode(%q) = %v, want %v", in, got, want)
		}
	}
	bad := map[string]string{
		"empty file":              ``,
		"whitespace only":         "  \n",
		"duplicate key":           `{"a": "A", "a": "B"}`,
		"null value":              `{"a": null}`,
		"number value":            `{"a": 1}`,
		"boolean value":           `{"a": true}`,
		"nested object":           `{"a": {"b": "c"}}`,
		"nested array":            `{"a": ["b"]}`,
		"trailing data":           `{"a": "A"} x`,
		"two objects":             `{"a": "A"}{"b": "B"}`,
		"array":                   `["a"]`,
		"string":                  `"a"`,
		"null":                    `null`,
		"unterminated":            `{"a": "A"`,
		"trailing comma":          `{"a": "A",}`,
		"invalid UTF-8 value":     "{\"a\": \"\xff\"}",
		"invalid UTF-8 key":       "{\"\xff\": \"a\"}",
		"lone high surrogate":     `{"a": "\ud800"}`,
		"lone low surrogate key":  `{"\udc00": "a"}`,
		"reversed surrogate pair": `{"a": "\ude00\ud83d"}`,
		"literal U+FFFD":          `{"a": "\ufffd"}`,
		"literal U+FFFD raw":      "{\"a\": \"\uFFFD\"}",
		"escaped duplicate":       `{"a": "A", "\u0061": "B"}`,
		"byte order mark":         "\xef\xbb\xbf{}",
	}
	for name, in := range bad {
		if _, err := decode([]byte(in)); err == nil {
			t.Errorf("%s: decode(%q) succeeded", name, in)
		}
	}
	if _, err := decode([]byte(`{"a": "A", "a": "B"}`)); err == nil || !strings.Contains(err.Error(), `duplicate key "a"`) {
		t.Fatalf("duplicate key error = %v, want it named", err)
	}
	if _, err := decode([]byte(`{"\udc00": "a"}`)); err == nil || !strings.Contains(err.Error(), `key "\ufffd"`) || !strings.Contains(err.Error(), "U+FFFD") {
		t.Fatalf("lone surrogate key error = %v, want the key and U+FFFD named", err)
	}
	if _, err := decode([]byte(`{"Swap": "\ud800"}`)); err == nil || !strings.Contains(err.Error(), `key "Swap"`) {
		t.Fatalf("lone surrogate value error = %v, want the key named", err)
	}
	if _, err := decode([]byte("{\"a\": \"\xff\"}")); err == nil || !strings.Contains(err.Error(), "byte 7 is not valid UTF-8") {
		t.Fatalf("invalid UTF-8 error = %v, want its offset", err)
	}
}

// renamed maps an English key to the key that replaced it, for keys the
// other languages translate. The translation moves to the new key with its
// value unchanged.
var renamed = map[string]string{
	"Copied!": "Copied",
}

// baselinePairs are the entries of the languages that still hold only what
// was converted from the Go maps the dictionary files replaced. Apart from
// the renames above, every pair must stay exactly as it is and no other pair
// may appear: a subset check alone would pass if a key were deleted from both
// English and a translation. Adding or changing a translation in one of these
// languages therefore fails TestOtherLanguages until the literal and the pair
// count there are updated with it, as part of that change. A language not
// listed here may lack any entry: the key then shows English, and the
// translations report lists it until it is translated, which the release
// checklist requires before a release.
var baselinePairs = map[string]map[string]string{
	"ar": {
		"Cancel":   "إلغاء",
		"Copied!":  "تم النسخ!",
		"No":       "لا",
		"Password": "كلمة المرور",
		"Receive":  "استلام",
		"Recover":  "استعادة",
		"Security": "الأمان",
		"Send":     "ارسال",
		"Submit":   "تقديم",
		"Swap":     "المقايضة",
		"Unlock":   "الغاء القفل",
		"Yes":      "نعم",
		"price":    "السعر",
		"to":       "إلى",
	},
	"de-DE": {
		"Cancel":   "Abbrechen",
		"Copied!":  "Kopiert!",
		"No":       "Nein",
		"Password": "Passwort",
		"Receive":  "Erhalte ",
		"Recover":  "Wiederherstellen",
		"Security": "Sicherheit",
		"Send":     "Senden",
		"Submit":   "Senden",
		"Swap":     "Swap",
		"Unlock":   "Entsperren",
		"Yes":      "Ja",
		"price":    "Preis",
		"to":       "an",
	},
	"pl-PL": {
		"Cancel":   "Anuluj",
		"Copied!":  "Skopiowano!",
		"No":       "Nie",
		"Password": "Hasło",
		"Receive":  "Otrzymaj",
		"Recover":  "Odtwórz",
		"Security": "Bezpieczeństwo",
		"Send":     "Wyślij",
		"Submit":   "Wyślij",
		"Swap":     "Zamiana",
		"Unlock":   "Odblokuj",
		"Yes":      "Tak",
		"price":    "cena",
		"to":       "do",
	},
	"zh-CN": {
		"Cancel":   "取消",
		"Copied!":  "复制！",
		"No":       "否",
		"Password": "密码",
		"Receive":  "接收",
		"Recover":  "恢复",
		"Security": "安全",
		"Send":     "发送",
		"Submit":   "提交",
		"Swap":     "交换",
		"Unlock":   "解锁",
		"Yes":      "是",
		"price":    "价格",
		"to":       "到",
	},
}

// shortKey matches a short key: lowercase ASCII words joined by
// underscores. Any other key is a sentence key, whose text is the key itself.
var shortKey = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)+$`)

// maxSentenceKey is the most code points a sentence key may have. Longer text
// gets a short key.
const maxSentenceKey = 40

// entryKindErrors reports each English entry that is neither a sentence key
// of at most maxSentenceKey code points with "" as its value, meaning the
// text is the key, nor a short key with its text as the value. It also
// counts the two kinds.
func entryKindErrors(english map[string]string) (errs []string, sentences, shorts int) {
	for _, k := range slices.Sorted(maps.Keys(english)) {
		v := english[k]
		switch {
		case shortKey.MatchString(k) && v == "":
			errs = append(errs, fmt.Sprintf("short key %q has no text", k))
		case shortKey.MatchString(k):
			shorts++
		case v != "":
			errs = append(errs, fmt.Sprintf("sentence key %q has the value %q; a sentence key's value is \"\" and its text is the key", k, v))
		case utf8.RuneCountInString(k) > maxSentenceKey:
			errs = append(errs, fmt.Sprintf("sentence key %q is %d code points; over %d, the text needs a short key", k, utf8.RuneCountInString(k), maxSentenceKey))
		default:
			sentences++
		}
	}
	return errs, sentences, shorts
}

// TestEnglishEntryKinds requires every English entry to be a sentence key or
// a short key, as entryKindErrors describes.
func TestEnglishEntryKinds(t *testing.T) {
	english, err := Entries(English)
	if err != nil {
		t.Fatal(err)
	}
	errs, sentences, shorts := entryKindErrors(english)
	for _, e := range errs {
		t.Error(e)
	}
	t.Logf("%d sentence keys, %d short keys", sentences, shorts)

	// The limit is 40 code points, not bytes: "—" is one code point and
	// three bytes.
	at := strings.Repeat("a", 39) + "—"
	over := strings.Repeat("a", 40) + "—"
	for _, tc := range []struct {
		english map[string]string
		want    int
	}{
		{map[string]string{at: ""}, 0},
		{map[string]string{over: ""}, 1},
		{map[string]string{"long_text": over}, 0},
		{map[string]string{"long_text": ""}, 1},
		{map[string]string{"Short text": "Short text"}, 1},
	} {
		if got, _, _ := entryKindErrors(tc.english); len(got) != tc.want {
			t.Errorf("entryKindErrors(%q) = %q, want %d errors", tc.english, got, tc.want)
		}
	}
}

// sourceFileName is the file that records, for each short key lang
// translates, the English text the translation was made from. A sentence key
// needs no record: editing its text changes the key, so its translations stop
// applying on their own. A short key keeps its name when its text changes
// without a change of meaning, and its translation then stays in place, so
// the record is what shows the translation was made from older text. Only
// the tests read these files; they are not embedded.
func sourceFileName(lang string) string {
	return lang + ".source.json"
}

// readSources decodes lang's source file from disk. A language without one
// has recorded nothing.
func readSources(lang string) (map[string]string, error) {
	b, err := os.ReadFile(sourceFileName(lang))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := decode(b)
	if err != nil {
		return nil, fmt.Errorf("decoding %s: %w", sourceFileName(lang), err)
	}
	return m, nil
}

func TestOtherLanguages(t *testing.T) {
	english, err := Entries(English)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, lang := range wantLanguages {
		if lang == English {
			continue
		}
		got, err := Entries(lang)
		if err != nil {
			t.Fatal(err)
		}
		sources, err := readSources(lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range sourceErrors(lang, english, got, sources) {
			t.Error(e)
		}
		if baseline, ok := baselinePairs[lang]; ok {
			want := make(map[string]string, len(baseline))
			for k, v := range baseline {
				if nk, ok := renamed[k]; ok {
					k = nk
				}
				want[k] = v
			}
			n += len(want)
			if !maps.Equal(got, want) {
				t.Errorf("%s entries = %v, want the baseline %v", lang, got, want)
			}
		}
		for k, v := range got {
			en, ok := english[k]
			if !ok {
				t.Errorf("%s: key %q is not an English key", lang, k)
				continue
			}
			if v == "" {
				t.Errorf("%s: %q has an empty value", lang, k)
			}
			if en == "" {
				en = k
			}
			if a, b := placeholders(en), placeholders(v); !slices.Equal(a, b) {
				t.Errorf("%s: %q has placeholders %v, English has %v", lang, k, b, a)
			}
		}
	}
	if n != 56 {
		t.Fatalf("%d baseline pairs, want 56", n)
	}
}

func TestSourceErrors(t *testing.T) {
	english := map[string]string{"Send": "", "swap_refunded": "Refunded to {{ address }}", "swap_pending": "Waiting for {{ coin }}"}
	entries := map[string]string{"Send": "Senden", "swap_refunded": "Erstattet an {{ address }}"}
	for _, tc := range []struct {
		name    string
		sources map[string]string
		want    string
	}{
		{"recorded", map[string]string{"swap_refunded": "Refunded to {{ address }}"}, ""},
		{"not recorded", map[string]string{}, "is not recorded"},
		{"text changed", map[string]string{"swap_refunded": "Refund sent to {{ address }}"}, "changed from"},
		{"removed key recorded", map[string]string{"swap_refunded": "Refunded to {{ address }}", "swap_gone": "Gone"}, `"swap_gone", which is not an English key`},
		{"untranslated key recorded", map[string]string{"swap_refunded": "Refunded to {{ address }}", "swap_pending": "Waiting for {{ coin }}"}, `"swap_pending", which de-DE does not translate`},
		{"sentence key recorded", map[string]string{"swap_refunded": "Refunded to {{ address }}", "Send": ""}, `"Send", which is not a short key`},
	} {
		errs := sourceErrors("de-DE", english, entries, tc.sources)
		switch {
		case tc.want == "" && len(errs) > 0:
			t.Errorf("%s: errors %q, want none", tc.name, errs)
		case tc.want != "" && (len(errs) != 1 || !strings.Contains(errs[0], tc.want)):
			t.Errorf("%s: errors %q, want one containing %q", tc.name, errs, tc.want)
		}
	}
}

// sourceErrors checks the short keys lang translates against the English
// texts its source file records: every such key must be recorded with its
// current English text, and every recorded key must be a short key that lang
// translates.
func sourceErrors(lang string, english, entries, sources map[string]string) []string {
	var errs []string
	file := sourceFileName(lang)
	for _, k := range slices.Sorted(maps.Keys(entries)) {
		en := english[k]
		if en == "" {
			continue
		}
		was, ok := sources[k]
		switch {
		case !ok:
			errs = append(errs, fmt.Sprintf("%s: short key %q is translated but the English it was translated from is not recorded in %s", lang, k, file))
		case was != en:
			errs = append(errs, fmt.Sprintf("%s: the English text of short key %q changed from %q to %q since it was translated: give the key a new name if the meaning changed, record the new text in %s once the translation is checked against it, or remove the key from %s and %s so it shows English until it is translated again", lang, k, was, en, file, fileName(lang), file))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(sources)) {
		en, isEnglish := english[k]
		_, translated := entries[k]
		switch {
		case !isEnglish:
			errs = append(errs, fmt.Sprintf("%s records %q, which is not an English key", file, k))
		case en == "":
			errs = append(errs, fmt.Sprintf("%s records %q, which is not a short key", file, k))
		case !translated:
			errs = append(errs, fmt.Sprintf("%s records %q, which %s does not translate", file, k, lang))
		}
	}
	return errs
}

var (
	placeholderOpen = regexp.MustCompile(`\{\{`)
	placeholderRE   = regexp.MustCompile(`\{\{ ([A-Za-z0-9_]+) \}\}`)
)

// placeholders returns the sorted, distinct placeholder names in s.
func placeholders(s string) []string {
	var names []string
	for _, m := range placeholderRE.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return names
}

// TestPlaceholderSyntax requires every placeholder in every key and value to
// be written {{ name }}, with one space on each side. The client accepts other
// spacings, so this test is what keeps one form.
func TestPlaceholderSyntax(t *testing.T) {
	for _, lang := range wantLanguages {
		m, err := Entries(lang)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range m {
			for _, s := range []string{k, v} {
				opens := len(placeholderOpen.FindAllStringIndex(s, -1))
				closes := strings.Count(s, "}}")
				wellFormed := len(placeholderRE.FindAllStringIndex(s, -1))
				if opens != wellFormed || closes != wellFormed {
					t.Errorf("%s %q: placeholder not written {{ name }} in %q", lang, k, s)
				}
			}
		}
	}
}

// twinSpace is the whitespace class twinKey collapses: tab, line feed, vertical
// tab, form feed, carriage return, space, no-break space and the Unicode space
// separators, line and paragraph separators and the byte order mark.
const twinSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	twinPlaceholder = regexp.MustCompile(`\{\{` + twinSpace + `*([A-Za-z0-9_]+)` + twinSpace + `*\}\}`)
	twinSeparator   = regexp.MustCompile(`[—:·()]`)
	twinPunctuation = regexp.MustCompile(`[.!?,…]`)
	twinSpaces      = regexp.MustCompile(twinSpace + `+`)
)

// twinKey is the form two texts share when they differ only by case,
// punctuation or placeholder spacing: lowercased by strings.ToLower,
// placeholders reduced to {name}, the separators — : · ( ) replaced by a
// space, the marks . ! ? , … removed, each run of twinSpace replaced by one
// space, and the ends trimmed by strings.TrimSpace. It is meant for English
// text; for other scripts, Unicode's special casing rules (such as a dotted
// capital I or a final sigma) are not applied.
func twinKey(s string) string {
	s = strings.ToLower(s)
	s = twinPlaceholder.ReplaceAllString(s, "{$1}")
	s = twinSeparator.ReplaceAllString(s, " ")
	s = twinPunctuation.ReplaceAllString(s, "")
	return strings.TrimSpace(twinSpaces.ReplaceAllString(s, " "))
}

// twinSet is a set of English texts that share a twin key but are separate
// messages, listed exactly, with the reason they differ.
type twinSet struct {
	texts  []string
	reason string
}

// distinctTwins are the twin sets allowed in English.
var distinctTwins = []twinSet{
	{[]string{"Available", "Available:"}, "the colon form is an inline label before an amount"},
	{[]string{"Pending", "pending"}, "the lowercase form is the transaction line's fragment in place of the age"},
	{[]string{"Swapping", "Swapping..."}, "the ellipsis form is the busy label of the swap action; the other is a step and status name"},
	{[]string{"To", "to"}, "the lowercase form is a preposition before an address; the capital is a field label"},
	{[]string{"Price", "price"}, "the lowercase form is a caption after a figure"},
	{[]string{"Network", "Network:"}, "the colon form is an inline label"},
	{[]string{"Failed", "failed"}, "the lowercase form is the Cash row's status before its detail"},
	{[]string{"Interest on your idle cash", "Interest on your idle cash."}, "the period form is the Earn page's sentence under its heading; the other is a row caption"},
	{[]string{"Privacy Policy", "Privacy policy"}, "the capitalized form is the title of Caribou's own document; the other links RHEA Finance's"},
	{[]string{"Reference {{ ref }}.", "reference {{ ref }}"}, "the lowercase form is a fragment joined into a detail line; the other is a sentence"},
	{[]string{"Started {{ time }}.", "started {{ time }}"}, "the lowercase form is a fragment joined into a detail line; the other is a sentence"},
	{[]string{"{{ amount }} came back to your lending account", "{{ amount }} came back to your lending account."}, "the form without a period is a title; the other is a sentence"},
}

// twinErrors groups the effective texts of non-gold English entries by twin
// key and reports each group of more than one text that no allowed set
// equals, and each allowed set that equals no group. So a group with a text
// outside its set fails, and so does a set with a text no entry has. gold_
// entries hold deliberate position variants that gold.test.ts governs.
func twinErrors(english map[string]string, allowed []twinSet) []string {
	groups := map[string]map[string]bool{}
	for k, v := range english {
		if strings.HasPrefix(k, "gold_") {
			continue
		}
		text := v
		if text == "" {
			text = k
		}
		key := twinKey(text)
		if groups[key] == nil {
			groups[key] = map[string]bool{}
		}
		groups[key][text] = true
	}
	var errs []string
	matched := make([]bool, len(allowed))
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		texts := slices.Sorted(maps.Keys(groups[key]))
		if len(texts) < 2 {
			continue
		}
		i := slices.IndexFunc(allowed, func(a twinSet) bool {
			return slices.Equal(slices.Sorted(slices.Values(a.texts)), texts)
		})
		if i < 0 {
			errs = append(errs, fmt.Sprintf("%q are one message in different spellings; merge them or list them as distinct", texts))
			continue
		}
		matched[i] = true
	}
	for i, a := range allowed {
		if !matched[i] {
			errs = append(errs, fmt.Sprintf("distinct twins %q equal no group of English texts; list the group's texts exactly or remove the entry", a.texts))
		}
	}
	return errs
}

// TestTwins requires English texts that differ only by case, punctuation or
// placeholder spacing to be one entry, unless distinctTwins lists them.
func TestTwins(t *testing.T) {
	for _, a := range distinctTwins {
		if len(a.texts) < 2 || !slices.IsSorted(a.texts) || a.reason == "" {
			t.Errorf("distinct twins %q: want two or more sorted texts and a reason", a.texts)
		}
		for _, text := range a.texts {
			if twinKey(text) != twinKey(a.texts[0]) {
				t.Errorf("distinct twins %q: %q is not a twin of %q", a.texts, text, a.texts[0])
			}
		}
	}
	english, err := Entries(English)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range twinErrors(english, distinctTwins) {
		t.Error(e)
	}

	// A group fails unless an allowed set equals it, and an allowed set fails
	// unless it equals a group.
	price := []twinSet{{[]string{"Price", "price"}, "caption"}}
	network := []twinSet{{[]string{"Network", "Network:", "network"}, "label and count noun"}}
	for _, tc := range []struct {
		english map[string]string
		allowed []twinSet
		want    int
	}{
		{map[string]string{"Copied": "", "Copied!": ""}, nil, 1},
		{map[string]string{"{{ name }} Network": "", "{{name}} Network": ""}, nil, 1},
		{map[string]string{"Safe to close — the swap continues.": "", "swap_safe": "Safe to close. The swap continues."}, nil, 1},
		{map[string]string{"Price": "", "price": ""}, price, 0},
		// A spelling outside the set: the group and the set both fail.
		{map[string]string{"Price": "", "price": "", "PRICE": ""}, price, 2},
		// A set member with no entry: the group and the set both fail.
		{map[string]string{"Network:": "", "Network": ""}, network, 2},
		// A set whose group is gone.
		{map[string]string{"Price": ""}, price, 1},
		{map[string]string{"gold_a_one": "a ring", "gold_a_other": "A ring"}, nil, 0},
	} {
		if got := twinErrors(tc.english, tc.allowed); len(got) != tc.want {
			t.Errorf("twinErrors(%v) = %q, want %d errors", tc.english, got, tc.want)
		}
	}
}

// allCaps lists English texts allowed to have no lowercase letter and two or
// more capitals, such as an acronym on its own. Capitals for emphasis come
// from CSS (text-transform), which translations then follow.
var allCaps = map[string]bool{}

// allCapsErrors reports each English effective text that, without its
// placeholders, has no lowercase letter and at least two capitals.
func allCapsErrors(english map[string]string, allowed map[string]bool) []string {
	var errs []string
	for _, k := range slices.Sorted(maps.Keys(english)) {
		text := english[k]
		if text == "" {
			text = k
		}
		var lower, upper int
		for _, r := range placeholderAny.ReplaceAllString(text, "") {
			switch {
			case unicode.IsLower(r):
				lower++
			case unicode.IsUpper(r):
				upper++
			}
		}
		if lower == 0 && upper >= 2 && !allowed[text] {
			errs = append(errs, fmt.Sprintf("%q is in capitals; write it in sentence case and uppercase it with CSS", text))
		}
	}
	return errs
}

var placeholderAny = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// TestAllCaps requires English text in sentence case. Unicode case mapping in
// CSS uppercases any script, and screen readers read the sentence-case text.
func TestAllCaps(t *testing.T) {
	english, err := Entries(English)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range allCapsErrors(english, allCaps) {
		t.Error(e)
	}
	for _, tc := range []struct {
		text string
		want int
	}{
		{"TOTAL VALUE", 1},
		{"PORTFOLIO %", 1},
		{"{{ ticker }} BALANCE", 1},
		{"Total value", 0},
		{"Portfolio %", 0},
		{"{{ ticker }}", 0},
		{"X", 0},
		{"BTC", 1},
	} {
		if got := allCapsErrors(map[string]string{tc.text: ""}, allCaps); len(got) != tc.want {
			t.Errorf("allCapsErrors(%q) = %q, want %d errors", tc.text, got, tc.want)
		}
	}
	if got := allCapsErrors(map[string]string{"BTC": ""}, map[string]bool{"BTC": true}); len(got) != 0 {
		t.Errorf("an allowed acronym fails: %q", got)
	}
}

// testFS builds dictionary files for the real language tags.
func testFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func TestMerge(t *testing.T) {
	fsys := testFS(map[string]string{
		"en-US.json": `{"Send": "", "Swap": "", "price": "price", "gold_x": "Gold"}`,
		"de-DE.json": `{"Send": "Senden", "Swap": "Swap", "price": ""}`,
		"pt-BR.json": `{"stale": "obsoleto"}`,
		"pl-PL.json": `{"Send": null}`,
	})
	dict := func(lang string) map[string]string {
		t.Helper()
		b, err := dictionary(fsys, lang)
		if err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		m, err := decode(b)
		if err != nil {
			t.Fatalf("%s answer: %v", lang, err)
		}
		return m
	}

	// English is served as written, empty values included.
	b, err := dictionary(fsys, English)
	if err != nil || string(b) != `{"Send": "", "Swap": "", "price": "price", "gold_x": "Gold"}` {
		t.Fatalf("English = %q, %v", b, err)
	}

	// A language overrides where it has a non-empty value, and every English
	// key is present.
	want := map[string]string{"Send": "Senden", "Swap": "Swap", "price": "price", "gold_x": "Gold"}
	if got := dict("de-DE"); !maps.Equal(got, want) {
		t.Fatalf("de-DE = %v, want %v", got, want)
	}
	// A key English lacks is not served.
	want = map[string]string{"Send": "", "Swap": "", "price": "price", "gold_x": "Gold"}
	if got := dict("pt-BR"); !maps.Equal(got, want) {
		t.Fatalf("pt-BR = %v, want %v", got, want)
	}

	// A bad file is an error naming it, not an unknown language.
	_, err = dictionary(fsys, "pl-PL")
	if err == nil || errors.Is(err, ErrUnknownLanguage) || !strings.Contains(err.Error(), "pl-PL.json") {
		t.Fatalf("pl-PL error = %v, want a decode error naming the file", err)
	}
	// A missing file likewise.
	_, err = dictionary(fsys, "zh-CN")
	if err == nil || errors.Is(err, ErrUnknownLanguage) || !strings.Contains(err.Error(), "zh-CN.json") {
		t.Fatalf("zh-CN error = %v, want a read error naming the file", err)
	}
	if _, err := dictionary(fsys, "xx"); !errors.Is(err, ErrUnknownLanguage) {
		t.Fatalf("xx error = %v, want ErrUnknownLanguage", err)
	}
}

// TestDictionaryParallel calls Dictionary concurrently for every language;
// run with -race it checks the calls share no mutable state.
func TestDictionaryParallel(t *testing.T) {
	want := make(map[string]string, len(wantLanguages))
	for _, lang := range wantLanguages {
		b, err := Dictionary(lang)
		if err != nil {
			t.Fatal(err)
		}
		want[lang] = string(b)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8*len(wantLanguages))
	for i := 0; i < 8; i++ {
		for _, lang := range wantLanguages {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b, err := Dictionary(lang)
				if err == nil && string(b) != want[lang] {
					err = fmt.Errorf("%s answer changed between calls", lang)
				}
				if err != nil {
					errs <- err
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
