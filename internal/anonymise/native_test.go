package anonymise

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNewDetector(t *testing.T) {
	for _, c := range []struct {
		kind, url string
		want      any // a detector type, or "" for an error naming the setting
	}{
		{"", "", Native{}},
		{"", "http://x", &Presidio{}},
		{"native", "", Native{}},
		{"presidio", "http://x", &Presidio{}},
		{"native", "http://x", ""},
		{"presidio", "", ""},
		{"combined", "http://x", Combined{}},
		{"combined", "", ""},
		{"spacy", "", ""},
		{"Native", "", ""},
	} {
		d, err := NewDetector(c.kind, c.url)
		if c.want == "" {
			if err == nil || !strings.Contains(err.Error(), "anonymiser.") {
				t.Errorf("%q %q: err = %v", c.kind, c.url, err)
			}
			continue
		}
		if err != nil || reflect.TypeOf(d) != reflect.TypeOf(c.want) {
			t.Errorf("%q %q = %T, %v", c.kind, c.url, d, err)
		}
		if p, ok := d.(*Presidio); ok && p.URL != c.url {
			t.Errorf("presidio URL = %q", p.URL)
		}
		if cd, ok := d.(Combined); ok {
			if p, ok := cd.External.(*Presidio); !ok || p.URL != c.url {
				t.Errorf("combined external = %#v", cd.External)
			}
		}
	}
}

func TestNativeFindsKnownNames(t *testing.T) {
	// "Ottoline" is in no list: only the known names find it, in any case.
	text := "Please ask Ottoline, and ottoline's team."
	spans, err := Native{}.Detect(ctx, text, []string{"Ottoline"}, 0.5)
	got := map[string]bool{}
	for _, s := range spans {
		got[text[s.Start:s.End]] = s.Entity == EntityPerson
	}
	if err != nil || !reflect.DeepEqual(got, map[string]bool{"Ottoline": true, "ottoline": true}) {
		t.Errorf("spans = %v, %v", got, err)
	}
	if spans, _ := (Native{}).Detect(ctx, text, nil, 0.5); len(spans) != 0 {
		t.Errorf("without known names = %v", spans)
	}
}

func TestValidCard(t *testing.T) {
	for v, want := range map[string]bool{
		"4111 1111 1111 1111":  true,  // Visa test number, in fours
		"4111-1111-1111-1111":  true,  // hyphens
		"4111111111111111":     true,  // together
		"5555555555554444":     true,  // Mastercard
		"3782 822463 10005":    true,  // Amex, 4 6 5
		"378282246310005":      true,  // Amex together
		"6011111111111117":     true,  // Discover
		"4111 1111 1111 1112":  false, // check digit wrong
		"1111 1111 1111 1117":  false, // starts with 1
		"0000 0000 0000 0000":  false, // all the same
		"4111 111 1111 11111":  false, // not a card's grouping
		"411111111111":         false, // 12 digits
		"41111111111111111111": false, // 20 digits
	} {
		if got := validCard(v); got != want {
			t.Errorf("validCard(%q) = %v", v, got)
		}
	}
}

func TestValidIBAN(t *testing.T) {
	for v, want := range map[string]bool{
		"GB82 WEST 1234 5698 7654 32":       true,
		"GB82WEST12345698765432":            true,
		"DE89 3704 0044 0532 0130 00":       true,
		"FR14 2004 1010 0505 0001 3M02 606": true,
		"GB82 WEST 1234 5698 7654 33":       false, // check fails
		"GB82 WEST":                         false, // too short
		"gb82 west 1234 5698 7654 32":       false, // lower case
	} {
		if got := validIBAN(v); got != want {
			t.Errorf("validIBAN(%q) = %v", v, got)
		}
	}
}

func TestIPSpans(t *testing.T) {
	for text, want := range map[string][]string{
		"from 10.0.0.1 to 192.168.1.254.":               {"10.0.0.1", "192.168.1.254"},
		"10.0.0.1 10.0.0.2":                             {"10.0.0.1", "10.0.0.2"},
		"(203.0.113.9),192.0.2.44;":                     {"203.0.113.9", "192.0.2.44"},
		"http://10.1.2.3:8080/x":                        {"10.1.2.3"},
		"version 1.2.3.4.5 and v1.2.3.4":                nil,
		"999.1.1.1 and 1.2.3.400 and 01.2.3.4":          nil,
		"12345.6.7.8":                                   nil,
		"host 2001:db8::1 and fe80::a1b2:3c4d:1":        {"2001:db8::1", "fe80::a1b2:3c4d:1"},
		"[2001:0db8:85a3:0000:0000:8a2e:0370:7334]":     {"2001:0db8:85a3:0000:0000:8a2e:0370:7334"},
		"at 12:30:45, mac 00:1a:2b:3c:4d:5e, ::":        nil,
		"std::vector and a::b::c":                       nil,
		"a::b alone, and ::1":                           nil,
		"see clause 3.1.2.1 and 1.2.3.4":                nil,
		"server\u00a010.0.0.1 and \u201c10.0.0.2\u201d": {"10.0.0.1", "10.0.0.2"},
		"Éé10.0.0.3 is part of a word":                  nil,
		"[IPv6:2001:db8::1] and ip6:2001:db8::/32":      {"2001:db8::1", "2001:db8::"},
		"host 2001:db8::1: down":                        {"2001:db8::1"},
		"v6:2001:db8::1":                                nil,
		"xipv6:2001:db8::1":                             nil,
		"src=10.0.0.1-10.0.0.50 ok":                     {"10.0.0.1", "10.0.0.50"},
	} {
		var got []string
		for _, s := range ipSpans(text) {
			if s.Entity != EntityIP {
				t.Errorf("entity = %s", s.Entity)
			}
			got = append(got, text[s.Start:s.End])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ipSpans(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestCardSpans(t *testing.T) {
	for text, want := range map[string][]string{
		"Card 4111 1111 1111 1111 12/27 CVV 123": {"4111 1111 1111 1111"},
		"4111-1111-1111-1111-99":                 {"4111-1111-1111-1111"},
		"ref 4111 1111 1111 1112 1":              nil,
		"4111111111111111, 5555555555554444":     {"4111111111111111", "5555555555554444"},
		"4111 1111 1111 1111 1 2 3 4 5 6 7 8":    {"4111 1111 1111 1111"},
		"4111 1111 1111 1111 123":                {"4111 1111 1111 1111"},
		"3782 822463 10005 and 3782 822463 1000": {"3782 822463 10005"},
		// A card can start at any group of a run.
		"1 4111 1111 1111 1111":                   {"4111 1111 1111 1111"},
		"Order 88213 4111 1111 1111 1111":         {"4111 1111 1111 1111"},
		"Order 88213 4111111111111111 paid":       {"4111111111111111"},
		"12 3782 822463 10005 34":                 {"3782 822463 10005"},
		"4111 1111 1111 1111 5555 5555 5555 4444": {"4111 1111 1111 1111", "5555 5555 5555 4444"},
		"1234 5678 9012 3456 7890":                nil,
		// A window over the number before a card passes by chance: the
		// overlapping windows make one span.
		"Order: 6107 5017 8567 4111 1111 1111 1111": {"5017 8567 4111 1111 1111 1111"},
		"4111 1111 1111 1111-ref":                   {"4111 1111 1111 1111"},
	} {
		var got []string
		for _, s := range cardSpans(text) {
			got = append(got, text[s.Start:s.End])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("cardSpans(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestIBANSpans(t *testing.T) {
	for text, want := range map[string][]string{
		"IBAN BE68 5390 0754 7034 EUR":        {"BE68 5390 0754 7034"},
		"ES91 2100 0418 4502 0005 1332 BIC":   {"ES91 2100 0418 4502 0005 1332"},
		"BE68539007547034 EUR":                {"BE68539007547034"},
		"GB82 WEST 1234 5698 7654 32, thanks": {"GB82 WEST 1234 5698 7654 32"},
		"GB82 WEST 1234 5698 7654 33":         nil,
	} {
		var got []string
		for _, s := range ibanSpans(text) {
			got = append(got, text[s.Start:s.End])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ibanSpans(%q) = %q, want %q", text, got, want)
		}
	}
}

// The new recognisers run with the rest of the patterns, so every detector
// gets them.
func TestPatternsFindCardsIBANsAndIPs(t *testing.T) {
	text := "Card 4111 1111 1111 1111, IBAN GB82 WEST 1234 5698 7654 32, from 10.0.0.1. Order 4111 1111 1111 1112."
	got := map[string]string{}
	for _, s := range patternSpans(text) {
		got[text[s.Start:s.End]] = s.Entity
	}
	for v, e := range map[string]string{
		"4111 1111 1111 1111":         EntityCreditCard,
		"GB82 WEST 1234 5698 7654 32": EntityIBAN,
		"10.0.0.1":                    EntityIP,
	} {
		if got[v] != e {
			t.Errorf("%q = %q, want %s (all: %v)", v, got[v], e, got)
		}
	}
	if e, ok := got["4111 1111 1111 1112"]; ok {
		t.Errorf("failed Luhn check found as %s", e)
	}
}

func TestDetectorName(t *testing.T) {
	for want, d := range map[string]Detector{
		"native": Native{}, "presidio": NewPresidio("http://x"), "none": nil,
		"combined": Combined{External: NewPresidio("http://x")},
	} {
		if got := DetectorName(d); got != want {
			t.Errorf("DetectorName(%T) = %q", d, got)
		}
	}
	if got := DetectorName(PatternsOnly{}); got != "native" {
		t.Errorf("patterns only = %q", got)
	}
	type other struct{ Native }
	if got := DetectorName(other{}); !strings.Contains(got, "other") {
		t.Errorf("other = %q", got)
	}
}

// Combined takes what either detector finds, and fails when the external
// one does.
func TestCombined(t *testing.T) {
	text := "Hi Sarah,\nPlease ask Ottoline whether 10.0.0.1 is up."
	c := Combined{External: wordDetector{names: []string{"Ottoline"}}}
	spans, err := c.Detect(ctx, text, nil, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range spans {
		got[text[s.Start:s.End]] = true
	}
	// Sarah from the native greeting cue, Ottoline from the external one.
	if !got["Sarah"] || !got["Ottoline"] {
		t.Errorf("spans = %v", got)
	}
	boom := errors.New("boom")
	if _, err := (Combined{External: failingDetector{err: boom}}).Detect(ctx, text, nil, 0.5); !errors.Is(err, boom) {
		t.Errorf("external failure = %v", err)
	}
}

// The number scanners take time in step with the text, whatever it holds:
// long runs of digit groups ("1234 1234 …", a spreadsheet column) and of
// failing IPv6 candidates ("::x::x…") once took time growing with the
// square of their length, about a minute for 200 KB.
func TestNumberScannersAreLinear(t *testing.T) {
	for name, text := range map[string]string{
		"digit groups":    strings.Repeat("1234 ", 40_000),
		"single digits":   strings.Repeat("1 ", 100_000),
		"ipv6 candidates": strings.Repeat("::x", 70_000),
		"ipv6 after text": strings.Repeat("a", 200_000) + strings.Repeat(" ::1", 1000),
	} {
		start := time.Now()
		extraSpans(text)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: %d bytes took %v", name, len(text), d)
		}
	}
}
