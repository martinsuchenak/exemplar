package anonymise

import (
	"context"
	"errors"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// failingDetector always fails, standing in for a detector that is down.
type failingDetector struct{ err error }

func (d failingDetector) Detect(context.Context, string, []string, float64) ([]Span, error) {
	return nil, d.err
}

func TestCompareDetectors(t *testing.T) {
	p := defaultProfile(t)
	files := []File{
		{Name: "a.md", Data: []byte("Sarah Lane met Tom Reid at 10.0.0.1.\nAnn Lee too.")},
		{Name: "b.txt", Data: []byte("Only Tom Reid here.")},
		{Name: "c.xls", Data: []byte("not read")},
	}
	ref := wordDetector{names: []string{"Sarah Lane", "Tom Reid"}}
	cand := wordDetector{names: []string{"Tom Reid", "Ann Lee"}}
	c, err := CompareDetectors(ctx, ref, cand, p, files, true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Files != 2 || c.Texts < 2 || len(c.Failed) != 1 || c.Failed[0].Name != "c.xls" || c.Failed[0].Error == "" {
		t.Errorf("files = %d, texts = %d, failed = %+v", c.Files, c.Texts, c.Failed)
	}
	person := c.Entities[EntityPerson]
	// a.md: Tom Reid both, Sarah Lane reference only, Ann Lee candidate
	// only; b.md: Tom Reid both.
	if person == nil || person.Both != 2 || person.ReferenceOnly != 1 || person.CandidateOnly != 1 {
		t.Fatalf("person = %+v", person)
	}
	if got := person.Recall(); got < 0.66 || got > 0.67 {
		t.Errorf("recall = %v", got)
	}
	if !equal(person.ReferenceOnlyValues, "a.md: Sarah Lane") || !equal(person.CandidateOnlyValues, "a.md: Ann Lee") {
		t.Errorf("values = %q, %q", person.ReferenceOnlyValues, person.CandidateOnlyValues)
	}
	// The patterns run for both, so they agree on the IP address.
	if ip := c.Entities[EntityIP]; ip == nil || ip.Both != 1 || ip.ReferenceOnly+ip.CandidateOnly != 0 {
		t.Errorf("ip = %+v", ip)
	}
	if got := c.EntityNames(); !sort.StringsAreSorted(got) || len(got) != len(c.Entities) {
		t.Errorf("entity names = %q", got)
	}

	// Without keepValues no original data is kept.
	c, _ = CompareDetectors(ctx, ref, cand, p, files, false)
	for e, ec := range c.Entities {
		if len(ec.ReferenceOnlyValues)+len(ec.CandidateOnlyValues) != 0 {
			t.Errorf("%s kept values", e)
		}
	}
	// Nothing found by the reference is full recall.
	if r := (&EntityComparison{CandidateOnly: 3}).Recall(); r != 1 {
		t.Errorf("empty recall = %v", r)
	}
}

func TestCompareDetectorsErrors(t *testing.T) {
	p := defaultProfile(t)
	files := []File{{Name: "a.md", Data: []byte("Sarah Lane")}}
	boom := errors.New("boom")
	for name, c := range map[string]struct{ ref, cand Detector }{
		"reference": {failingDetector{err: boom}, Native{}},
		"candidate": {Native{}, failingDetector{err: boom}},
	} {
		if _, err := CompareDetectors(ctx, c.ref, c.cand, p, files, false); !errors.Is(err, ErrDetector) || !errors.Is(err, boom) {
			t.Errorf("%s err = %v", name, err)
		}
	}
	if _, err := CompareDetectors(ctx, Native{}, Native{}, nil, files, false); err == nil {
		t.Error("no profile accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := CompareDetectors(cancelled, Native{}, Native{}, p, files, false); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled err = %v", err)
	}
}

func equal(got []string, want ...string) bool {
	return strings.Join(got, "|") == strings.Join(want, "|")
}

var corpusName = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// TestNameCorpus runs the native detector, through the engine's detection,
// over testdata/names-corpus.txt and checks its precision and recall on
// people's names against floors. Raise the floors as the finder improves;
// never lower them to make a change pass.
func TestNameCorpus(t *testing.T) {
	data, err := os.ReadFile("testdata/names-corpus.txt")
	if err != nil {
		t.Fatal(err)
	}
	p := defaultProfile(t)
	var tp, fp, fn int
	for i, block := range strings.Split(string(data), "\n---\n") {
		var lines []string
		for _, l := range strings.Split(block, "\n") {
			if !strings.HasPrefix(l, "#") {
				lines = append(lines, l)
			}
		}
		marked := strings.Join(lines, "\n")
		want := map[string]bool{}
		for _, m := range corpusName.FindAllStringSubmatch(marked, -1) {
			want[m[1]] = true
		}
		text := corpusName.ReplaceAllString(marked, "$1")
		f := newFound(p)
		if err := detectText(ctx, Native{}, p, nil, text, f); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for v, e := range f.entities {
			if e == EntityPerson {
				got[v] = true
			}
		}
		for v := range got {
			if want[v] {
				tp++
			} else {
				fp++
				t.Logf("block %d: not a name, taken: %q", i, v)
			}
		}
		for v := range want {
			if !got[v] {
				fn++
				t.Logf("block %d: name missed: %q", i, v)
			}
		}
	}
	precision := float64(tp) / float64(tp+fp)
	recall := float64(tp) / float64(tp+fn)
	t.Logf("names: %d found, %d wrongly, %d missed: precision %.2f, recall %.2f", tp, fp, fn, precision, recall)
	if precision < 0.9 || recall < 0.85 {
		t.Errorf("precision %.2f (floor 0.90), recall %.2f (floor 0.85)", precision, recall)
	}
}

// recordingDetector keeps the texts it was given.
type recordingDetector struct{ texts *[]string }

func (d recordingDetector) Detect(_ context.Context, text string, _ []string, _ float64) ([]Span, error) {
	*d.texts = append(*d.texts, text)
	return nil, nil
}

// The comparison hands a detector what the engine hands it: free-text
// headers and bodies, HTML as text; not address headers, IDs or structure.
func TestCompareDetectorsReadsEmailsAsTheEngine(t *testing.T) {
	eml := "From: Sarah Lane <sarah@acme.example>\r\nTo: tom@x.example\r\nSubject: Hi Tom\r\n" +
		"Message-ID: <abc.def@acme.example>\r\nReceived: from mail.acme.example (10.0.0.1)\r\n" +
		"List-Id: Site crew <crew.acme.example>\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n" +
		`<html><body style="font-family: Arial"><p>Hello Tom Reid</p></body></html>`
	var got []string
	rec := recordingDetector{texts: &got}
	if _, err := CompareDetectors(ctx, rec, PatternsOnly{}, defaultProfile(t), []File{{Name: "m.eml", Data: []byte(eml)}}, false); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"Hi Tom", "Site crew", "Hello Tom Reid"} {
		if !strings.Contains(all, want) {
			t.Errorf("detector not given %q: %q", want, got)
		}
	}
	for _, not := range []string{"Sarah Lane", "abc.def", "mail.acme", "crew.acme", "font-family", "<p>", "charset"} {
		if strings.Contains(all, not) {
			t.Errorf("detector given %q: %q", not, got)
		}
	}
}

// Values match case aside, as the engine replaces them.
func TestCompareDetectorsFoldsCase(t *testing.T) {
	files := []File{{Name: "a.txt", Data: []byte("SARAH LANE wrote. Sarah Lane signed.")}}
	c, err := CompareDetectors(ctx, wordDetector{names: []string{"SARAH LANE"}}, wordDetector{names: []string{"Sarah Lane"}}, defaultProfile(t), files, true)
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Entities[EntityPerson]; p == nil || p.Both != 1 || p.ReferenceOnly+p.CandidateOnly != 0 {
		t.Errorf("person = %+v", p)
	}
}

// What Presidio says back can quote the text: it is left out of the error
// unless the values are shown anyway.
func TestCompareDetectorsHidesPresidiosAnswer(t *testing.T) {
	failing := failingDetector{err: &presidioStatus{status: "400 Bad Request", body: "cannot parse: Sarah Lane"}}
	files := []File{{Name: "a.txt", Data: []byte("Sarah Lane")}}
	_, err := CompareDetectors(ctx, failing, Native{}, defaultProfile(t), files, false)
	if err == nil || strings.Contains(err.Error(), "Sarah") || !strings.Contains(err.Error(), "400 Bad Request") || !errors.Is(err, ErrDetector) {
		t.Errorf("err = %v", err)
	}
	_, err = CompareDetectors(ctx, failing, Native{}, defaultProfile(t), files, true)
	if err == nil || !strings.Contains(err.Error(), "Sarah Lane") || strings.Count(err.Error(), ErrDetector.Error()) != 1 {
		t.Errorf("shown err = %v", err)
	}
}
