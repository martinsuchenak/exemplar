package anonymise

import (
	"bufio"
	"embed"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// The native detector's name finder. Presidio finds names with a language
// model of about a gigabyte; this finds most of the same names in business
// mail with word lists and the places names stand:
//
//   - after a title: "Mr Lane", "Dr. Priya Shah";
//   - after a greeting that opens a line, the name then ending the line or
//     followed by a comma or "!": "Hi Sarah,", "Dear Ms Lane";
//   - on the line after a sign-off, when that line is only a name with a
//     word from the lists in it: "Kind regards,\nSarah Lane";
//   - in reply and forward headers quoted in a body: "Sarah Lane <…>
//     wrote:", "From: Sarah Lane <…>", "To: A <…>; B <…>";
//   - a known given name and the capitalised words after it, words past the
//     second being list words too ("Mary Anne Fitzgerald", "Sarah J. Lane");
//   - a capitalised word before a known surname that is not also an
//     ordinary word, not at the start of a sentence ("ask Ottoline Shah");
//   - a known given name on its own, unless it is also a common word
//     ("Will", "Grace", "May") or a place ("Victoria");
//   - a word of a name found above, capitalised again elsewhere, when it is
//     a list word, or came from a cue or a name a known given name starts
//     (never "The" or "Total").
//
// The lists live in names/*.txt and are matched case and accents aside
// ("José" is "Jose"), each part of a hyphenated name on its own. A name word
// followed by a place or organisation word ("Thomas Street", "Victoria
// Police") is not a person, and words like "team", "Sir" or "The" are never
// a name.

//go:embed names/*.txt
var nameFiles embed.FS

// nameLists holds the word lists, folded (see fold).
type nameLists struct {
	given, surname, common, never, org map[string]bool
}

var lists = sync.OnceValue(func() *nameLists {
	return &nameLists{
		given:   readList("names/given.txt"),
		surname: readList("names/surnames.txt"),
		common:  readList("names/common.txt"),
		never:   readList("names/nonnames.txt"),
		org:     readList("names/orgwords.txt"),
	}
})

// readList reads one embedded list: a word per line, # for comments.
func readList(name string) map[string]bool {
	f, err := nameFiles.Open(name)
	if err != nil {
		panic(err) // embedded: present at build time
	}
	defer func() { _ = f.Close() }()
	out := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if w := strings.TrimSpace(sc.Text()); w != "" && !strings.HasPrefix(w, "#") {
			out[fold(w)] = true
		}
	}
	return out
}

// fold lower-cases a word and drops its accents, so lists match "José" and
// "JOSÉ" as "jose". It also turns the typographic apostrophes word
// processors and mail clients type (’ and ʼ) into the ASCII one the lists
// use, so "O’Sullivan" matches "o'sullivan".
func fold(w string) string {
	ascii := true
	for i := 0; i < len(w) && ascii; i++ {
		ascii = w[i] < utf8.RuneSelf
	}
	if ascii {
		return strings.ToLower(w)
	}
	w = apostrophes.Replace(w)
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	s, _, err := transform.String(t, w)
	if err != nil {
		s = w
	}
	return strings.ToLower(s)
}

// apostrophes maps the apostrophes a name can be typed with to the ASCII one.
var apostrophes = strings.NewReplacer("’", "'", "ʼ", "'")

// inList reports whether a folded word, or one part of it when hyphenated
// ("shah-patel"), is in the list.
func inList(list map[string]bool, key string) bool {
	if list[key] {
		return true
	}
	if !strings.Contains(key, "-") {
		return false
	}
	for p := range strings.SplitSeq(key, "-") {
		if list[p] {
			return true
		}
	}
	return false
}

// nameWord is one word of a text: letters and marks, with apostrophes and
// hyphens inside it (O'Brien, Walker-Ross), as byte offsets.
type nameWord struct {
	start, end int
	key        string // folded, for the lists
	// capital: the word starts with a capital and is not all capitals (the
	// engine reads runs in capitals again title-cased), or it is a single
	// capital, an initial.
	capital bool
	// sentenceStart: nothing but space, a bullet or quote stands between it
	// and the start of the text, a line, or the end of a sentence.
	sentenceStart bool
	// embedded: it is part of an address, path or identifier (a dot, @,
	// slash, underscore or digit touches it).
	embedded bool
	// single: the word is one letter.
	single bool
}

func (w nameWord) initial() bool { return w.single }

// nameWords splits text into words. The words are counted first, so the
// slice is made once at its size: growing it by appending would allocate
// several times what it ends up holding, for a text of millions of words.
func nameWords(text string) []nameWord {
	n := 0
	scanWords(text, func(int, int) { n++ })
	out := make([]nameWord, 0, n)
	scanWords(text, func(start, end int) {
		word := text[start:end]
		w := nameWord{start: start, end: end, key: fold(word), single: utf8.RuneCountInString(word) == 1}
		first, _ := utf8.DecodeRuneInString(word)
		w.capital = unicode.IsUpper(first) && (w.single || strings.ToUpper(word) != word)
		w.sentenceStart = sentenceStart(text, start)
		w.embedded = embeddedWord(text, start, end)
		out = append(out, w)
	})
	return out
}

// scanWords calls fn with the span of each word of text: letters and marks,
// with an apostrophe or hyphen inside one when a letter follows it.
func scanWords(text string, fn func(start, end int)) {
	isInner := func(r rune) bool { return r == '\'' || r == '’' || r == 'ʼ' || r == '-' }
	isLetter := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsMark(r) }
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isLetter(r) {
			i += size
			continue
		}
		start := i
		for i < len(text) {
			r, size := utf8.DecodeRuneInString(text[i:])
			if isLetter(r) {
				i += size
				continue
			}
			// An apostrophe or hyphen counts only with a letter after it.
			if next, _ := utf8.DecodeRuneInString(text[i+size:]); isInner(r) && i+size < len(text) && isLetter(next) {
				i += size
				continue
			}
			break
		}
		fn(start, i)
	}
}

// sentenceStart reports whether the word at start opens a sentence or line.
func sentenceStart(text string, start int) bool {
	for i := start; i > 0; {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		switch {
		case r == '\n' || r == '.' || r == '!' || r == '?' || r == ':' || r == '|':
			return true
		case unicode.IsSpace(r) || strings.ContainsRune(`"'“‘(-*•>`, r):
			i -= size
		default:
			return false
		}
	}
	return true
}

// embeddedWord reports whether text[start:end] is part of an address, path
// or identifier rather than a word of prose.
func embeddedWord(text string, start, end int) bool {
	touches := func(r rune) bool {
		return r == '@' || r == '/' || r == '\\' || r == '_' || r == '=' || r == '#' || r == '%' || r == '+' || unicode.IsDigit(r)
	}
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if touches(r) || r == '.' {
			return true
		}
	}
	if end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if touches(r) {
			return true
		}
		// A dot ends a sentence unless a letter or digit follows it.
		if r == '.' && end+size < len(text) {
			next, _ := utf8.DecodeRuneInString(text[end+size:])
			if unicode.IsLetter(next) || unicode.IsDigit(next) {
				return true
			}
		}
	}
	return false
}

// joined reports whether exactly one space stands between two words, so
// they can be one name; after an initial its dot may stand there too
// ("J. Lane"). A non-breaking or other single space character is one
// space. Two spaces or a tab are a table's columns (see wideGap).
func joined(text string, a, b nameWord) bool {
	gap := text[a.end:b.start]
	if gap == " " || a.initial() && gap == ". " {
		return true
	}
	r, size := utf8.DecodeRuneInString(gap)
	return size == len(gap) && r != '\t' && unicode.Is(unicode.Zs, r)
}

// wideGap reports whether only a few spaces or tabs, on one line, stand
// between two words: a table's columns, or a name typed with two spaces.
func wideGap(text string, a, b nameWord) bool {
	gap := text[a.end:b.start]
	if utf8.RuneCountInString(gap) > 4 {
		return false
	}
	for _, r := range gap {
		if r != '\t' && !unicode.Is(unicode.Zs, r) {
			return false
		}
	}
	return true
}

// titles stand before a name: "Mr Lane", "Dr. Shah".
var titles = map[string]bool{
	"mr": true, "mrs": true, "ms": true, "miss": true, "mx": true, "dr": true, "prof": true,
	"professor": true, "sir": true, "dame": true, "lady": true, "lord": true,
}

// greetings open a line before a name: "Hi Sarah,", "Thanks Tom!".
var greetings = map[string]bool{
	"hi": true, "hello": true, "hey": true, "dear": true, "thanks": true, "thx": true,
	"cheers": true, "g'day": true,
}

// signOff is a line that ends a letter, with the writer's name on the next.
var signOff = regexp.MustCompile(`(?im)^[ \t>]*(?:(?:kind|best|warm|warmest|many|with)[ \t]+(?:regards|wishes|thanks)|regards|rgds|cheers|thanks|thank[ \t]+you|many[ \t]+thanks|sincerely|yours[ \t]+(?:sincerely|faithfully|truly)|best|ta|thx)[ \t]*[,.!]?[ \t]*\r?$`)

// replyHeader is "Sarah Lane <sarah@…> wrote:", its group the name.
var replyHeader = regexp.MustCompile(`(?m)(?:^|,[ \t])[ \t>]*(?:On[ \t][^\n]{0,80}?,[ \t]*)?"?(\p{Lu}[\p{L}\p{M}'’-]+(?:[ \t]+\p{Lu}[\p{L}\p{M}'’.-]*){0,3})"?[ \t]*(?:<[^>\n]*>|\[[^\]\n]*\]|\([^)\n]*\))?[ \t]*wrote:`)

// addressHeader is a From, To, Cc, Bcc, Reply-To, Sender, Resent-From or
// Sent by line quoted in a body, with the lines folded onto it (each
// starting with a space or tab). Its value stops before the last line's
// end, "\r\n" or "\n", so a name ending the line is read the same in both.
var addressHeader = regexp.MustCompile(`(?m)^[ \t>*]*(?i:from|to|cc|bcc|reply-to|sender|resent-from|sent by)[ \t]*:[ \t]*([^\r\n]*(?:\r?\n[ \t]+[^\r\n]*)*)`)

// headerName is the display name of one address in such a line.
var headerName = regexp.MustCompile(`^\s*"?(\p{Lu}[\p{L}\p{M}'’-]+(?:[ \t]+\p{Lu}[\p{L}\p{M}'’.-]*){0,3})"?[ \t]*(?:<|\[mailto:|\(|$)`)

// headerLastFirst is a display name written surname first, as Outlook and
// many company directories write it: "Vancliff, Ottoline" or "Lane, Sarah
// J.", quoted or not, with or without an address after it.
var headerLastFirst = regexp.MustCompile(`^\s*"?(\p{Lu}[\p{L}\p{M}'’-]+,[ \t]*\p{Lu}[\p{L}\p{M}'’.-]*(?:[ \t]+\p{Lu}[\p{L}\p{M}'’.-]*){0,2})"?[ \t]*(?:<|\[mailto:|\(|$)`)

// addressSep splits the addresses of a header line: at a semicolon, or at a
// comma after an address, in brackets or bare ("Sarah Lane <s@…>, Tom Hall
// <t@…>", "noreply@…, Tom Hall <t@…>"). A comma anywhere else may be
// inside a surname-first name.
var addressSep = regexp.MustCompile(`;|(?:[>\])]|[^\s,;<>()"\[\]]+@[^\s,;<>()"\[\]]+)[ \t]*,`)

// nameFinder holds one text's words and what has been found in it.
type nameFinder struct {
	l     *nameLists
	text  string
	ws    []nameWord
	spans []Span
	// trusted marks the spans from a cue (a title, greeting, sign-off or
	// header) or anchored by a known given name; every word of those is
	// learned, only the list words of the rest.
	trusted []bool
}

func (f *nameFinder) add(start, end int, trusted bool) {
	if start < end {
		f.spans = append(f.spans, Span{Start: start, End: end, Entity: EntityPerson})
		f.trusted = append(f.trusted, trusted)
	}
}

// listed reports whether a word is a given name or surname.
func (f *nameFinder) listed(w nameWord) bool {
	return inList(f.l.given, w.key) || inList(f.l.surname, w.key)
}

// notName reports whether a word can never be part of a person's name.
func (f *nameFinder) notName(w nameWord) bool {
	return !w.capital || w.embedded || f.l.never[w.key] || titles[w.key]
}

// run returns how many words from ws[i] on can be one name, at most four:
// capitalised, one space apart, none that is never a name; words past the
// second must be list words or initials, and the word after an initial
// too. An organisation or place word anywhere makes it no name at all
// (0): "Thomas Street".
func (f *nameFinder) run(i int) int {
	n := 0
	for j := i; j < len(f.ws) && n < 4; j++ {
		w := f.ws[j]
		if f.notName(w) {
			break
		}
		// A wider gap (two spaces, a tab) is a table's columns, except
		// after a given name before a word that is no ordinary word: a
		// surname typed with two spaces ("Priya  Okonkwo"), which left
		// out would stay in the output while the given name is replaced.
		if j > i && !joined(f.text, f.ws[j-1], w) &&
			(j != i+1 || !wideGap(f.text, f.ws[j-1], w) || !inList(f.l.given, f.ws[i].key) || f.l.common[w.key] && !inList(f.l.surname, w.key)) {
			break
		}
		if inList(f.l.org, w.key) {
			return 0
		}
		if j >= i+2 && !f.listed(w) && !w.initial() && !f.ws[j-1].initial() {
			break
		}
		n++
	}
	// A name does not end on an initial ("Sarah J" before a full stop).
	for n > 1 && f.ws[i+n-1].initial() {
		n--
	}
	return n
}

// endsGreeting reports whether a name ending at end closes its greeting:
// the line ends, or a comma, "!", "." or ":" follows.
func (f *nameFinder) endsGreeting(end int) bool {
	rest := strings.TrimLeft(f.text[end:], " \t")
	return rest == "" || strings.ContainsRune(",!.:\r\n", rune(rest[0]))
}

// greetingWords counts the words of ws[j:j+n] that are not initials.
func (f *nameFinder) greetingWords(j, n int) int {
	c := 0
	for _, w := range f.ws[j : j+n] {
		if !w.initial() {
			c++
		}
	}
	return c
}

// nameSpans returns the people's names the native detector finds in text.
//
// A long text is read in pieces (see detectPieces): the finder holds a
// record per word, which for a text of tens of megabytes read whole came
// to several times its size. The names each piece's cues give are learned
// across all of them, then every piece is read again for those names, so
// a surname a sign-off gives is found wherever it stands, as in a short
// text.
func nameSpans(text string) []Span {
	pieces := detectPieces(text, maxDetectPiece)
	l := lists()
	known := map[string]bool{}
	var spans [][]Span
	for _, p := range pieces {
		f := &nameFinder{l: l, text: p, ws: nameWords(p)}
		f.words()
		f.signOffs()
		f.headers()
		f.learn(known)
		spans = append(spans, f.spans)
	}
	var out []Span
	base := 0
	for i, p := range pieces {
		ss := spans[i]
		if len(known) > 0 {
			f := &nameFinder{l: l, text: p, ws: nameWords(p), spans: ss}
			ss = f.known(known)
		}
		for _, s := range ss {
			out = append(out, Span{Start: base + s.Start, End: base + s.End, Entity: s.Entity})
		}
		base += len(p)
	}
	return out
}

// maxDetectPiece is the most text the name finder reads at once.
const maxDetectPiece = 1 << 20

// detectPieces splits text into pieces of at most max bytes, each ending
// at a blank line where there is one in its second half, else at a line
// end, else at a space, else at a character boundary: a cue and the name
// it gives rarely stand across a blank line.
func detectPieces(text string, max int) []string {
	var out []string
	for len(text) > max {
		cut := -1
		for _, sep := range []string{"\n\n", "\n", " "} {
			if i := strings.LastIndex(text[max/2:max], sep); i >= 0 {
				cut = max/2 + i + len(sep)
				break
			}
		}
		if cut < 0 {
			cut = max
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
		}
		out = append(out, text[:cut])
		text = text[cut:]
	}
	return append(out, text)
}

// words applies the word rules: titles, greetings and the lists.
func (f *nameFinder) words() {
	l, ws := f.l, f.ws
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		switch {
		// A title and the capitalised words after it, skipping its dot.
		case titles[w.key] && w.capital && !w.embedded && i+1 < len(ws):
			if gap := f.text[w.end:ws[i+1].start]; gap == " " || gap == ". " {
				if n := f.run(i + 1); n > 0 {
					f.add(ws[i+1].start, ws[i+n].end, true)
					i += n
				}
			}
		// A greeting that opens a line, then one or two name words that
		// close it.
		case greetings[w.key] && w.sentenceStart && i+1 < len(ws) && joined(f.text, w, ws[i+1]):
			j := i + 1
			if titles[ws[j].key] {
				continue // "Dear Ms Lane": the title rule takes it
			}
			// Two name words at most, initials aside ("Dear Sarah J.
			// Vancliff,"); the name never ends on an initial, whose dot
			// would otherwise look like the greeting's end.
			for n := f.run(j); n > 0; n-- {
				if f.greetingWords(j, n) > 2 || n > 1 && ws[j+n-1].initial() {
					continue
				}
				if f.endsGreeting(ws[j+n-1].end) {
					f.add(ws[j].start, ws[j+n-1].end, true)
					i = j + n - 1
					break
				}
			}
		case f.notName(w):
		// A known given name (or a common word that is also one) and the
		// capitalised words after it.
		case inList(l.given, w.key) || l.common[w.key]:
			n := f.run(i)
			switch {
			case n >= 2 && (!l.common[w.key] || f.listed(ws[i+1]) && !l.common[ws[i+1].key]):
				f.add(w.start, ws[i+n-1].end, !l.common[w.key])
				i += n - 1
			case n == 1 && inList(l.given, w.key) && !l.common[w.key]:
				f.add(w.start, w.end, true)
			}
		// A capitalised word before a known surname that is not also an
		// ordinary word ("Unit Price"), not opening a sentence ("Contact
		// Shah").
		case i+1 < len(ws) && inList(l.surname, ws[i+1].key) && !l.common[ws[i+1].key] && !w.sentenceStart && !l.common[w.key]:
			if n := f.run(i); n >= 2 {
				f.add(w.start, ws[i+n-1].end, false)
				i += n - 1
			}
		}
	}
}

// signOffs takes the line after a sign-off when it is only one to four
// name words, one of them a list word: "Kind regards,\nPetra Vancliff".
// "Thanks,\nFinance" is not taken.
func (f *nameFinder) signOffs() {
	for _, m := range signOff.FindAllStringIndex(f.text, -1) {
		rest := strings.TrimLeft(f.text[m[1]:], "\r\n")
		start := len(f.text) - len(rest)
		line, _, _ := strings.Cut(rest, "\n")
		trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimRight(line, "\r"), "> \t"))
		if trimmed == "" {
			continue
		}
		off := start + strings.Index(line, trimmed)
		lw := nameWords(trimmed)
		if len(lw) == 0 || len(lw) > 4 || lw[0].start != 0 || lw[len(lw)-1].end != len(trimmed) {
			continue
		}
		ok, listed := true, false
		for k, x := range lw {
			if f.notName(x) || inList(f.l.org, x.key) || k > 0 && !joined(trimmed, lw[k-1], x) {
				ok = false
				break
			}
			listed = listed || f.listed(x)
		}
		if ok && listed {
			f.add(off, off+len(trimmed), true)
		}
	}
}

// headers takes the names in reply and forward headers quoted in a body.
func (f *nameFinder) headers() {
	for _, m := range replyHeader.FindAllStringSubmatchIndex(f.text, -1) {
		f.headerName(m[2], m[3])
	}
	for _, m := range addressHeader.FindAllStringSubmatchIndex(f.text, -1) {
		value := f.text[m[2]:m[3]]
		off := m[2]
		for _, cut := range append(addressSep.FindAllStringIndex(value, -1), []int{len(value), len(value)}) {
			// A cut at a comma keeps the address before it with its part.
			end := cut[0]
			if cut[1] > cut[0] && value[cut[1]-1] == ',' {
				end = cut[1] - 1
			}
			part := f.text[off : m[2]+end]
			if pieces := commaNames(part); pieces != nil {
				for _, p := range pieces {
					f.headerPart(off+p[0], part[p[0]:p[1]])
				}
			} else {
				f.headerPart(off, part)
			}
			off = m[2] + cut[1]
		}
	}
}

// headerPart reads one address of a header line, part, at text[off:].
func (f *nameFinder) headerPart(off int, part string) {
	if n := headerName.FindStringSubmatchIndex(part); n != nil {
		switch address, nothing := afterName(part[n[3]:]); {
		case address || nothing:
			f.headerName(off+n[2], off+n[3])
		default:
			f.bracketedName(off+n[2], off+n[3])
		}
	} else if n := headerLastFirst.FindStringSubmatchIndex(part); n != nil {
		address, _ := afterName(part[n[3]:])
		f.lastFirstName(off+n[2], off+n[3], address)
	}
}

// headerWord is a capitalised word of a display name.
var headerWord = regexp.MustCompile(`\p{Lu}[\p{L}\p{M}'’.-]*`)

// commaNames splits a header address part that is several display names
// with no addresses, "Ottoline Vancliff, Rufus Tallow", at its commas, and
// returns each name's offsets in part; nil when it is not that. Each piece
// must hold two capitalised words or more, so a surname-first name ("Lane,
// Sarah J.", one word before its comma) is left whole.
func commaNames(part string) [][2]int {
	if !strings.Contains(part, ",") || strings.ContainsAny(part, "<>[]()@") {
		return nil
	}
	var pieces [][2]int
	start := 0
	for i := 0; i <= len(part); i++ {
		if i < len(part) && part[i] != ',' {
			continue
		}
		piece := part[start:i]
		if len(headerWord.FindAllString(piece, 3)) < 2 || strings.TrimLeft(piece, " \t\r\n\"") == "" {
			return nil
		}
		pieces = append(pieces, [2]int{start, i})
		start = i + 1
	}
	return pieces
}

// bracketedName adds text[start:end], a display name followed by brackets
// that hold no address ("Ottoline Vancliff (Sales)"). Two to four words, all
// capitalised and none a common word or one that is never a name, are taken
// as a header name, as they are with nothing after them; one word ("Sydney
// (AU)") or a common word goes through the stricter check of
// unaddressedName.
func (f *nameFinder) bracketedName(start, end int) {
	name := strings.TrimRight(f.text[start:end], ". \t")
	nw := nameWords(name)
	if len(nw) < 2 || len(nw) > 4 {
		f.unaddressedName(start, end)
		return
	}
	for _, w := range nw {
		if !w.capital || f.l.never[w.key] || f.l.common[w.key] || inList(f.l.org, w.key) {
			f.unaddressedName(start, end)
			return
		}
	}
	f.add(start, start+len(name), true)
}

// headerName adds text[start:end], a display name from a header, when its
// words can be a name.
func (f *nameFinder) headerName(start, end int) {
	name := strings.TrimRight(f.text[start:end], ". \t")
	nw := nameWords(name)
	if len(nw) == 0 || len(nw) > 4 {
		return
	}
	for _, w := range nw {
		if !w.capital || f.l.never[w.key] || inList(f.l.org, w.key) {
			return
		}
	}
	f.add(start, start+len(name), true)
}

// lastFirstName adds a name written surname first ("Vancliff, Ottoline"),
// which looks like any two capitalised words around a comma ("Sydney,
// Australia", "Human, Resources"). With an address after it, it is taken as
// a header name. Without one it is taken only when a word is a given name
// or surname and none is a common word, and then as an untrusted span, so
// only its list words are learned elsewhere.
func (f *nameFinder) lastFirstName(start, end int, addressed bool) {
	if addressed {
		f.headerName(start, end)
		return
	}
	f.unaddressedName(start, end)
}

// afterName says what follows a display name in its part of a header line:
// nothing, an address ("<…>", "[mailto:…]", or brackets holding an "@",
// "(sarah@…)"), or other words in brackets ("Sydney (AU)", "Lane, Sarah
// (Sales)"), which make the name no more likely a person's than any words.
func afterName(rest string) (address, nothing bool) {
	rest = strings.TrimLeft(rest, "\" \t")
	switch {
	case rest == "":
		return false, true
	case rest[0] == '(':
		return strings.Contains(rest, "@"), false
	default: // "<" or "[mailto:", which headerName's match ends with
		return true, false
	}
}

// unaddressedName adds text[start:end], header words with no address after
// them, when there are two to four, none a common word, and at least one a
// given name or surname; it adds them untrusted, so only their list words
// are learned elsewhere.
func (f *nameFinder) unaddressedName(start, end int) {
	name := strings.TrimRight(f.text[start:end], ". \t")
	nw := nameWords(name)
	if len(nw) < 2 || len(nw) > 4 {
		return
	}
	listed := false
	for _, w := range nw {
		if !w.capital || f.l.never[w.key] || f.l.common[w.key] || inList(f.l.org, w.key) {
			return
		}
		listed = listed || f.listed(w)
	}
	if listed {
		f.add(start, start+len(name), false)
	}
}

// learn adds to known the words of the names found, so known can find
// every other capitalised place they stand ("Okonkwo" after "Sarah
// Okonkwo"). A word is learned only when it is a list word or came from a
// cue or a name a known given name starts, so a phrase the surname rule
// took wrongly cannot spread.
func (f *nameFinder) learn(known map[string]bool) {
	l := f.l
	for k, s := range f.spans {
		for _, w := range nameWords(f.text[s.Start:s.End]) {
			if w.initial() || l.never[w.key] || titles[w.key] || inList(l.org, w.key) {
				continue
			}
			if f.trusted[k] || f.listed(w) {
				known[w.key] = true
			}
		}
	}
}

// known returns the spans found, and every other place a known word
// stands as a name: capitalised, not part of an address, and, for one that
// is also a common word ("Lane"), not opening a sentence. The words are
// swept in order against the sorted spans, so a long text costs one pass.
func (f *nameFinder) known(known map[string]bool) []Span {
	l := f.l
	sorted := append([]Span(nil), f.spans...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	spans := f.spans
	k, reach := 0, 0 // reach: the furthest end of the spans started so far
	for _, w := range f.ws {
		for k < len(sorted) && sorted[k].Start <= w.start {
			reach = max(reach, sorted[k].End)
			k++
		}
		if w.end <= reach {
			continue // inside a name already found
		}
		if w.capital && !w.embedded && known[w.key] && (!l.common[w.key] || !w.sentenceStart) {
			spans = append(spans, Span{Start: w.start, End: w.end, Entity: EntityPerson})
		}
	}
	return spans
}
