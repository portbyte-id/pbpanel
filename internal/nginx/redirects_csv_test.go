package nginx

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseRedirectsCSVReadsRowsAndHeader(t *testing.T) {
	in := "source,target,code,kind,keep_query,note\n" +
		"/old,/new,301,,1,moved\n" +
		"/blog,/news,302,prefix,0,\n" +
		"^/item/([0-9]+)\\.html$,/products/$1,308,regex,1,\n"
	rules, lines, err := ParseRedirectsCSV(strings.NewReader(in))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rules) != 3 || lines[0] != 2 || lines[2] != 4 {
		t.Fatalf("rules %+v lines %v", rules, lines)
	}
	if rules[0].Kind != RedirectExact || !rules[0].KeepQuery || rules[0].Note != "moved" {
		t.Errorf("first row defaults wrong: %+v", rules[0])
	}
	if rules[1].Kind != RedirectPrefix || rules[1].KeepQuery {
		t.Errorf("second row: %+v", rules[1])
	}
}

func TestParseRedirectsCSVNamesTheLine(t *testing.T) {
	_, _, err := ParseRedirectsCSV(strings.NewReader("/a,/b,301\n/c,/d,200\n"))
	ce, ok := AsCheckError(err)
	if !ok || ce.Row != 2 || ce.Field != "code" {
		t.Fatalf("want row 2 code error, got %v", err)
	}
}

func TestParseRedirectsCSVRefusesBadColumnCount(t *testing.T) {
	_, _, err := ParseRedirectsCSV(strings.NewReader("/a\n"))
	ce, ok := AsCheckError(err)
	if !ok || ce.Row != 1 {
		t.Fatalf("want a row 1 error, got %v", err)
	}
}

func TestRedirectsCSVRoundTrip(t *testing.T) {
	rules := []Redirect{
		{Kind: RedirectExact, Source: "/old", Target: "/new", Code: 301, KeepQuery: true, Note: "moved"},
		{Kind: RedirectRegex, Source: `^/a/([0-9]+)$`, Target: "/b/$1", Code: 308},
	}
	var buf bytes.Buffer
	if err := WriteRedirectsCSV(&buf, rules); err != nil {
		t.Fatal(err)
	}
	back, _, err := ParseRedirectsCSV(&buf)
	if err != nil {
		t.Fatalf("export does not import back: %v", err)
	}
	if len(back) != len(rules) {
		t.Fatalf("got %d rules back, want %d", len(back), len(rules))
	}
	for i := range rules {
		if back[i] != rules[i] {
			t.Errorf("rule %d changed: %+v -> %+v", i, rules[i], back[i])
		}
	}
}

func TestLineErrorMapsRowsToFileLines(t *testing.T) {
	err := &CheckError{Row: 2, Field: "source", Msg: "listed twice"}
	mapped := LineError(err, []int{5, 9, 12})
	ce, ok := AsCheckError(mapped)
	if !ok || ce.Row != 9 {
		t.Fatalf("want row 9, got %v", mapped)
	}
}
