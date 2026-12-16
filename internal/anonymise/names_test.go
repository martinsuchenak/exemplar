package anonymise

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// found returns the distinct names nameSpans finds in text, sorted.
func foundNames(t *testing.T, text string) []string {
	t.Helper()
	seen := map[string]bool{}
	for _, s := range nameSpans(text) {
		if s.Entity != EntityPerson || s.Start < 0 || s.End > len(text) || s.Start >= s.End {
			t.Fatalf("bad span %+v in %q", s, text)
		}
		seen[text[s.Start:s.End]] = true
	}
	var out []string
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func TestNameSpans(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		// Cues.
		{"title", "Please call Mr Lane or Dr. Priya Okonkwo today.", []string{"Lane", "Priya Okonkwo"}},
		{"greeting", "Hi Sarah,\nThe report is attached.", []string{"Sarah"}},
		{"greeting with a common name", "Hi Will,\nsee below.", []string{"Will"}},
		{"greeting with a title", "Dear Ms Vancliff,\nThank you.", []string{"Vancliff"}},
		{"greeting with a middle initial", "Dear Sarah J. Vancliff,\nThank you.", []string{"Sarah J. Vancliff"}},
		{"greeting with two initials", "Hi Ottoline J. K. Shah,\nok", []string{"Ottoline J. K. Shah"}},
		{"greeting, two words", "Hello Ottoline Shah!", []string{"Ottoline Shah"}},
		// Sign-offs need a list word on the line ("Vancliff" is in no
		// list, "Okonkwo" neither, "Shah" is a surname).
		{"sign-off", "Talk soon.\n\nKind regards,\nOttoline Shah\nAccounts", []string{"Ottoline Shah"}},
		{"sign-off without a list word", "Kind regards,\nOttoline Vancliff", nil},
		// Headers take names in no list at all.
		{"reply header", "On Mon, 3 Feb 2025 at 10:02, Ottoline Vancliff <o@x.example> wrote:\n> hi", []string{"Ottoline Vancliff"}},
		{"reply header alone", "Ottoline Vancliff <o@x.example> wrote:", []string{"Ottoline Vancliff"}},
		{"forward header", "-----Original Message-----\nFrom: Ottoline Vancliff [mailto:r@x.example]\nSent: Monday", []string{"Ottoline Vancliff"}},
		{"several recipients", "To: Ottoline Vancliff <o@x.example>; Rufus Tallow <r@x.example>", []string{"Ottoline Vancliff", "Rufus Tallow"}},
		{"surname first", "From: Vancliff, Ottoline <o@x.example>\nSent: Monday", []string{"Vancliff, Ottoline"}},
		{"surname first, quoted", "From: \"Okonkwo, Chidi J.\" <c@x.example>", []string{"Okonkwo, Chidi J"}},
		// Without an address, a list word must vouch for it: two
		// capitalised words around a comma are as often a place.
		{"surname first, no address", "From: Okonkwo, Sarah\nSent: Monday", []string{"Okonkwo, Sarah", "Sarah"}},
		{"surname first, no address or list word", "From: Vancliff, Ottoline\nSent: Monday", nil},
		{"surname first, several", "Cc: Okonkwo, Sarah; Tallow, Rufus <r@x.example>", []string{"Okonkwo, Sarah", "Sarah", "Tallow, Rufus"}},
		{"places and departments", "From: Sydney, Australia\nTo: Human, Resources\nCc: Melbourne, Victoria\n\nSydney is where we met.", nil},
		{"unvouched surname first not learned", "From: Okonkwo, Sarah\n\nOkonkwo agreed.", []string{"Okonkwo, Sarah", "Sarah"}},
		// Mail bodies end lines in CRLF.
		{"header CRLF", "-----Original Message-----\r\nFrom: Ottoline Vancliff\r\nSent: Monday\r\n", []string{"Ottoline Vancliff"}},
		{"surname first CRLF", "From: Okonkwo, Sarah\r\nSent: Monday\r\n", []string{"Okonkwo, Sarah", "Sarah"}},
		{"more header kinds", "Reply-To: Ottoline Vancliff <o@x.example>\r\nBcc: Rufus Tallow <r@x.example>\r\nSender: Petra Quill <p@x.example>\r\nResent-From: Ida Marlow <i@x.example>\r\n", []string{"Ida Marlow", "Ottoline Vancliff", "Petra Quill", "Rufus Tallow"}},
		{"recipients split at commas", "To: Ottoline Vancliff <o@x.example>, Rufus Tallow <r@x.example>", []string{"Ottoline Vancliff", "Rufus Tallow"}},
		{"surname first learned", "From: Vancliff, Ottoline <o@x.example>\n\nOttoline agreed.", []string{"Ottoline", "Vancliff, Ottoline"}},
		// Brackets without an "@" are not an address.
		{"place with a country code", "From: Sydney, Australia (AU)\n\nWe ship from Sydney.", nil},
		{"one word with a code", "From: Sydney (AU)\n\nWe ship from Sydney.", nil},
		{"name with a department", "From: Sarah Okonkwo (Sales)\nSent: Monday", []string{"Sarah Okonkwo"}},
		{"unlisted name with a department", "From: Ottoline Vancliff (Sales)\n\nVancliff agreed.", []string{"Ottoline Vancliff", "Vancliff"}},
		{"folded names with brackets", "To: Ottoline Vancliff (Sales),\n Rufus Tallow (AU)\nSubject: hi\n", []string{"Ottoline Vancliff", "Rufus Tallow"}},
		// Display names with no addresses, split at their commas.
		{"names split at commas", "To: Ottoline Vancliff, Rufus Tallow\n\nTallow agreed.", []string{"Ottoline Vancliff", "Rufus Tallow", "Tallow"}},
		{"three names", "Cc: Ottoline Vancliff, Rufus Tallow, Ida Marlow\n", []string{"Ida Marlow", "Ottoline Vancliff", "Rufus Tallow"}},
		{"surname first not split", "From: Okonkwo, Sarah J.\nSent: Monday", []string{"Okonkwo, Sarah J", "Sarah"}},
		{"name with an address in brackets", "From: Ottoline Vancliff (o@x.example)\nSent: Monday", []string{"Ottoline Vancliff"}},
		{"surname first, address in brackets", "From: Vancliff, Ottoline (o@x.example)", []string{"Vancliff, Ottoline"}},
		// A bare address ends its part at a comma too, and folded lines
		// belong to the header.
		{"after a bare address", "To: noreply@acme.example, Rufus Tallow <r@x.example>", []string{"Rufus Tallow"}},
		{"between bare addresses", "Cc: a@x.example, Ida Marlow <i@x.example>, b@x.example", []string{"Ida Marlow"}},
		{"folded header", "To: Ottoline Vancliff <o@x.example>,\r\n Rufus Tallow <r@x.example>\r\nSubject: hi\r\n", []string{"Ottoline Vancliff", "Rufus Tallow"}},
		{"folded with a tab", "Cc: a@x.example,\n\tIda Marlow <i@x.example>\n", []string{"Ida Marlow"}},
		{"header name learned", "From: Ottoline Vancliff <o@x.example>\n\nVancliff agreed.", []string{"Ottoline Vancliff", "Vancliff"}},
		// Lists.
		{"given and any surname", "I spoke to Sarah Okonkwo about it.", []string{"Sarah Okonkwo"}},
		{"unknown given and known surname", "Ask Ottoline Shah first.", []string{"Ottoline Shah"}},
		{"given alone", "Thanks for the update. Priya will send it.", []string{"Priya"}},
		{"middle initial", "Signed by Sarah J. Lane yesterday.", []string{"Sarah J. Lane"}},
		{"three words", "Meet Mary Anne Fitzgerald there.", []string{"Mary Anne Fitzgerald"}},
		{"apostrophe and hyphen", "From Sean O'Brien and Aroha Walker-Ross.", []string{"Aroha Walker-Ross", "Sean O'Brien"}},
		{"learned", "Sarah Okonkwo called. Okonkwo said the meter is fine.", []string{"Okonkwo", "Sarah Okonkwo"}},
		{"learned common word mid-sentence", "Sarah Lane called, and Lane said so.", []string{"Lane", "Sarah Lane"}},
		{"learned common word at a sentence start", "Sarah Lane called. Lane closures too.", []string{"Sarah Lane"}},
		{"surname rule teaches only list words", "Ask Ottoline Shah, then Ottoline.", []string{"Ottoline Shah", "Shah"}[:1]},
		{"common name with a surname", "Will Turner phoned.", []string{"Will Turner"}},
		// What is not a name.
		{"common words", "Will you send it in May? Grace period ends in June.", nil},
		{"place", "Victoria Police and Georgia are not people.", nil},
		{"street", "Deliver to Thomas Street by noon.", nil},
		{"organisation", "Grace Hospital and Jackson Holdings replied.", nil},
		{"never a name after a greeting", "Hi team,\nDear Sir,\nHello all", nil},
		{"sentence start before a surname", "Contact Shah. Call Lee.", nil},
		{"lower case", "sarah lane and priya are lower case here", nil},
		{"embedded", "sarah.lane@x.example, Sarah.Lane@x.example and /home/Sarah/x and Sarah_Lane", nil},
		{"capitals", "SARAH LANE is read again title-cased by the engine", nil},
		{"sign-off then a sentence", "Thanks,\nThe Accounts Team will reply.", nil},
		{"sign-off then a company", "Regards\nAcme Holdings", nil},
		{"reply header from a list", "Accounts Team <a@x.example> wrote:", nil},
		// The review's false positives.
		{"header phrase", "From: The Board\n\nThe meeting is at 3. The end.", nil},
		{"header lower case", "To: whom it may concern\nfrom: head office\nHead Office said so.", nil},
		{"table headings", "| Unit Price | Total Price |\ncheck the Sale Price and the Purchase Price. See Paris Hall today.", nil},
		{"columns", "Sarah Lane  Senior Engineer\nPriya\tAccounts", []string{"Priya", "Sarah Lane"}},
		{"long run", "Sarah Lane Senior Engineer said hi", []string{"Sarah Lane"}},
		{"greeting words", "Morning Tea is at 10. Afternoon Session follows.\nThanks Again for coming.\nDear Project Manager,\nDear Colleague,\nDear Client,", nil},
		{"sign-off then a heading", "Thanks\nAction Items\n\nThanks,\nFinance\nFinance will pay.", nil},
		// Accents and hyphens.
		{"accents", "Met José Álvarez and Zoë Ng.", []string{"José Álvarez", "Zoë Ng"}},
		{"hyphenated surname", "Please ask Ottoline Shah-Patel.", []string{"Ottoline Shah-Patel"}},
		{"empty", "", nil},
		{"no letters", "12 34 -- ...", nil},
	} {
		if got := foundNames(t, c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q gives %q, want %q", c.name, c.text, got, c.want)
		}
	}
}

// Every name word in the lists is a single word with no space: the finder
// matches words one at a time, and "de vries" would never match.
func TestNameListsAreWords(t *testing.T) {
	l := lists()
	for name, m := range map[string]map[string]bool{"given": l.given, "surname": l.surname, "common": l.common, "never": l.never, "org": l.org} {
		if len(m) < 10 {
			t.Errorf("%s list has %d words", name, len(m))
		}
		for w := range m {
			if ws := nameWords(w); len(ws) != 1 || w[ws[0].start:ws[0].end] != w {
				t.Errorf("%s list holds %q, not one word", name, w)
			}
		}
	}
}

func FuzzNameSpans(f *testing.F) {
	for _, s := range []string{"Hi Sarah,\nKind regards,\nPetra", "Mr. J. Lane", "From: \"Ann Lee\" <a@b>", "é́ Ann", "Ann-", "O'"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, s := range nameSpans(text) {
			if s.Start < 0 || s.End > len(text) || s.Start >= s.End {
				t.Fatalf("bad span %+v in %q", s, text)
			}
		}
	})
}

// The learned pass is one sweep: a large text costs no more per byte than
// a small one.
func BenchmarkNameSpans(b *testing.B) {
	block := "Hi Sarah,\nPriya Okonkwo and Mr Lane met Ottoline Shah at 12 Thomas Street. Okonkwo agreed; Lane did not.\nKind regards,\nDaniel Whitcombe\n\n"
	for _, size := range []int{1 << 10, 1 << 20} {
		text := strings.Repeat(block, size/len(block)+1)
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			b.SetBytes(int64(len(text)))
			for b.Loop() {
				nameSpans(text)
			}
		})
	}
}
