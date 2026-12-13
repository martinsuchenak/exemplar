package anonymise

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// leftovers counts the originals still in text, an anonymised file's text:
// each standing with no letter or digit beside it ("Lane" in
// "Lane-2024.pdf", "vancliff" in "vancliff_budget.xlsx", "0412 345 678" in
// "INC-0412 345 678"), in any case, or for exact (a one-word name, replaced
// only as written) as written or in capitals. A place inside one of fakes
// does not count: "A$5" in the fake "A$5,713". An original that is also one
// of the fakes is never counted, since where it stands cannot tell which it
// is.
//
// Each value is looked for only where its rarest run of letters and digits
// stands (see runIndex), so a file of many values costs about one pass per
// value's few places, not one per value over the whole text.
func leftovers(text string, originals, fakes []string, exact map[string]bool) int {
	lower := foldSameLength(text)
	folded := newRunIndex(lower)
	written := newRunIndex(text)

	var covers [][2]int
	for _, f := range fakes {
		f = foldSameLength(f)
		for _, at := range folded.places(f) {
			covers = append(covers, [2]int{at, at + len(f)})
		}
	}
	sort.Slice(covers, func(i, j int) bool { return covers[i][0] < covers[j][0] })
	// reach[i] is the furthest end of covers[0..i], so the cover starting
	// at or before a place that reaches furthest is found by one search.
	reach := make([]int, len(covers))
	for i, c := range covers {
		reach[i] = c[1]
		if i > 0 && reach[i-1] > c[1] {
			reach[i] = reach[i-1]
		}
	}
	covered := func(start, end int) bool {
		i := sort.Search(len(covers), func(i int) bool { return covers[i][0] > start }) - 1
		return i >= 0 && reach[i] >= end
	}

	isFake := map[string]bool{}
	for _, f := range fakes {
		isFake[foldSameLength(f)] = true
	}
	count := 0
	seen := map[string]bool{}
	for _, o := range originals {
		key := foldSameLength(o)
		if exact[o] {
			key = o
		}
		if o == "" || seen[key] || isFake[foldSameLength(o)] {
			continue
		}
		seen[key] = true
		var places []int
		if exact[o] {
			places = append(written.places(o), written.places(strings.ToUpper(o))...)
		} else {
			places = folded.places(key)
		}
		for _, at := range places {
			if !covered(at, at+len(key)) {
				count++
				break
			}
		}
	}
	return count
}

// foldSameLength lower-cases s rune by rune, keeping a rune whose lower
// case takes a different number of bytes, so offsets in the result are
// offsets in s.
func foldSameLength(s string) string {
	return strings.Map(func(r rune) rune {
		if l := unicode.ToLower(r); utf8.RuneLen(l) == utf8.RuneLen(r) {
			return l
		}
		return r
	}, s)
}

// isAlnum: a letter, mark or digit, which nothing replaced may stand next
// to (as textswap's loose matching).
func isAlnum(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)
}

// runIndex finds where values stand in a text with no letter or digit
// beside them, without scanning all of it for each: it indexes where each
// run of letters and digits starts, and looks for a value only where its
// rarest run stands. A value so bounded starts and ends its runs where the
// text's do, so this finds every such place.
type runIndex struct {
	text string
	at   map[string][]int
}

func newRunIndex(text string) runIndex {
	x := runIndex{text: text, at: map[string][]int{}}
	for _, r := range alnumRuns(text) {
		w := text[r[0]:r[1]]
		x.at[w] = append(x.at[w], r[0])
	}
	return x
}

// places returns where v stands in the text with no letter or digit
// beside it.
func (x runIndex) places(v string) []int {
	if v == "" {
		return nil
	}
	runs := alnumRuns(v)
	var out []int
	if len(runs) == 0 {
		for i := 0; ; {
			j := strings.Index(x.text[i:], v)
			if j < 0 {
				return out
			}
			if x.bounded(i+j, i+j+len(v)) {
				out = append(out, i+j)
			}
			i += j + 1
		}
	}
	var rarest []int
	offset := 0
	for i, r := range runs {
		at, ok := x.at[v[r[0]:r[1]]]
		if !ok {
			return nil
		}
		if i == 0 || len(at) < len(rarest) {
			rarest, offset = at, r[0]
		}
	}
	for _, p := range rarest {
		start := p - offset
		if start >= 0 && start+len(v) <= len(x.text) && x.text[start:start+len(v)] == v && x.bounded(start, start+len(v)) {
			out = append(out, start)
		}
	}
	return out
}

func (x runIndex) bounded(start, end int) bool {
	r1, _ := utf8.DecodeLastRuneInString(x.text[:start])
	r2, _ := utf8.DecodeRuneInString(x.text[end:])
	return (start == 0 || !isAlnum(r1)) && (end == len(x.text) || !isAlnum(r2))
}

// alnumRuns returns the byte spans of s's runs of letters, marks and digits.
func alnumRuns(s string) [][2]int {
	var out [][2]int
	start := -1
	for i, r := range s {
		switch a := isAlnum(r); {
		case a && start < 0:
			start = i
		case !a && start >= 0:
			out = append(out, [2]int{start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(s)})
	}
	return out
}
