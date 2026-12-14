package anonymise

import (
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The recognisers here need more than a regular expression and a check of
// the match: a card number can be followed by more digits (an expiry date),
// an IBAN by a word the pattern took for its last group, and an IP address
// is only one when nothing that belongs to a word or number stands beside
// it. They run with the other Go patterns, whatever the detector.

// extraSpans finds card numbers, IBANs and IP addresses.
func extraSpans(text string) []Span {
	spans := cardSpans(text)
	spans = append(spans, ibanSpans(text)...)
	return append(spans, ipSpans(text)...)
}

// cardSpans finds payment card numbers in runs of digits. A card can start
// at any group of a run ("Order 88213 4111 1111 1111 1111") and be followed
// by more digits ("4111 1111 1111 1111 12/27"), so each group is tried as a
// start, with the longest card shape first: five groups, then four, three,
// and one (13 to 19 digits together); no shape has two. Windows that
// overlap are merged into one span: a window over a reference number and
// the head of a card can pass the check by chance, and taking it alone
// would leave the card's other groups ("6107 5017 8567 4111 1111 1111
// 1111"), so the number beside a card is replaced with it instead. Each
// start costs at most four checks of at most 23 characters, so a run costs
// time in step with its length (a spreadsheet column of "1234 1234 …"
// would otherwise take time growing with the square of its length).
func cardSpans(text string) []Span {
	var spans []Span
	for _, m := range digitRun.FindAllStringIndex(text, -1) {
		run := text[m[0]:m[1]]
		// starts[g] and ends[g] are where group g begins and ends.
		var starts, ends []int
		start := 0
		for i := 0; i <= len(run); i++ {
			if i == len(run) || run[i] == ' ' || run[i] == '-' {
				starts, ends = append(starts, start), append(ends, i)
				start = i + 1
			}
		}
		from, to := -1, -1 // the groups of the span being merged
		emit := func() {
			if from >= 0 {
				spans = append(spans, Span{Start: m[0] + starts[from], End: m[0] + ends[to-1], Entity: EntityCreditCard})
			}
		}
		for g := range starts {
			if k := cardAt(run, starts, ends, g); k > 0 {
				if from >= 0 && g < to {
					to = max(to, g+k)
					continue
				}
				emit()
				from, to = g, g+k
			}
		}
		emit()
	}
	return spans
}

// mergeNumberSpans joins number spans that overlap into one, of the type
// that wins (see priority): a phone pattern over a reference number and a
// card that shares a group with it ("6107 5017 8567" and "5017 8567 4111
// 1111 1111 1111") would otherwise be two values, and the replacer, taking
// the first at each place, would leave the rest of the card. Other spans
// pass as they are. Every span must lie inside the text.
func mergeNumberSpans(spans []Span) []Span {
	var nums, out []Span
	for _, s := range spans {
		if digitEntities[s.Entity] {
			nums = append(nums, s)
		} else {
			out = append(out, s)
		}
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i].Start < nums[j].Start })
	for i := 0; i < len(nums); {
		m := nums[i]
		for i++; i < len(nums) && nums[i].Start < m.End; i++ {
			m.End = max(m.End, nums[i].End)
			if priority[nums[i].Entity] > priority[m.Entity] {
				m.Entity = nums[i].Entity
			}
		}
		out = append(out, m)
	}
	return out
}

// cardAt returns how many groups of a run, from group g, make the longest
// card there (5, 4, 3 or 1), or 0 for none.
func cardAt(run string, starts, ends []int, g int) int {
	for _, k := range []int{5, 4, 3, 1} {
		if g+k > len(starts) {
			continue
		}
		if v := run[starts[g]:ends[g+k-1]]; len(v) <= 23 && validCard(v) {
			return k
		}
	}
	return 0
}

// tableCell is one cell of a table row: its column number and its value.
type tableCell struct {
	col   int
	value string
}

// cardRun is a card written a group per cell: cells first to first+n-1 of
// row row.
type cardRun struct {
	row, first, n int
	// card is the cells' values joined with spaces, as it was added.
	card string
}

// cardLabelRe is a word that names a payment card, in a table's label:
// "Card", "Cards", "Card number", "Cardholder", "Visa". A longer word that
// only starts with "card" ("Cardboard", "Cardiff") is not one.
var cardLabelRe = regexp.MustCompile(`(?i)\b(?:cards?|card ?holders?|visa|master ?cards?|amex|american express)\b`)

// maxLabel is how much of a cell is looked at for a card label: a heading
// is short, and a long cell read whole for every row would cost its length
// each time.
const maxLabel = 256

// isCardLabel reports whether a cell names a payment card.
func isCardLabel(v string) bool {
	if len(v) > maxLabel {
		v = v[:maxLabel]
	}
	return cardLabelRe.MatchString(v)
}

// cardRuns returns the cards written a group per cell in a table's rows
// ("4111", "1111", "1111", "1111"): three to five cells in adjacent
// columns, each of one to six digits, that make a card joined, in a table
// that names a card: in a cell before them in the same row or in any
// earlier row of the table (a title row may stand above the labels). A
// row with no cells ends a table (one sheet of a workbook from the next).
// Ordinary figures (a year beside four amounts) join into a valid card
// number about one row in ten, so without the label most tables of
// numbers would have some rewritten.
//
// Each cell is looked at for a label once, so a wide row costs its width.
func cardRuns(rows [][]tableCell) []cardRun {
	var out []cardRun
	named := false // a row before this one in the table names a card
	for r, row := range rows {
		if len(row) == 0 {
			named = false
			continue
		}
		// labelAt is the index of the row's first label cell, or len(row).
		labelAt := len(row)
		for i, c := range row {
			if isCardLabel(c.value) {
				labelAt = i
				break
			}
		}
		for g := 0; g < len(row); g++ {
			for _, k := range []int{5, 4, 3} {
				if g+k > len(row) {
					continue
				}
				cells := make([]string, k)
				adjacent := true
				for i := range k {
					cells[i] = strings.TrimSpace(row[g+i].value)
					if i > 0 && row[g+i].col != row[g+i-1].col+1 {
						adjacent = false
					}
				}
				card := strings.Join(cells, " ")
				if !adjacent || !allDigitCells(cells) || !validCard(card) || !named && labelAt >= g {
					continue
				}
				out = append(out, cardRun{row: r, first: g, n: k, card: card})
				g += k - 1
				break
			}
		}
		named = named || labelAt < len(row)
	}
	return out
}

// cellFakes cuts a card's fake into the lengths of the cells it was
// written in, or returns nil when the digits do not fit.
func cellFakes(run cardRun, fake string) []string {
	var digits []byte
	for i := 0; i < len(fake); i++ {
		if fake[i] >= '0' && fake[i] <= '9' {
			digits = append(digits, fake[i])
		}
	}
	groups := strings.Fields(run.card)
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		if len(digits) < len(g) {
			return nil
		}
		out = append(out, string(digits[:len(g)]))
		digits = digits[len(g):]
	}
	if len(digits) != 0 {
		return nil
	}
	return out
}

// allDigitCells reports whether every cell is one to six digits, the size
// of a card's group.
func allDigitCells(cells []string) bool {
	for _, c := range cells {
		if len(c) == 0 || len(c) > 6 {
			return false
		}
		for i := 0; i < len(c); i++ {
			if c[i] < '0' || c[i] > '9' {
				return false
			}
		}
	}
	return true
}

// validCard reports whether v is a payment card number as written (16
// digits in fours, Amex's 4 6 5, or 13 to 19 digits together) that starts
// like one (2 to 6) and whose Luhn check digit holds.
func validCard(v string) bool {
	digits, groups := digitGroups(v)
	together := len(groups) == 1 && groups[0] >= 13 && groups[0] <= 19
	if !together && !shaped(digits, groups, []int{4, 4, 4, 4}, []int{4, 4, 4, 4, 3}, []int{4, 6, 5}, []int{4, 6, 4}) {
		return false
	}
	if together && !shaped(digits, groups, groups) {
		return false
	}
	if digits[0] < 2 || digits[0] > 6 {
		return false
	}
	sum := 0
	for i := range digits {
		d := digits[len(digits)-1-i]
		if i%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

// ibanCandidate is a country code, two check digits and groups of letters
// and digits, together or in fours. It can take a word after the IBAN
// ("… 7034 EUR") as its last group, so ibanSpans drops groups from the end
// until the check holds.
var ibanCandidate = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,3})?\b`)

// ibanSpans finds IBANs whose ISO 13616 check holds.
func ibanSpans(text string) []Span {
	var spans []Span
	for _, m := range ibanCandidate.FindAllStringIndex(text, -1) {
		v := text[m[0]:m[1]]
		for {
			if validIBAN(v) {
				spans = append(spans, Span{Start: m[0], End: m[0] + len(v), Entity: EntityIBAN})
				break
			}
			i := strings.LastIndexByte(v, ' ')
			if i < 0 {
				break
			}
			v = v[:i]
		}
	}
	return spans
}

// validIBAN reports whether v (spaces aside) is 15 to 34 characters whose
// ISO 13616 check holds: the first four moved to the end, letters read as
// 10 to 35, the number is 1 modulo 97.
func validIBAN(v string) bool {
	s := strings.ReplaceAll(v, " ", "")
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	rem := 0
	for _, r := range s[4:] + s[:4] {
		switch {
		case r >= '0' && r <= '9':
			rem = (rem*10 + int(r-'0')) % 97
		case r >= 'A' && r <= 'Z':
			rem = (rem*100 + int(r-'A') + 10) % 97
		default:
			return false
		}
	}
	return rem == 1
}

// ipCandidates are runs that may be IP addresses: four numbers with dots
// between, and runs of hex digits holding at least two colons.
var (
	ipv4Candidate = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)
	ipv6Candidate = regexp.MustCompile(`(?i)[0-9a-f]*:[0-9a-f:]*:[0-9a-f:]*`)
	// ipv6Label is what comes before an address in mail headers and SPF
	// records ("[IPv6:2001:db8::1]", "ip6:2001:db8::/32"). It is matched
	// against the few bytes before the address only (see afterIPv6Label), so a
	// text of many failing candidates costs one short match each.
	ipv6Label = regexp.MustCompile(`(?i)\bip(?:v)?6:$`)
)

// ipSpans finds IPv4 and IPv6 addresses that stand alone: not a piece of a
// version number (1.2.3.4.5), a longer run of digits, or a word, in any
// script. A dot after an address ends a sentence unless a digit follows it.
// net/netip must read each as an address, which rules out octets over 255
// and times like 12:30:45. Four single digits (3.1.2.1) are a clause number
// far more often than an address, and so are not taken; nor is an IPv6
// address with no group of two or more characters (a::b, ::1).
func ipSpans(text string) []Span {
	var spans []Span
	for _, m := range ipv4Candidate.FindAllStringIndex(text, -1) {
		v := text[m[0]:m[1]]
		if len(v) == 7 || !standsAlone(text, m[0], m[1], false) {
			continue
		}
		if a, err := netip.ParseAddr(v); err == nil && a.Is4() {
			spans = append(spans, Span{Start: m[0], End: m[1], Entity: EntityIP})
		}
	}
	for _, m := range ipv6Candidate.FindAllStringIndex(text, -1) {
		start, end := m[0], m[1]
		// A colon after the address ends a phrase ("2001:db8::1: down")
		// unless the address ends in "::".
		for end-start > 2 && text[end-1] == ':' && text[end-2] != ':' {
			end--
		}
		if !standsAlone(text, start, end, true) {
			// "IPv6:2001:db8::1": the label's 6 starts the candidate.
			i := strings.IndexByte(text[start:end], ':')
			if i < 0 || !afterIPv6Label(text, start+i+1) {
				continue
			}
			start += i + 1
			// The label stands before it; what follows must still end it.
			if !standsAlone(text[start:], 0, end-start, true) {
				continue
			}
		}
		if v := text[start:end]; validIPv6(v) {
			spans = append(spans, Span{Start: start, End: end, Entity: EntityIP})
		}
	}
	return spans
}

// afterIPv6Label reports whether text[:end] ends in an IPv6 label. Only the last
// eight bytes are read: "ipv6:" and one byte before it for the word
// boundary fit, and a regexp anchored at the end alone would otherwise scan
// the whole text before each candidate.
func afterIPv6Label(text string, end int) bool {
	return ipv6Label.MatchString(text[max(0, end-8):end])
}

// validIPv6 reports whether v is an IPv6 address with a group of two or
// more characters.
func validIPv6(v string) bool {
	a, err := netip.ParseAddr(v)
	if err != nil || !a.Is6() {
		return false
	}
	for g := range strings.SplitSeq(v, ":") {
		if len(g) >= 2 {
			return true
		}
	}
	return false
}

// standsAlone reports whether text[start:end] has no letter, digit or
// underscore beside it, in any script, nor a dot before it; and, after it,
// no dot followed by a digit. With colons, a colon before it counts as part
// of the address too.
func standsAlone(text string, start, end int, colons bool) bool {
	if r, _ := utf8.DecodeLastRuneInString(text[:start]); start > 0 && (isWordRune(r) || r == '.' || colons && r == ':') {
		return false
	}
	if end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		// A colon after it is one the candidate left out: the end of a
		// phrase ("2001:db8::1: down").
		if isWordRune(r) {
			return false
		}
		if r == '.' && end+size < len(text) && unicode.IsDigit(rune(text[end+size])) {
			return false
		}
	}
	return true
}
