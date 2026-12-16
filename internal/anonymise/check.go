package anonymise

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/martinsuchenak/exemplar/internal/mimetree"
)

// The check compares a file with its anonymised copy and lists what came
// through exactly as it was: email and web addresses, long numbers, names
// and capitalised words. Detection misses some things (a company with no
// "Pty Ltd", a customer number with no label), and the list is what a
// reviewer looks at first. It holds only values the anonymised file holds
// too, so it says nothing the output does not; what it adds is that each is
// real.

// Kinds of values the check lists.
const (
	KeptEmail  = "email"
	KeptURL    = "url"
	KeptNumber = "number"
	KeptName   = "name" // two or more capitalised words
	// KeptIdent is a file name or identifier: words and numbers joined by
	// hyphens, underscores or dots (Lane-2024.pdf, vancliff_budget.xlsx),
	// where a name the anonymiser could not replace is often kept.
	KeptIdent = "identifier"
	KeptWord  = "word" // one capitalised word
)

// Kept is a value an anonymised file holds exactly as its original did.
type Kept struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// Count is how many times the anonymised file holds it.
	Count int `json:"count"`
}

var (
	keptEmail  = regexp.MustCompile(`[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)
	keptURL    = regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s<>"')\]]+`)
	keptNumber = regexp.MustCompile(`\+?\(?\d(?:[ ().\-/]?\d){5,}`)
	// A date, with the hour of a time after it ("13/10/2026 14" out of
	// "13/10/2026 14:38:29"): kept on purpose, so not listed.
	keptDate  = regexp.MustCompile(`^\d{1,4}[-/.]\d{1,2}[-/.]\d{1,4}(?:[ T]\d{1,2})?$`)
	keptName  = regexp.MustCompile(`\p{Lu}[\p{L}'’-]*(?: \p{Lu}[\p{L}'’-]*)+`)
	keptWord  = regexp.MustCompile(`\p{Lu}[\p{L}'’-]{2,}`)
	keptIdent = regexp.MustCompile(`[\p{L}\p{N}]+(?:[-_.][\p{L}\p{N}]+)+`)
)

// Unchanged returns what anonymised holds exactly as original did, most
// telling kinds first, then the most frequent. Both are read as the
// anonymiser reads their format.
func Unchanged(ctx context.Context, original, anonymised File) ([]Kept, error) {
	before, err := ReadText(ctx, original)
	if err != nil {
		return nil, fmt.Errorf("reading the original: %w", err)
	}
	after, err := ReadText(ctx, anonymised)
	if err != nil {
		return nil, fmt.Errorf("reading the anonymised file: %w", err)
	}
	return kept(strings.Join(before, "\n"), strings.Join(after, "\n")), nil
}

// kept lists the values of after that before holds too, as whole words.
func kept(before, after string) []Kept {
	var out []Kept
	seen := map[string]bool{}
	original := newWordIndex(before)
	add := func(kind string, re *regexp.Regexp, text string, skip func(string) bool) {
		counts := map[string]int{}
		var order []string
		for _, v := range re.FindAllString(text, -1) {
			v = strings.TrimRight(v, ".,;:")
			if skip != nil && skip(v) {
				continue
			}
			if counts[v] == 0 {
				order = append(order, v)
			}
			counts[v]++
		}
		var found []Kept
		for _, v := range order {
			if !seen[v] && original.holds(v) {
				found = append(found, Kept{Kind: kind, Value: v, Count: counts[v]})
			}
		}
		sort.SliceStable(found, func(i, j int) bool { return found[i].Count > found[j].Count })
		for _, k := range found {
			seen[k.Value] = true
		}
		out = append(out, found...)
	}
	add(KeptEmail, keptEmail, after, nil)
	add(KeptURL, keptURL, after, nil)
	add(KeptNumber, keptNumber, after, func(v string) bool { return keptDate.MatchString(v) })
	add(KeptName, keptName, after, nil)
	// Identifiers outside the addresses and links already listed, with a
	// letter in them (a date or a number is not one).
	rest := keptURL.ReplaceAllString(keptEmail.ReplaceAllString(after, " "), " ")
	add(KeptIdent, keptIdent, rest, func(v string) bool { return len(v) < 5 || !strings.ContainsFunc(v, unicode.IsLetter) })
	// A word in a name already listed says nothing more.
	var names []string
	for _, k := range out {
		if k.Kind == KeptName {
			names = append(names, k.Value)
		}
	}
	listed := newWordIndex(strings.Join(names, "\n"))
	add(KeptWord, keptWord, after, listed.holds)
	return out
}

// wordIndex finds whole-word values in a text without scanning all of it
// for each: it indexes where each run of word characters starts, and looks
// for a value only where its rarest run is. Every run of a value bounded as
// a whole word is a whole run of the text, so this finds what holdsWord
// does.
type wordIndex struct {
	text string
	at   map[string][]int
}

func newWordIndex(text string) wordIndex {
	x := wordIndex{text: text, at: map[string][]int{}}
	for _, r := range wordRuns(text) {
		w := text[r[0]:r[1]]
		x.at[w] = append(x.at[w], r[0])
	}
	return x
}

// holds reports whether the text holds v as a whole word (see holdsWord).
func (x wordIndex) holds(v string) bool {
	runs := wordRuns(v)
	if len(runs) == 0 {
		return holdsWord(x.text, v)
	}
	var rarest []int
	offset := 0
	for i, r := range runs {
		at, ok := x.at[v[r[0]:r[1]]]
		if !ok {
			return false
		}
		if i == 0 || len(at) < len(rarest) {
			rarest, offset = at, r[0]
		}
	}
	for _, p := range rarest {
		start := p - offset
		if start >= 0 && start+len(v) <= len(x.text) && x.text[start:start+len(v)] == v && wordBounded(x.text, start, start+len(v)) {
			return true
		}
	}
	return false
}

// wordRuns returns the byte spans of s's runs of word characters.
func wordRuns(s string) [][2]int {
	var out [][2]int
	start := -1
	for i, r := range s {
		switch w := isWordRune(r); {
		case w && start < 0:
			start = i
		case !w && start >= 0:
			out = append(out, [2]int{start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(s)})
	}
	return out
}

// holdsWord reports whether s holds v with no letter or digit right before
// or after it.
func holdsWord(s, v string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], v)
		if j < 0 {
			return false
		}
		if wordBounded(s, i+j, i+j+len(v)) {
			return true
		}
		i += j + 1
	}
}

// wordBounded reports whether s[start:end] has no letter or digit right
// before or after it.
func wordBounded(s string, start, end int) bool {
	r1, _ := utf8.DecodeLastRuneInString(s[:start])
	r2, _ := utf8.DecodeRuneInString(s[end:])
	return !isWordRune(r1) && !isWordRune(r2)
}

// ReadText returns a file's text as the anonymiser reads it for detection:
// a document's text, an email's headers, text parts and the attachments
// the anonymiser reads.
func ReadText(ctx context.Context, f File) ([]string, error) {
	def, err := findFormat(f.Name)
	if err != nil {
		return nil, err
	}
	return readText(ctx, def.handler, f, 0)
}

func readText(ctx context.Context, h handler, f File, depth int) ([]string, error) {
	return readTexts(ctx, h, f, depth, false)
}

// outputText returns all the text of an anonymised file that the rewrite
// could have left a value in, for the count of what is left (see
// Output.settle): what readText returns, and an HTML page whole (its
// scripts, styles and every attribute, as the rewrite runs over all of it,
// with character references decoded as the rewrite decodes them). --check
// reads only what detection read, so its listing is not filled with markup.
func outputText(ctx context.Context, h handler, f File) ([]string, error) {
	return readTexts(ctx, h, f, 0, true)
}

// wholeTexter is a document whose rewrite runs over more of it than
// detection reads (an HTML page's markup), for outputText.
type wholeTexter interface {
	wholeTexts() []string
}

func readTexts(ctx context.Context, h handler, f File, depth int, all bool) ([]string, error) {
	var texts []docText
	switch h := h.(type) {
	case emailHandler:
		return emailText(ctx, f.Data, depth, all)
	case docHandler:
		text, _, err := decodeText(f.Data)
		if err != nil {
			return nil, err
		}
		d, err := h.parse(f.Name, text)
		if err != nil {
			return nil, err
		}
		if w, ok := d.(wholeTexter); ok && all {
			return w.wholeTexts(), nil
		}
		texts = d.texts()
	case ooxmlHandler:
		pkg, err := h.format.open(f.Data)
		if err != nil {
			return nil, err
		}
		texts = pkg.texts()
	case rtfHandler:
		d, err := parseRTF(f.Data)
		if err != nil {
			return nil, err
		}
		texts = d.texts()
	case pdfHandler:
		d, err := readPDF(ctx, f.Data)
		if err != nil {
			return nil, err
		}
		defer d.s.close()
		texts = d.texts()
	default:
		return nil, errors.New("this format cannot be read")
	}
	out := make([]string, 0, len(texts))
	for _, t := range texts {
		if t.column == "" {
			out = append(out, t.value)
		}
	}
	return out, nil
}

// emailText returns an email's header values, text parts, attached emails'
// text and the text of attachments in a format the anonymiser reads (one it
// cannot read was replaced, so holds nothing of the original).
//
// It also returns a multipart's preamble and epilogue, which the rewrite
// changes too. With all, an HTML part is read whole (see outputText).
func emailText(ctx context.Context, data []byte, depth int, all bool) ([]string, error) {
	if depth > mimetree.MaxDepth {
		return nil, fmt.Errorf("attached emails nest more than %d levels deep", mimetree.MaxDepth)
	}
	root, err := mimetree.ParseAt(data, depth)
	if err != nil {
		return nil, err
	}
	var out []string
	root.Walk(func(p *mimetree.Part) {
		for _, h := range p.Header.Fields {
			out = append(out, mimetree.DecodeHeader(h.Value))
		}
		if p.IsMultipart() {
			out = append(out, string(p.Preamble), string(p.Epilogue))
			return
		}
		// The parts are read as rewriteLeaf rewrote them, so every part
		// that kept text is read: body text (a named calendar part too),
		// reports, and attachments by name or else by media type.
		mt, _ := p.MediaType()
		name := filename(p)
		switch {
		case mt == "message/rfc822":
			if b, err := p.Decoded(); err == nil {
				if inner, err := emailText(ctx, b, depth+1, all); err == nil {
					out = append(out, inner...)
				}
			}
			return
		case reportTypes[mt]:
			if b, err := p.Decoded(); err == nil {
				out = append(out, string(b))
			}
			return
		case isBodyText(p):
			if t, err := p.Text(); err == nil {
				if all && mt == "text/html" {
					// As an HTML page: what the rewrite runs over, and
					// what detection read (see htmlDoc.wholeTexts).
					out = append(out, decodeHTMLRefs(t), htmlText(t))
					return
				}
				out = append(out, t)
			}
			return
		}
		def, err := findFormat(name)
		if err != nil {
			f, ok := attachmentFormats[mt]
			if !ok {
				return
			}
			if def, err = findFormat(NameFor(f)); err != nil {
				return
			}
			name = NameFor(f)
		}
		if def.format == FormatEmail {
			return
		}
		b, err := p.Decoded()
		if err != nil {
			return
		}
		if inner, err := readTexts(ctx, def.handler, File{Name: name, Data: b}, depth+1, all); err == nil {
			out = append(out, inner...)
		}
	})
	return out, nil
}
