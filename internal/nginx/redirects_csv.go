package nginx

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// MaxRedirectsCSV is the largest CSV body an import accepts, in bytes. A full
// MaxRedirects rules of ordinary length fits well inside it.
const MaxRedirectsCSV = 4 << 20

// csvHeader is the first line of an export. An import accepts it or leaves it out.
var csvHeader = []string{"source", "target", "code", "kind", "keep_query", "note"}

// ParseRedirectsCSV reads redirect rules from CSV. A row is source, target and
// code, then optionally kind (exact when empty), keep_query (1 or 0, 1 when empty)
// and note. A first row whose first cell is "source" is a header. Each row is
// checked as it is read, so an error names the line of the file. Lines returns the
// file line of every rule, for the list-level errors that CheckRedirects finds;
// LineError maps them.
func ParseRedirectsCSV(r io.Reader) ([]Redirect, []int, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	var (
		rules []Redirect
		lines []int
		first = true
	)
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			line := 0
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				line = pe.Line
			}
			return nil, nil, checkErr(line, "csv", "%v", err)
		}
		line, _ := cr.FieldPos(0)
		if first {
			first = false
			if strings.EqualFold(strings.TrimSpace(rec[0]), "source") {
				continue
			}
		}
		if len(rules) >= MaxRedirects {
			return nil, nil, checkErr(line, "csv", "at most %d rules a site", MaxRedirects)
		}
		rule, err := csvRule(line, rec)
		if err != nil {
			return nil, nil, err
		}
		rules = append(rules, rule)
		lines = append(lines, line)
	}
	return rules, lines, nil
}

func csvRule(line int, rec []string) (Redirect, error) {
	if len(rec) < 3 || len(rec) > 6 {
		return Redirect{}, checkErr(line, "csv", "a row has 3 to 6 columns: source, target, code, kind, keep_query, note")
	}
	code, err := strconv.Atoi(strings.TrimSpace(rec[2]))
	if err != nil {
		return Redirect{}, checkErr(line, "code", "%q is not a number", rec[2])
	}
	r := Redirect{Kind: RedirectExact, Source: rec[0], Target: rec[1], Code: code, KeepQuery: true}
	if len(rec) > 3 && strings.TrimSpace(rec[3]) != "" {
		r.Kind = RedirectKind(strings.TrimSpace(rec[3]))
	}
	if len(rec) > 4 {
		switch strings.ToLower(strings.TrimSpace(rec[4])) {
		case "", "1", "yes", "true":
			r.KeepQuery = true
		case "0", "no", "false":
			r.KeepQuery = false
		default:
			return Redirect{}, checkErr(line, "keep_query", "%q is not 1 or 0", rec[4])
		}
	}
	if len(rec) > 5 {
		r.Note = rec[5]
	}
	return checkRedirect(line, r)
}

// LineError turns a list-level CheckError, whose row counts the rules, into one
// that names the file line. Other errors pass through.
func LineError(err error, lines []int) error {
	ce, ok := AsCheckError(err)
	if !ok || ce.Row < 1 || ce.Row > len(lines) {
		return err
	}
	return &CheckError{Row: lines[ce.Row-1], Field: ce.Field, Msg: ce.Msg}
}

// WriteRedirectsCSV writes rules in the form ParseRedirectsCSV reads, with a header
// row, so an export imports back unchanged.
func WriteRedirectsCSV(w io.Writer, rules []Redirect) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return fmt.Errorf("nginx: write the redirect CSV: %w", err)
	}
	for _, r := range rules {
		keep := "0"
		if r.KeepQuery {
			keep = "1"
		}
		if err := cw.Write([]string{r.Source, r.Target, strconv.Itoa(r.Code), string(r.Kind), keep, r.Note}); err != nil {
			return fmt.Errorf("nginx: write the redirect CSV: %w", err)
		}
	}
	cw.Flush()
	return cw.Error()
}
