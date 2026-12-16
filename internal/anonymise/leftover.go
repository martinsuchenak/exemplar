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
// value's few places, not one per value over the whole text. Everything
// about the values (their runs, which run each is filed under) is worked
// out once, and a text visits only the values filed under a run it holds,
// so a table of many short cells costs its length plus its matches, not
// cells times values. The texts are read one at a time, and only the runs
// of the values are indexed, so the memory held beyond a lower-cased copy
// of one text grows with the places the values stand, not with the text.
func leftovers(texts []string, originals, fakes []string, exact map[string]bool) int {
	isFake := map[string]bool{}
	var folded, written lookups
	for _, f := range fakes {
		f = foldSameLength(f)
		if !isFake[f] {
			isFake[f] = true
			folded.add(f, "", true)
		}
	}
	seen := map[string]bool{}
	wanted := 0
	for _, o := range originals {
		key := foldSameLength(o)
		if exact[o] {
			key = o
		}
		if o == "" || seen[key] || isFake[foldSameLength(o)] {
			continue
		}
		seen[key] = true
		wanted++
		if exact[o] {
			// A one-word name counts as written or in capitals.
			written.add(o, key, false)
			if u := strings.ToUpper(o); u != o {
				written.add(u, key, false)
			}
		} else {
			folded.add(key, key, false)
		}
	}
	if wanted == 0 {
		return 0
	}

	left := map[string]bool{}
	for _, text := range texts {
		fx := newRunIndex(foldSameLength(text), folded.needed)
		var covers [][2]int
		folded.each(fx, func(l lookup) {
			if l.fake {
				for _, at := range fx.places(l.value, l.runs) {
					covers = append(covers, [2]int{at, at + len(l.value)})
				}
			}
		})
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
		check := func(x runIndex) func(lookup) {
			return func(l lookup) {
				if l.fake || left[l.key] {
					return
				}
				for _, at := range x.places(l.value, l.runs) {
					if !covered(at, at+len(l.value)) {
						left[l.key] = true
						return
					}
				}
			}
		}
		folded.each(fx, check(fx))
		if len(written.all) > 0 {
			wx := newRunIndex(text, written.needed)
			written.each(wx, check(wx))
		}
	}
	return len(left)
}

// lookup is one string leftovers looks for: an original (counted under
// key) or a fake (whose places cover what stands inside them).
type lookup struct {
	value, key string
	fake       bool
	runs       [][2]int
}

// lookups files each lookup under its first run, so a text visits only
// those whose first run it holds; one with no run (all punctuation) is
// looked for in every text.
type lookups struct {
	all    []lookup
	byRun  map[string][]int
	noRun  []int
	needed map[string]bool
}

func (ls *lookups) add(value, key string, fake bool) {
	if ls.byRun == nil {
		ls.byRun = map[string][]int{}
		ls.needed = map[string]bool{}
	}
	l := lookup{value: value, key: key, fake: fake, runs: alnumRuns(value)}
	i := len(ls.all)
	ls.all = append(ls.all, l)
	if len(l.runs) == 0 {
		ls.noRun = append(ls.noRun, i)
		return
	}
	for _, r := range l.runs {
		ls.needed[value[r[0]:r[1]]] = true
	}
	first := value[l.runs[0][0]:l.runs[0][1]]
	ls.byRun[first] = append(ls.byRun[first], i)
}

// each calls fn with every lookup that can stand in x's text: those with
// no run, and those filed under a run x holds.
func (ls *lookups) each(x runIndex, fn func(lookup)) {
	for _, i := range ls.noRun {
		fn(ls.all[i])
	}
	for run := range x.at {
		for _, i := range ls.byRun[run] {
			fn(ls.all[i])
		}
	}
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

// newRunIndex indexes the runs of text that are in needed, the runs of the
// values looked for: the only ones places looks up.
func newRunIndex(text string, needed map[string]bool) runIndex {
	x := runIndex{text: text, at: map[string][]int{}}
	forRuns(text, func(start, end int) {
		if w := text[start:end]; needed[w] {
			x.at[w] = append(x.at[w], start)
		}
	})
	return x
}

// places returns where v, whose runs are runs (alnumRuns(v)), stands in
// the text with no letter or digit beside it.
func (x runIndex) places(v string, runs [][2]int) []int {
	if v == "" {
		return nil
	}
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
