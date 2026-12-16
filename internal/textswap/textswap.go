// Package textswap replaces many strings in text in one pass: longest match
// first, case-insensitively, only at word boundaries, and HTML-escaped forms
// too. A domain (acme.example) is also replaced after '@' or '.', so
// addresses and subdomains at it change with it. One pass means a replacement is never itself replaced again, so
// swapping A for B and B for C turns "A B" into "B C", not "C C".
package textswap

import (
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Replacer applies a fixed set of replacements. The zero value replaces
// nothing.
type Replacer struct {
	lookup map[string]entry
	// written holds every key as written, so a match in the same case as one
	// of several case variants ("Acme", "acme") gets that variant's
	// replacement.
	written map[string]entry
	re      *regexp.Regexp
	// keys are every key, longest first, for falling back to a shorter
	// match where the longest is rejected.
	keys []string

	mu sync.Mutex
	// used holds the originals (as given, before HTML escaping) that a
	// match has replaced, for Used.
	used map[string]bool
}

type entry struct {
	key, to string
	mode    mode
	// src is the original as given; key differs from it in an
	// HTML-escaped form ("A &amp; B" for "A & B").
	src string
}

// mode is how a key matches.
type mode int

const (
	// anyCase keys match in any case, at word boundaries.
	anyCase mode = iota
	// loose keys match in any case wherever no letter or digit is next to
	// them, so also inside identifiers: "acme" in "acme-prod" or
	// "logo_acme_2020".
	loose
	// exact keys match only as written or in all capitals.
	exact
)

// Sets are the replacements of a Replacer, by how they match. Where several
// hold a key, Loose wins over AnyCase, and both over Exact.
type Sets struct {
	AnyCase map[string]string
	// Loose suits distinctive single words such as a company name, which
	// identify someone wherever they appear.
	Loose map[string]string
	// Exact suits names that are also words ("Grace", "Price"): replaced as
	// names but not as "grace" or "price".
	Exact map[string]string
}

// New returns a Replacer for pairs (original → replacement), matched in any
// case. Empty originals are ignored.
func New(pairs map[string]string) (*Replacer, error) {
	return NewSets(Sets{AnyCase: pairs})
}

// NewCased is New plus exact pairs.
func NewCased(anyCase, exact map[string]string) (*Replacer, error) {
	return NewSets(Sets{AnyCase: anyCase, Exact: exact})
}

// NewSets returns a Replacer for every set.
func NewSets(sets Sets) (*Replacer, error) {
	r := &Replacer{lookup: map[string]entry{}, written: map[string]entry{}}
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	var keys []string
	put := func(v, to string, m mode, src string) {
		e := entry{key: v, to: to, mode: m, src: src}
		if _, ok := r.written[v]; !ok {
			r.written[v] = e
		}
		if _, ok := r.lookup[strings.ToLower(v)]; !ok {
			r.lookup[strings.ToLower(v)] = e
			keys = append(keys, v)
		}
	}
	add := func(set map[string]string, m mode) {
		// Sorted, so which case variant answers for the others does not
		// depend on map order.
		vs := make([]string, 0, len(set))
		for v := range set {
			if v != "" {
				vs = append(vs, v)
			}
		}
		sort.Strings(vs)
		for _, v := range vs {
			put(v, set[v], m, v)
			if ev := esc.Replace(v); ev != v {
				put(ev, esc.Replace(set[v]), m, v)
			}
		}
	}
	add(sets.Loose, loose)
	add(sets.AnyCase, anyCase)
	add(sets.Exact, exact)
	if len(keys) == 0 {
		return r, nil
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	quoted := make([]string, len(keys))
	for i, k := range keys {
		quoted[i] = regexp.QuoteMeta(k)
	}
	re, err := regexp.Compile("(?i)(?:" + strings.Join(quoted, "|") + ")")
	if err != nil {
		return nil, err
	}
	r.re, r.keys = re, keys
	return r, nil
}

// Apply returns s with every replacement made. An all-capitals original gets
// an all-capitals replacement.
func (r *Replacer) Apply(s string) string {
	matches := r.Matches(s)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m.Start])
		b.WriteString(m.To)
		last = m.End
	}
	b.WriteString(s[last:])
	return b.String()
}

// Match is one replacement Apply would make: s[Start:End] becomes To.
type Match struct {
	Start, End int
	To         string
}

// Matches returns the replacements Apply would make in s, in order and not
// overlapping, for callers that write them back into text held in pieces
// (a word-processor paragraph split across runs).
func (r *Replacer) Matches(s string) []Match {
	if r == nil || r.re == nil {
		return nil
	}
	var out []Match
	i := 0
	for i < len(s) {
		loc := r.re.FindStringIndex(s[i:])
		if loc == nil {
			break
		}
		start := i + loc[0]
		end, to, ok := r.accept(s, start, i+loc[1])
		if !ok {
			// Nothing acceptable starts here; try from the next character.
			_, n := utf8.DecodeRuneInString(s[start:])
			i = start + n
			continue
		}
		out = append(out, Match{Start: start, End: end, To: to})
		r.markUsed(s[start:end])
		i = end
	}
	return out
}

// entryFor returns the entry answering for orig as written in a text.
func (r *Replacer) entryFor(orig string) (entry, bool) {
	e, ok := r.written[orig]
	if !ok {
		e, ok = r.lookup[strings.ToLower(orig)]
	}
	return e, ok
}

func (r *Replacer) markUsed(orig string) {
	e, ok := r.entryFor(orig)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.used == nil {
		r.used = map[string]bool{}
	}
	r.used[e.src] = true
}

// Used reports whether a match found so far (by Apply or Matches) replaced
// orig, an original given to the Replacer, in any case or HTML-escaped. An
// original never matched was found but is still in the text wherever it
// stands, unless it was only ever part of a longer original that matched.
func (r *Replacer) Used(orig string) bool {
	if r == nil {
		return false
	}
	e, ok := r.entryFor(orig)
	if !ok {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.used[e.src]
}

// WordBounded reports whether s[start:end] stands where an AnyCase or Exact
// key would match: at word boundaries, with no '-' beside it (and no '@' or
// '.' before it unless it is a domain). A value that never stands so must
// go in Loose to be replaced at all.
func WordBounded(s string, start, end int) bool {
	return boundaryBefore(s, start, domainRe.MatchString(s[start:end])) && boundaryAfter(s, end)
}

// accept returns the replacement for the match s[start:end], or for the
// longest shorter key at start when that one is rejected (wrong boundary, or
// an exact key in another case).
func (r *Replacer) accept(s string, start, end int) (int, string, bool) {
	if to, ok := r.check(s, start, end); ok {
		return end, to, true
	}
	for _, k := range r.keys {
		e := start + len(k)
		if e >= end || e > len(s) || !strings.EqualFold(s[start:e], k) {
			continue
		}
		if to, ok := r.check(s, start, e); ok {
			return e, to, true
		}
	}
	return 0, "", false
}

func (r *Replacer) check(s string, start, end int) (string, bool) {
	orig := s[start:end]
	e, ok := r.entryFor(orig)
	if !ok {
		return "", false
	}
	if e.mode == loose {
		if !looseBoundary(s, start, end) {
			return "", false
		}
	} else if !boundaryBefore(s, start, domainRe.MatchString(orig)) || !boundaryAfter(s, end) {
		return "", false
	}
	upper := strings.ToUpper(orig) == orig && strings.ToLower(orig) != orig
	if e.mode == exact && orig != e.key && !upper {
		return "", false
	}
	if upper {
		return strings.ToUpper(e.to), true
	}
	return e.to, true
}

// looseBoundary: no letter or digit of the same word right before or after
// the match (see Joined).
func looseBoundary(s string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		first, _ := utf8.DecodeRuneInString(s[start:])
		if Joined(r, first) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		last, _ := utf8.DecodeLastRuneInString(s[:end])
		if Joined(last, r) {
			return false
		}
	}
	return true
}

func isWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// Joined reports whether a and b, side by side, are one word ('_' is left
// to the caller). Digits and
// Latin letters join each other, as do letters of other scripts, and a mark
// joins anything; but a Latin letter or digit does not join a letter of
// another script. Chinese, Japanese and Thai put no space between words,
// and other scripts often glue a label to a number, so "电话0412 345 678"
// and "Телефон0412 345 678" hold the phone number as a word of its own,
// as Go's \b (ASCII only) and so the detector's patterns already read it.
func Joined(a, b rune) bool {
	ca, cb := wordClass(a), wordClass(b)
	if ca == 0 || cb == 0 {
		return false
	}
	return ca == 3 || cb == 3 || ca == cb
}

// wordClass: 0 not a word rune, 1 a digit or Latin letter, 2 a letter
// of another script, 3 a mark.
func wordClass(r rune) int {
	switch {
	case r < utf8.RuneSelf:
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return 1
		}
		return 0
	case unicode.IsMark(r):
		return 3
	case unicode.IsDigit(r):
		return 1
	case unicode.IsLetter(r):
		if unicode.Is(unicode.Latin, r) {
			return 1
		}
		return 2
	}
	return 0
}

// domainRe matches a domain name: dotted labels, the last starting with a
// letter (so 1234.56 is not one).
var domainRe = regexp.MustCompile(`(?i)^[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z][a-z0-9-]*$`)

// boundaryBefore: not preceded by a word character or '-', nor by '@' or
// '.' unless the match is a domain. An '@' that starts a word is a mention
// (@Sarah Lane), not part of an address, so a name may follow it.
func boundaryBefore(s string, i int, domain bool) bool {
	if i == 0 {
		return true
	}
	r, n := utf8.DecodeLastRuneInString(s[:i])
	if r == '@' && !domain {
		if i == n {
			return true
		}
		before, _ := utf8.DecodeLastRuneInString(s[:i-n])
		return !isWord(before) && before != '.' && before != '-'
	}
	if r == '@' || r == '.' {
		return domain
	}
	first, _ := utf8.DecodeRuneInString(s[i:])
	return !Joined(r, first) && r != '_' && r != '-'
}

// boundaryAfter: not followed by a word character, '@', '-' or '.' + word.
func boundaryAfter(s string, i int) bool {
	if i >= len(s) {
		return true
	}
	r, n := utf8.DecodeRuneInString(s[i:])
	last, _ := utf8.DecodeLastRuneInString(s[:i])
	if Joined(last, r) || r == '_' || r == '@' || r == '-' {
		return false
	}
	if r == '.' && i+n < len(s) {
		next, _ := utf8.DecodeRuneInString(s[i+n:])
		return !isWord(next)
	}
	return true
}
