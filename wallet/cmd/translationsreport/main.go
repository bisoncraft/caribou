package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/appserver"
	"github.com/bisoncraft/caribou/wallet/appserver/locales"
	"github.com/bisoncraft/caribou/wallet/core"
	"github.com/bisoncraft/caribou/wallet/intl"
)

// registerUI registers the UI dictionary. Tests replace it to exercise a
// registration failure.
var registerUI = appserver.RegisterTranslations

func main() {
	if err := mainErr(); err != nil {
		fmt.Fprint(os.Stderr, err, "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

func mainErr() error {
	var formatFile string
	flag.StringVar(&formatFile, "format", "", "filename. Check a completed worksheet, print its notifications as Go and its UI strings as JSON members to stdout, then quit")
	flag.Parse()

	if formatFile != "" {
		return formatReport(formatFile, os.Stdout)
	}
	return writeWorksheets("worksheets")
}

// writeWorksheets writes one worksheet per language into dir, listing the
// entries that language lacks. Nothing is written if a registration fails.
func writeWorksheets(dir string) error {
	core.RegisterTranslations()
	if err := registerUI(); err != nil {
		return err
	}

	reports := intl.Report()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("error making worksheets directory: %v", err)
	}

	for lang, r := range reports {
		if lang == "en-US" {
			continue
		}
		worksheet := make([]*WorksheetEntry, 0)
		for callerID, ts := range r.Missing {
			for translationID, t := range ts {
				worksheet = append(worksheet, &WorksheetEntry{
					ID:      translationID,
					Version: t.Version,
					Context: callerID,
					Notes:   t.Notes,
					English: t.T,
				})
			}
		}

		worksheetPath := filepath.Join(dir, lang+".json")
		f, err := os.OpenFile(worksheetPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644)
		if err != nil {
			return fmt.Errorf("OpenFile(%q) error: %w", worksheetPath, err)
		}

		enc := json.NewEncoder(f)
		enc.SetEscapeHTML(false) // This is why we're using json.Encoder
		enc.SetIndent("", "    ")
		err = enc.Encode(worksheet)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("json encode error: %w", err)
		}
	}
	return nil
}

type WorksheetEntry struct {
	ID          string `json:"id"`
	Version     int    `json:"version,omitempty"`
	Context     string `json:"context"`
	Notes       string `json:"notes,omitempty"`
	English     string `json:"english"`
	Translation string `json:"translation"`
}

// worksheetContexts are the caller IDs a worksheet row may name.
var worksheetContexts = []string{"js", "notifications"}

// formatReport checks a completed worksheet and prints its entries to w. A
// worksheet with any bad row prints nothing, and the error lists the problems
// readWorksheet found.
func formatReport(reportFile string, w io.Writer) error {
	b, err := os.ReadFile(util.CleanAndExpandPath(reportFile))
	if err != nil {
		return fmt.Errorf("error reading file at %q: %w", reportFile, err)
	}
	entries, problems := readWorksheet(b)
	if len(problems) > 0 {
		return fmt.Errorf("worksheet %q has %d problem(s):\n%s", reportFile, len(problems), strings.Join(problems, "\n"))
	}
	sortedEntries := make(map[string][]*WorksheetEntry, len(worksheetContexts))
	for _, e := range entries {
		sortedEntries[e.Context] = append(sortedEntries[e.Context], e)
	}

	entryErrs := printCoreLines(w, sortedEntries["notifications"])
	lang := worksheetLanguage(reportFile)
	if err := printJSLines(w, lang, sortedEntries["js"]); err != nil {
		return err
	}
	if err := printSourceLines(w, lang, sortedEntries["js"]); err != nil {
		return err
	}

	if len(entryErrs) == 0 {
		return nil
	}

	fmt.Fprintf(w, "\nErrors encountered\n")
	for i := range entryErrs {
		fmt.Fprintln(w, entryErrs[i])
	}

	return errors.New("completed with errors")
}

// readWorksheet decodes a worksheet and checks every row: it must be an
// object with a non-empty id that is unique within its context, a context of
// js or notifications, and a non-empty translation. A js row must also keep
// its english, which printSourceLines records for a short key. The problems
// returned name each bad row. The worksheet must be valid UTF-8, and no id or
// translation may contain U+FFFD, which encoding/json substitutes for an
// unpaired surrogate escape. Rows are decoded with encoding/json: a member
// repeated in a row keeps its last value, and a row with a member of the
// wrong type is reported with that error alone.
func readWorksheet(b []byte) (entries []*WorksheetEntry, problems []string) {
	if err := locales.CheckUTF8(b); err != nil {
		return nil, []string{err.Error()}
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, []string{fmt.Sprintf("not a JSON array of rows: %v", err)}
	}
	if rows == nil {
		return nil, []string{"not a JSON array of rows: found null"}
	}
	type key struct{ context, id string }
	seen := make(map[key]bool, len(rows))
	for i, raw := range rows {
		at := fmt.Sprintf("row %d", i+1)
		if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
			problems = append(problems, at+": not an object")
			continue
		}
		e := new(WorksheetEntry)
		if err := json.Unmarshal(raw, e); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", at, err))
			continue
		}
		if e.ID == "" {
			problems = append(problems, at+": empty id")
		} else {
			at = fmt.Sprintf("%s (id %+q)", at, e.ID)
			if err := locales.CheckText(e.ID); err != nil {
				problems = append(problems, fmt.Sprintf("%s: id %v", at, err))
			}
			k := key{e.Context, e.ID}
			if seen[k] {
				problems = append(problems, at+": duplicate id in its context")
			}
			seen[k] = true
		}
		switch {
		case e.Context == "":
			problems = append(problems, at+": missing context")
		case !slices.Contains(worksheetContexts, e.Context):
			problems = append(problems, fmt.Sprintf("%s: unknown context %q", at, e.Context))
		}
		if e.Context == "js" && e.English == "" {
			problems = append(problems, at+": empty english")
		}
		if e.Translation == "" {
			problems = append(problems, at+": empty translation")
		} else if err := locales.CheckText(e.Translation); err != nil {
			problems = append(problems, fmt.Sprintf("%s: translation %v", at, err))
		}
		entries = append(entries, e)
	}
	return entries, problems
}

// worksheetLanguage is the language a worksheet is for, from its file name
// (worksheets/<lang>.json), or "<lang>" when the name is not a language tag
// that has a dictionary.
func worksheetLanguage(reportFile string) string {
	lang := strings.TrimSuffix(filepath.Base(reportFile), ".json")
	if slices.Contains(locales.Languages(), lang) {
		return lang
	}
	return "<lang>"
}

func printCoreLines(w io.Writer, es []*WorksheetEntry) (entryErrs []string) {
	fmt.Fprintf(w, "\nCore notifications. Put in correct locale map in wallet/core/locale_ntfn.go\n------------\n")
	noteEntries := make(map[string][2]*WorksheetEntry)
	for _, e := range es {
		var i int
		var entryID string
		switch {
		case strings.HasSuffix(e.ID, " subject"):
			entryID = e.ID[:len(e.ID)-len(" subject")]
		case strings.HasSuffix(e.ID, " template"):
			i = 1
			entryID = e.ID[:len(e.ID)-len(" template")]
		default:
			entryErrs = append(entryErrs, fmt.Sprintf("corrupted ID %q for web notification", e.ID))
			continue
		}
		ne := noteEntries[entryID]
		ne[i] = e
		noteEntries[entryID] = ne
	}

	var unpaired []*WorksheetEntry
	for entryID, st := range noteEntries {
		subjectEntry, templateEntry := st[0], st[1]
		if subjectEntry == nil {
			if templateEntry == nil {
				entryErrs = append(entryErrs, fmt.Sprintf("Missing subject or template for translation with ID %s", entryID))
			} else {
				unpaired = append(unpaired, templateEntry)
			}
			continue
		} else if templateEntry == nil {
			unpaired = append(unpaired, subjectEntry)
			continue
		}
		fmt.Fprintf(w, webNoteTemplate, entryID, formatReportWithType(subjectEntry), formatReportWithType(templateEntry))
	}
	for _, e := range unpaired {
		fmt.Fprintln(w, "Topic"+e.ID, ": ", formatReportWithType(e)+",")
	}

	return
}

// printJSLines prints UI rows as JSON object members separated by commas,
// with no comma after the last, so the block between braces is a JSON object.
// Keys and values are encoded without HTML escaping, as the files are;
// json.Marshal has no such option.
func printJSLines(w io.Writer, lang string, es []*WorksheetEntry) error {
	members := make([]string, 0, len(es))
	for _, e := range es {
		k, err := jsonString(e.ID)
		if err != nil {
			return err
		}
		v, err := jsonString(e.Translation)
		if err != nil {
			return err
		}
		members = append(members, fmt.Sprintf("  %s: %s", k, v))
	}
	fmt.Fprintf(w, "\nUI strings. Add these to wallet/appserver/locales/%s.json\n------------\n", lang)
	if len(members) > 0 {
		fmt.Fprintln(w, strings.Join(members, ",\n"))
	}
	return nil
}

// printSourceLines prints, for each UI row with a short key, the English text
// it was translated from, as JSON members in the form printJSLines uses. They
// go in the language's source file, which the locales tests compare with the
// current English to find translations made from older text. A row's English
// is the text when the worksheet was written. A sentence key's English is the
// key itself and needs no record, and nothing is printed when no row has a
// short key. readWorksheet has rejected a js row with no english.
func printSourceLines(w io.Writer, lang string, es []*WorksheetEntry) error {
	var members []string
	for _, e := range es {
		if e.English == e.ID {
			continue
		}
		k, err := jsonString(e.ID)
		if err != nil {
			return err
		}
		v, err := jsonString(e.English)
		if err != nil {
			return err
		}
		members = append(members, fmt.Sprintf("  %s: %s", k, v))
	}
	if len(members) == 0 {
		return nil
	}
	fmt.Fprintf(w, "\nEnglish sources of the short keys. Add these to wallet/appserver/locales/%s.source.json\n------------\n", lang)
	fmt.Fprintln(w, strings.Join(members, ",\n"))
	return nil
}

// jsonString encodes s as a JSON string without HTML escaping.
func jsonString(s string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func escapeTemplate(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func formatReportEntry(e *WorksheetEntry) string {
	var v string
	if e.Version > 0 {
		v = fmt.Sprintf("Version: %d, ", e.Version)
	}
	return fmt.Sprintf("{%sT: %s}", v, escapeTemplate(e.Translation))
}

func formatReportWithType(e *WorksheetEntry) string {
	return fmt.Sprintf("intl.Translation%s", formatReportEntry(e))
}

var webNoteTemplate = `	Topic%s: {
		subject:  %s,
		template: %s,
	},
`
