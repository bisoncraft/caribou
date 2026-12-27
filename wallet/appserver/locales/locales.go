// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

// Package locales holds the UI dictionary that the desktop and mobile front
// ends share: one JSON file per language, embedded in the binary. Each file is
// a flat object from key to text. English defines the keys; another language
// holds only the entries it translates.
package locales

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"
)

// English is the language whose keys define the dictionary.
const English = "en-US"

// ErrUnknownLanguage is returned for a tag that has no dictionary.
var ErrUnknownLanguage = errors.New("unknown language")

// Each file is named, so a missing one fails the build and a stray *.json in
// this directory is neither embedded nor offered as a language.
//
//go:embed en-US.json ar.json de-DE.json pl-PL.json pt-BR.json zh-CN.json
var files embed.FS

// languages lists the tags that have a dictionary, sorted. Core keeps its own
// list (wallet/core/locale_ntfn.go), and the two change together;
// TestLocalesMatchUI there fails when they differ.
var languages = []string{"ar", "de-DE", "en-US", "pl-PL", "pt-BR", "zh-CN"}

// Languages returns a copy of the tags that have a dictionary, sorted.
func Languages() []string {
	return slices.Clone(languages)
}

// Entries returns one language's entries as written in its file.
func Entries(lang string) (map[string]string, error) {
	return entries(files, lang)
}

// Dictionary returns the UI dictionary for lang as a JSON object: every
// English key, with lang's text where lang has a non-empty entry and the
// English value otherwise. English values may be empty, meaning the text is
// the key.
func Dictionary(lang string) ([]byte, error) {
	return dictionary(files, lang)
}

func known(lang string) error {
	if !slices.Contains(languages, lang) {
		return fmt.Errorf("%w %q", ErrUnknownLanguage, lang)
	}
	return nil
}

// fileName is the file that holds lang's entries.
func fileName(lang string) string {
	return lang + ".json"
}

func entries(fsys fs.FS, lang string) (map[string]string, error) {
	if err := known(lang); err != nil {
		return nil, err
	}
	b, err := fs.ReadFile(fsys, fileName(lang))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", fileName(lang), err)
	}
	m, err := decode(b)
	if err != nil {
		return nil, fmt.Errorf("decoding %s: %w", fileName(lang), err)
	}
	return m, nil
}

func dictionary(fsys fs.FS, lang string) ([]byte, error) {
	if err := known(lang); err != nil {
		return nil, err
	}
	if lang == English {
		// The tests check that this file decodes strictly, on the same bytes
		// the binary embeds, so it is served as it is.
		b, err := fs.ReadFile(fsys, fileName(English))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", fileName(English), err)
		}
		return b, nil
	}
	en, err := entries(fsys, English)
	if err != nil {
		return nil, err
	}
	own, err := entries(fsys, lang)
	if err != nil {
		return nil, err
	}
	for k, v := range own {
		if _, ok := en[k]; ok && v != "" {
			en[k] = v
		}
	}
	return encode(en)
}

// decode parses a dictionary file strictly: exactly one JSON object whose
// members are string keys with string values, and nothing after it. A
// duplicate key, a null or other non-string value, a nested value and
// trailing data are all errors. encoding/json alone would read null into a
// string as "" and keep the last of two duplicate keys.
//
// The input must be valid UTF-8, and no key or value may contain U+FFFD.
// encoding/json replaces invalid UTF-8 and an unpaired surrogate escape
// (\ud800 to \udfff) with U+FFFD without an error, so a file saved in
// another encoding would otherwise decode, and be rewritten in canonical
// form, with its text replaced. Rejecting U+FFFD also rejects one written
// literally, which has no place in UI text.
func decode(b []byte) (map[string]string, error) {
	if err := CheckUTF8(b); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("empty input, want a JSON object")
		}
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("found %s, want a JSON object", describe(tok))
	}
	m := make(map[string]string)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("found %s, want a key", describe(tok))
		}
		if err := CheckText(k); err != nil {
			return nil, fmt.Errorf("key %+q: %w", k, err)
		}
		tok, err = dec.Token()
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", k, err)
		}
		v, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("key %q: found %s, want a string value", k, describe(tok))
		}
		if err := CheckText(v); err != nil {
			return nil, fmt.Errorf("key %q, value %+q: %w", k, v, err)
		}
		if _, dup := m[k]; dup {
			return nil, fmt.Errorf("duplicate key %q", k)
		}
		m[k] = v
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("after the object: %w", err)
		}
		return nil, errors.New("data after the object")
	}
	return m, nil
}

// describe names a JSON token for an error message.
func describe(tok json.Token) string {
	switch v := tok.(type) {
	case json.Delim:
		if v == '{' || v == '}' {
			return "an object"
		}
		return "an array"
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	default:
		return "a number"
	}
}

// encode writes m in the files' canonical form: keys sorted by byte value,
// two-space indent, one entry per line, HTML characters not escaped, and a
// trailing newline.
func encode(m map[string]string) ([]byte, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return []byte(buf.String()), nil
}

// CheckUTF8 returns an error naming the offset of the first byte in b that is
// not valid UTF-8, the usual sign of a file saved in another encoding.
func CheckUTF8(b []byte) error {
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && n == 1 {
			return fmt.Errorf("byte %d is not valid UTF-8; the file must be saved as UTF-8", i)
		}
		i += n
	}
	return nil
}

// CheckText returns an error if a decoded key or value contains U+FFFD, the
// replacement character. encoding/json puts it in place of invalid UTF-8 and
// of an unpaired surrogate escape, so after decoding it marks text that was
// lost. A U+FFFD written literally is rejected too: it has no place in UI
// text.
func CheckText(s string) error {
	if strings.ContainsRune(s, utf8.RuneError) {
		return errors.New("contains U+FFFD, the replacement character: an unpaired surrogate escape (\\ud800 to \\udfff), invalid UTF-8 or a literal U+FFFD, none of which belongs in UI text")
	}
	return nil
}
