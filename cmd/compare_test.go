package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
