package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/martinsuchenak/exemplar/internal/anonymise/anonymisetest"
)

// compareFiles writes two notes, and one the anonymiser cannot read, to a
// directory and returns it.
func compareFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"a.md":  "Hi Sarah,\n\nPriya Okonkwo will call from 10.0.0.1.\n",
		"b.txt": "Ottoline Vancliff signed. Ask Priya Okonkwo.\n",
		"c.bin": "\x00\x01",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCompareDetectors(t *testing.T) {
	hermetic(t)
	compareReference = anonymisetest.Detector{Names: []string{"Priya Okonkwo", "Ottoline Vancliff"}}
	t.Cleanup(func() { compareReference = nil })
	dir := compareFiles(t)

	out, errOut, err := runCLIWith(t, "", "compare-detectors", dir, filepath.Join(dir, "a.md"))
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	// Priya Okonkwo both times; Ottoline Vancliff only by the reference;
	// Sarah only by native; the IP address by both, from the patterns.
	for _, want := range []string{"on 2 files", "PERSON", "IP_ADDRESS", "RECALL"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "skipped") || !strings.Contains(errOut, "c.bin") {
		t.Errorf("stderr = %q", errOut)
	}
	// Without --show no original value is printed anywhere.
	for _, v := range []string{"Sarah", "Ottoline", "Okonkwo", "10.0.0.1"} {
		if strings.Contains(out+errOut, v) {
			t.Errorf("printed %q without --show", v)
		}
	}

	out, _, err = runCLIWith(t, "", "compare-detectors", dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Reference, Candidate string
		Files                int
		Entities             map[string]struct {
			Both          int     `json:"both"`
			ReferenceOnly int     `json:"reference_only"`
			CandidateOnly int     `json:"candidate_only"`
			Recall        float64 `json:"recall"`
		}
	}
	if err := json.Unmarshal([]byte(out), &c); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := c.Entities["PERSON"]
	if c.Candidate != "native" || c.Files != 2 || p.Both != 2 || p.ReferenceOnly != 1 || p.CandidateOnly != 1 || p.Recall < 0.66 || p.Recall > 0.67 {
		t.Errorf("json = %+v", c)
	}

	_, errOut, err = runCLIWith(t, "", "compare-detectors", dir, "--show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ORIGINAL personal data", "Ottoline Vancliff", "Sarah"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("--show stderr lacks %q:\n%s", want, errOut)
		}
	}
}

func TestCompareDetectorsErrors(t *testing.T) {
	hermetic(t)
	dir := compareFiles(t)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"no presidio":      {[]string{dir}, "--presidio-url"},
		"stdin":            {[]string{"-"}, "not stdin"},
		"missing file":     {[]string{filepath.Join(dir, "nope.md")}, "nope.md"},
		"unknown profile":  {[]string{dir, "--presidio-url", "http://127.0.0.1:1", "--profile", "nope"}, `unknown profile "nope"`},
		"presidio down":    {[]string{dir, "--presidio-url", "http://127.0.0.1:1"}, "presidio"},
		"same detector":    {[]string{dir, "--reference", "native"}, "with itself"},
		"unknown kind":     {[]string{dir, "--reference", "native", "--candidate", "spacy"}, `unknown anonymiser.detector "spacy"`},
		"combined, no url": {[]string{dir, "--candidate", "combined", "--reference", "native"}, "--presidio-url"},
		"nothing readable": {[]string{filepath.Join(dir, "c.bin"), "--presidio-url", "http://127.0.0.1:1"}, "no file could be read"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runCLIWith(t, "", append([]string{"compare-detectors"}, c.args...)...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// presidioServer answers Presidio's /analyze, finding the given names as
// PERSON, rune offsets as Presidio gives them.
func presidioServer(t *testing.T, names ...string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		type result struct {
			EntityType string  `json:"entity_type"`
			Start      int     `json:"start"`
			End        int     `json:"end"`
			Score      float64 `json:"score"`
		}
		out := []result{}
		for _, n := range names {
			if i := strings.Index(req.Text, n); i >= 0 {
				start := utf8.RuneCountInString(req.Text[:i])
				out = append(out, result{"PERSON", start, start + utf8.RuneCountInString(n), 0.9})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Any two detectors compare: combined finds what Presidio finds, and more.
func TestCompareCombinedWithPresidio(t *testing.T) {
	hermetic(t)
	url := presidioServer(t, "Ottoline Vancliff")
	out, errOut, err := runCLIWith(t, "", "compare-detectors", compareFiles(t), "--presidio-url", url, "--candidate", "combined", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	var c struct {
		Reference, Candidate string
		Entities             map[string]struct {
			Both          int `json:"both"`
			ReferenceOnly int `json:"reference_only"`
			CandidateOnly int `json:"candidate_only"`
		}
	}
	if err := json.Unmarshal([]byte(out), &c); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := c.Entities["PERSON"]
	if c.Reference != "presidio" || c.Candidate != "combined" || p.Both != 1 || p.ReferenceOnly != 0 || p.CandidateOnly == 0 {
		t.Errorf("comparison = %+v", c)
	}
}

// TestCompareDetectorsSaysWhereTextGoes checks the Presidio notice (host
// only) and that a charset, which the file's sender wrote, is named only
// with --show.
func TestCompareDetectorsSaysWhereTextGoes(t *testing.T) {
	hermetic(t)
	compareReference = anonymisetest.Detector{Names: []string{"Priya Okonkwo"}}
	t.Cleanup(func() { compareReference = nil })
	dir := compareFiles(t)
	sjis := "From: a@b.example\r\nTo: c@d.example\r\nContent-Type: text/plain; charset=x-sender-secret\r\n\r\nhi\r\n"
	if err := os.WriteFile(filepath.Join(dir, "d.eml"), []byte(sjis), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRESIDIO_URL", "http://user:pw@127.0.0.1:1/analyzer")

	_, errOut, err := runCLIWith(t, "", "compare-detectors", dir, "--candidate", "combined", "--reference", "native")
	if err == nil {
		t.Fatal("no error from a Presidio that is not there")
	}
	if !strings.Contains(errOut, "sending the files' text to Presidio at http://127.0.0.1:1 ") || strings.Contains(errOut, "pw") || strings.Contains(errOut, "analyzer") {
		t.Errorf("stderr = %q", errOut)
	}

	t.Setenv("PRESIDIO_URL", "")
	_, errOut, err = runCLIWith(t, "", "compare-detectors", dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if strings.Contains(errOut, "x-sender-secret") || !strings.Contains(errOut, "d.eml: unsupported charset (--show names it)") {
		t.Errorf("stderr = %q", errOut)
	}
	if strings.Contains(errOut, "Presidio at") {
		t.Errorf("notice without a URL: %q", errOut)
	}
	_, errOut, err = runCLIWith(t, "", "compare-detectors", dir, "--show")
	if err != nil || !strings.Contains(errOut, "x-sender-secret") {
		t.Errorf("err = %v, stderr = %q", err, errOut)
	}
}
