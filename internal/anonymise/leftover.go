package anonymise

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/martinsuchenak/exemplar/internal/textswap"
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
// value's few places, not one per value over the whole text. The texts are
// read one at a time, and only the runs of the values are indexed, so the
// memory held beyond a lower-cased copy of one text grows with the places
// the values stand, not with the text.
func leftovers(texts []string, originals, fakes []string, exact map[string]bool) int {
	isFake := map[string]bool{}
	foldedFakes := make([]string, 0, len(fakes))
	for _, f := range fakes {
		f = foldSameLength(f)
		isFake[f] = true
		foldedFakes = append(foldedFakes, f)
	}
	// One key per original to look for: folded, or as written for exact.
	type want struct {
		orig, key string
	}
	var wants []want
	var foldedValues, writtenValues []string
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
		wants = append(wants, want{o, key})
		if exact[o] {
			writtenValues = append(writtenValues, o, strings.ToUpper(o))
		} else {
			foldedValues = append(foldedValues, key)
		}
	}
	if len(wants) == 0 {
		return 0
	}
	foldedValues = append(foldedValues, foldedFakes...)

	left := map[string]bool{}
	for _, text := range texts {
		folded := newRunIndex(foldSameLength(text), foldedValues)
		var written runIndex
		if len(writtenValues) > 0 {
			written = newRunIndex(text, writtenValues)
		}

		var covers [][2]int
		for _, f := range foldedFakes {
			for _, at := range folded.places(f) {
				covers = append(covers, [2]int{at, at + len(f)})
			}
		}
		sort.Slice(covers, func(i, j int) bool { return covers[i][0] < covers[j][0] })
		// reach[i] is the furthest end of covers[0..i], so the cover
		// starting at or before a place that reaches furthest is found by
		// one search.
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

		for _, w := range wants {
			if left[w.key] {
				continue
			}
			var places []int
			if exact[w.orig] {
				places = append(written.places(w.orig), written.places(strings.ToUpper(w.orig))...)
			} else {
				places = folded.places(w.key)
			}
			for _, at := range places {
				if !covered(at, at+len(w.key)) {
					left[w.key] = true
					break
				}
			}
		}
	}
	return len(left)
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

// newRunIndex indexes the runs of text that are runs of values: the only
// ones places looks up.
func newRunIndex(text string, values []string) runIndex {
	needed := map[string]bool{}
	for _, v := range values {
		forRuns(v, func(start, end int) { needed[v[start:end]] = true })
	}
	x := runIndex{text: text, at: map[string][]int{}}
	forRuns(text, func(start, end int) {
		if w := text[start:end]; needed[w] {
			x.at[w] = append(x.at[w], start)
		}
	})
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
	first, _ := utf8.DecodeRuneInString(x.text[start:])
	last, _ := utf8.DecodeLastRuneInString(x.text[:end])
	return (start == 0 || !glued(r1, first)) && (end == len(x.text) || !glued(last, r2))
}

// glued: a and b are letters, marks or digits of one word (textswap.Joined;
// '_' is not one, so "vancliff" in "vancliff_budget" still counts).
func glued(a, b rune) bool { return textswap.Joined(a, b) }

// alnumRuns returns the byte spans of s's runs of letters, marks and
// digits (see forRuns).
func alnumRuns(s string) [][2]int {
	var out [][2]int
	forRuns(s, func(start, end int) { out = append(out, [2]int{start, end}) })
	return out
}

// forRuns calls fn with the byte span of each of s's runs of letters, marks
// and digits, split where textswap would see a word end (a Latin letter or
// digit beside a letter of another script).
func forRuns(s string, fn func(start, end int)) {
	start := -1
	var prev rune
	for i, r := range s {
		switch a := isAlnum(r); {
		case a && start < 0:
			start = i
		case a && !glued(prev, r):
			fn(start, i)
			start = i
		case !a && start >= 0:
			fn(start, i)
			start = -1
		}
		prev = r
	}
	if start >= 0 {
		fn(start, len(s))
	}
}
