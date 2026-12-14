package anonymise

import (
	"strings"
	"testing"
)

// An HTML template is read whole for the count, as a page is: a value left
// in an attribute is counted.
func TestLeftoversInHTMLTemplate(t *testing.T) {
	for _, name := range []string{"page.html.twig", "page.htm.j2", "feed.xml.twig"} {
		e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
		if err != nil {
			t.Fatal(err)
		}
		out, err := e.Anonymise(ctx, File{Name: name, Data: []byte(`<p>Sarah Lane wrote.</p><div data-file="Sarah Lane-2024.pdf">{{ x }}</div>`)})
		if err != nil {
			t.Fatal(err)
		}
		if out.Unreplaced != 1 {
			t.Errorf("%s: unreplaced %d\n%s", name, out.Unreplaced, out.Data)
		}
	}
}

// A name typed with a non-breaking space, or with two spaces or a tab
// before a surname, is one name: its surname is not left behind. A tab
// before an ordinary word is still a table's columns.
func TestNamesAcrossWideGaps(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"Priya Okonkwo called.\n",
		"Ask Priya  Okonkwo too.\n",
		"Priya\tOkonkwo\n",
		"Priya Okonkwo signed.\n",
	} {
		out, err := e.Anonymise(ctx, File{Name: "n.txt", Data: []byte(text)})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out.Data), "Okonkwo") || strings.Contains(string(out.Data), "Priya") {
			t.Errorf("%q -> %q", text, out.Data)
		}
	}
	got := spanTexts("Priya\tAccounts\nSarah Lane  Senior Engineer\n", nameSpans("Priya\tAccounts\nSarah Lane  Senior Engineer\n"))
	if strings.Join(got, "|") != "Priya|Sarah Lane" {
		t.Errorf("columns: %q", got)
	}
}

func spanTexts(text string, spans []Span) []string {
	var out []string
	for _, s := range spans {
		out = append(out, text[s.Start:s.End])
	}
	return out
}

// Mobile numbers are found however they are written: bracketed like a
// landline, in groups of two, four and four, or with hyphens or dots.
func TestMobileForms(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, num := range []string{"(04) 1234 5678", "(04)1234 5678", "04 1234 5678", "04-1234-5678", "(04) 1234-5678", "0412.345.678", "0412 345 678", "+61 4 1234 5678"} {
		out, err := e.Anonymise(ctx, File{Name: "p.txt", Data: []byte("Call me on " + num + " today.\n")})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out.Data), num) {
			t.Errorf("%q kept: %q", num, out.Data)
		}
	}
}

// A Presidio URL that cannot be read is never quoted: it can hold a
// password.
func TestPresidioURLNotQuoted(t *testing.T) {
	_, err := NewPresidio("http://exemplar:s3cret@presidio.example:3000\n").Detect(ctx, "Sarah Lane called", nil, 0.5)
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), "s3cret") || strings.Contains(DetectorFailure(err), "s3cret") {
		t.Errorf("err %q, failure %q", err, DetectorFailure(err))
	}
	_, err = NewPresidio("http://exemplar:p%zzword@presidio.example").Detect(ctx, "Sarah Lane called", nil, 0.5)
	if err == nil || strings.Contains(DetectorFailure(err), "zz") {
		t.Errorf("failure %q", DetectorFailure(err))
	}
}

// The check lists a file name or identifier kept from the original, where
// a name the anonymiser could not replace is often left; not an address's
// parts again, nor a date or number.
func TestCheckListsIdentifiers(t *testing.T) {
	before := "Mail sarah.lane@acme.example about Lane-2024.pdf and vancliff_budget_2024.xlsx on 2024-03-01, e.g. now.\n"
	after := "Mail sarah.lane@acme.example about Lane-2024.pdf and vancliff_budget_2024.xlsx on 2024-03-01, e.g. now.\n"
	var idents []string
	for _, k := range kept(before, after) {
		if k.Kind == KeptIdent {
			idents = append(idents, k.Value)
		}
	}
	if strings.Join(idents, "|") != "Lane-2024.pdf|vancliff_budget_2024.xlsx" {
		t.Errorf("identifiers %q", idents)
	}
}
