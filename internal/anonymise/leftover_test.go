package anonymise

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLeftovers(t *testing.T) {
	for name, c := range map[string]struct {
		text             string
		originals, fakes []string
		exact            map[string]bool
		want             int
	}{
		"beside a hyphen":      {"The drawings are in Lane-2024.pdf.", []string{"Lane"}, []string{"Fisher"}, nil, 1},
		"in an identifier":     {"vancliff_budget_2024.xlsx", []string{"Vancliff"}, []string{"Daniel"}, nil, 1},
		"inside a word":        {"Sent from Tallowmere", []string{"Tallow"}, []string{"Smith"}, nil, 0},
		"inside a fake":        {"The total was A$5,713.", []string{"A$5"}, []string{"A$5,713"}, nil, 0},
		"also outside a fake":  {"A$5,713 and A$5-ref", []string{"A$5"}, []string{"A$5,713"}, nil, 1},
		"gone":                 {"Kevin Doyle agreed.", []string{"Anna Brook", "Brook"}, []string{"Kevin Doyle", "Doyle"}, nil, 0},
		"an exact word":        {"The brook runs.", []string{"Brook"}, []string{"Doyle"}, map[string]bool{"Brook": true}, 0},
		"an exact name":        {"From the Brook and the BROOK.", []string{"Brook"}, []string{"Doyle"}, map[string]bool{"Brook": true}, 1},
		"also a fake":          {"Lee wrote.", []string{"Lee"}, []string{"Lee"}, nil, 0},
		"counted once":         {"Lane, Lane-2, lane_3", []string{"Lane", "lane", "LANE"}, []string{"Fisher", "fisher", "FISHER"}, nil, 1},
		"no letters or digits": {"a -- b", []string{"--"}, []string{"=="}, nil, 1},
		"a number":             {"ticket INC-0412 345 678", []string{"0412 345 678"}, []string{"0481 990 378"}, nil, 1},
	} {
		if got := leftovers([]string{c.text}, c.originals, c.fakes, c.exact); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// The count reads the output back, so a value the replacer left beside a
// hyphen or inside an identifier, or in a column cell as well as the
// labelled one, is counted wherever it was found.
func TestFifthScanCounts(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, data string
		unreplaced int
	}{
		{"staff.csv", "Name,Reference\nVancliff,vancliff-8891\n", 1},
		{"p.eml", "From: Sarah Lane <sarah.lane@acme-plumbing.com.au>\r\nSubject: Files\r\n\r\nThe drawings are in Lane-2024.pdf.\r\n", 1},
		{"n.eml", "From: \"Vancliff\" <ottoline@bundaberg-security.example>\r\nSubject: Budget\r\n\r\nThe figures are in vancliff_budget_2024.xlsx.\r\n", 1},
		{"ok.txt", "Please ask Ottoline Vancliff about it.\n", 0},
	} {
		out, err := e.Anonymise(context.Background(), File{Name: c.name, Data: []byte(c.data)})
		if err != nil {
			t.Fatal(err)
		}
		if out.Unreplaced != c.unreplaced {
			t.Errorf("%s: unreplaced %d, want %d\n%s", c.name, out.Unreplaced, c.unreplaced, out.Data)
		}
	}
}

// A number is the same number beside a hyphen, so it is replaced there too.
func TestNumbersBesideAHyphen(t *testing.T) {
	for text, gone := range map[string]string{
		"Call 0412 345 678, or see ticket INC-0412 345 678.\n":                       "0412 345 678",
		"Our ABN 51 824 753 556 is listed, and in the form: ABN 51 824 753 556-x.\n": "51 824 753 556",
		"BSB 062-000 is ours, and BSB 062-000-x in the form.\n":                      "062-000",
		"The total was $18,400.00, and $18,400.00-x in the ledger.\n":                "18,400.00",
	} {
		if out := anonymiseText(t, text); strings.Contains(out, gone) {
			t.Errorf("%q: %q", text, out)
		}
	}
}

// A place whose last word is a place word is no person, and a one-word name
// that is also a word is not replaced as the word.
func TestPlaceAndWordNames(t *testing.T) {
	region := "Katherine Region reported lower rainfall. The region covers a\nlarge area. Regional managers will meet in the Region Office on Friday.\n"
	if out := anonymiseText(t, region); out != region {
		t.Errorf("region: %q", out)
	}
	out := anonymiseText(t, "Anna Brook reviewed the file. The brook runs behind the depot. Storm water from the Brook flooded the yard.\n")
	if strings.Contains(out, "Anna Brook") || !strings.Contains(out, "The brook runs") {
		t.Errorf("brook: %q", out)
	}
}

// The count grows with the file, not with its square: a CSV of names reads
// back in about the time it takes to write.
func TestLeftoversScale(t *testing.T) {
	timeFor := func(n int) time.Duration {
		var text strings.Builder
		originals, fakes := make([]string, 0, 2*n), make([]string, 0, 2*n)
		for i := range n {
			fmt.Fprintf(&text, "Fake%d Person%d,Company%d\n", i, i, i)
			originals = append(originals, fmt.Sprintf("Real%d Name%d", i, i), fmt.Sprintf("Real%d Name%d\nOrig%d Ltd", i, i, i))
			fakes = append(fakes, fmt.Sprintf("Fake%d Person%d", i, i), fmt.Sprintf("Company%d", i))
		}
		start := time.Now()
		if got := leftovers([]string{text.String()}, originals, fakes, nil); got != 0 {
			t.Fatalf("leftovers = %d", got)
		}
		return time.Since(start)
	}
	small, large := timeFor(20000), timeFor(80000)
	// Four times the values: about four times the time, not sixteen.
	if large > 10*small+50*time.Millisecond {
		t.Errorf("20000 values took %v, 80000 took %v", small, large)
	}
}
