package anonymise

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/martinsuchenak/exemplar/internal/textswap"
)

// Entity types the anonymiser handles.
const (
	EntityPerson       = "PERSON"
	EntityEmail        = "EMAIL_ADDRESS"
	EntityPhone        = "PHONE_NUMBER"
	EntityURL          = "URL"
	EntityCreditCard   = "CREDIT_CARD"
	EntityIBAN         = "IBAN_CODE"
	EntityIP           = "IP_ADDRESS"
	EntityABN          = "AU_ABN"
	EntityACN          = "AU_ACN"
	EntityTFN          = "AU_TFN"
	EntityMedicare     = "AU_MEDICARE"
	EntityOrganization = "ORGANIZATION"
	EntityCompany      = "COMPANY"
	// EntityTerm is a profile term (Profile.Terms).
	EntityTerm      = "PROFILE_TERM"
	EntityMoney     = "MONEY"
	EntityStreet    = "STREET_ADDRESS"
	EntityDomain    = "DOMAIN"
	EntityContentID = "CONTENT_ID"
	// EntityBankAccount is a bank account number or a BSB, found by its
	// label (Presidio has no recogniser for them).
	EntityBankAccount = "BANK_ACCOUNT"
)

// presidioEntities are requested from Presidio; the Go patterns cover the
// rest. Only types the default Presidio Analyzer has a recogniser for: it
// has none for ABNs, ACNs, tax file numbers, Medicare numbers or
// organisations, and logs a warning for every request naming one. The
// patterns below find those numbers, and companies are learned from
// addresses and company suffixes.
var presidioEntities = []string{
	EntityPerson, EntityEmail, EntityPhone, EntityURL, EntityCreditCard, EntityIBAN, EntityIP,
}

// digitEntities are replaced digit by digit, keeping their format.
var digitEntities = map[string]bool{
	EntityPhone: true, EntityCreditCard: true, EntityIBAN: true, EntityABN: true, EntityACN: true,
	EntityTFN: true, EntityMedicare: true, EntityMoney: true, EntityIP: true, EntityBankAccount: true,
}

// priority decides between two types found for the same text: the more
// specific wins (an email over a URL, a company over an organisation).
// Card numbers, IBANs and IP addresses, whose checks hold, win over the
// patterns that take any digits after a label ("Account Number 4111 …",
// "Mobile 192.168.1.20").
var priority = map[string]int{
	EntityContentID: 10, EntityEmail: 9, EntityURL: 8, EntityCompany: 7, EntityStreet: 7, EntityABN: 6,
	EntityCreditCard: 7, EntityIBAN: 7, EntityIP: 7,
	EntityBankAccount: 6, EntityTFN: 6, EntityMedicare: 6, EntityPhone: 6, EntityMoney: 5, EntityPerson: 4,
	EntityOrganization: 3,
}

// Span is one detected value in a text, as byte offsets.
type Span struct {
	Start, End int
	Entity     string
}

// Detector finds personal data in text. names lists people already known
// from the headers, which should be found wherever they appear.
type Detector interface {
	Detect(ctx context.Context, text string, names []string, threshold float64) ([]Span, error)
}

// ErrDetector marks every error from the detector: Presidio unreachable, an
// error status from it, or an answer that cannot be read. Its detail names
// the service's URL, host and network, so a server shows its callers
// DetectorUnavailable instead (see PublicError); locally it is shown whole.
var ErrDetector = errors.New("the detector failed")

// DetectorUnavailable is all a server's caller learns of a detector failure.
const DetectorUnavailable = "the anonymiser's detector is unavailable; try again later"

// DetectorFailure describes a detector failure for a server's log: what
// failed (the status Presidio returned, the network error, the timeout),
// without what Presidio said back, which could quote the text it was sent.
// Errors from reading its answer (a malformed status line, JSON that does
// not decode) quote the answer's bytes, so they are named by kind only.
func DetectorFailure(err error) string {
	var st *presidioStatus
	if errors.As(err, &st) {
		return "presidio returned " + st.status
	}
	var pf *presidioFailure
	if errors.As(err, &pf) {
		return pf.safe
	}
	// Any other error naming a URL is given without it, as a URL can hold
	// a password.
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Op + ": " + ue.Err.Error()
	}
	return err.Error()
}

// presidioFailure is a failure calling Presidio or reading its answer:
// err in full for the person running the tool locally, safe for a log.
type presidioFailure struct {
	safe string
	err  error
}

func (e *presidioFailure) Error() string { return e.err.Error() }
func (e *presidioFailure) Unwrap() error { return e.err }

// transportFailure names what went wrong calling Presidio without quoting
// its answer: a timeout, a network error (which names only addresses and
// the system's error), a certificate it could not trust, or else an
// answer that is not HTTP. net/http quotes the bytes of a malformed answer
// in its own errors, which can be the text sent.
func transportFailure(err error) string {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Error()
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return "its TLS certificate is not trusted"
	}
	return "the answer is not HTTP"
}

// statusLine is a status code with its standard text ("500 Internal
// Server Error"). The reason phrase the server sent is not used: it is
// the server's own text, and a wrapper round Presidio can put the text it
// was sent there, which would then reach a server's log.
func statusLine(code int) string {
	if t := http.StatusText(code); t != "" {
		return fmt.Sprintf("%d %s", code, t)
	}
	return fmt.Sprintf("%d", code)
}

// presidioStatus is an error status from Presidio, with what it said; the
// person running the tool locally sees both, the body quoted so control
// characters in it cannot drive their terminal.
type presidioStatus struct {
	status, body string
}

func (e *presidioStatus) Error() string {
	return fmt.Sprintf("presidio returned %s: %q", e.status, e.body)
}

// PublicError is err's message for a server's caller: DetectorUnavailable
// for a detector failure, err's own message otherwise.
func PublicError(err error) string {
	if errors.Is(err, ErrDetector) {
		return DetectorUnavailable
	}
	return err.Error()
}

// Presidio is a Detector backed by a Presidio Analyzer service.
type Presidio struct {
	URL  string
	HTTP *http.Client
}

// NewPresidio returns a client for the analyzer at addr (e.g. http://localhost:3000).
//
// The client follows no redirect: a 307 or 308 would have it send the
// text again, to whatever host the answer names. A redirect is reported as
// the status it is ("presidio returned 307 Temporary Redirect").
func NewPresidio(addr string) *Presidio {
	return &Presidio{URL: strings.TrimRight(addr, "/"), HTTP: &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// maxSpansPer is the fewest characters a real answer has per entity:
// Presidio finds entities of two characters or more, with something
// between them ("Al Li Al"), and of the few types asked for, few overlap. An answer with more (the same span over and
// over, say) is refused, so what Detect holds grows with the text, not
// with what a hostile or broken service sends for each chunk.
const maxSpansPer = 3

type presidioRecognizer struct {
	Name              string   `json:"name"`
	SupportedLanguage string   `json:"supported_language"`
	SupportedEntity   string   `json:"supported_entity"`
	DenyList          []string `json:"deny_list"`
}

type presidioRequest struct {
	Text           string               `json:"text"`
	Language       string               `json:"language"`
	Entities       []string             `json:"entities"`
	ScoreThreshold float64              `json:"score_threshold"`
	AdHoc          []presidioRecognizer `json:"ad_hoc_recognizers,omitempty"`
}

type presidioResult struct {
	EntityType string  `json:"entity_type"`
	Start      int     `json:"start"`
	End        int     `json:"end"`
	Score      float64 `json:"score"`
}

// maxChunk keeps each request well under spaCy's one-million-character limit.
const maxChunk = 200_000

// Detect asks Presidio for entities, maxChunk characters at a time.
// Presidio counts characters (code points); the spans are converted to byte
// offsets within each chunk, so memory follows the chunk, not the text.
func (p *Presidio) Detect(ctx context.Context, text string, names []string, threshold float64) ([]Span, error) {
	var spans []Span
	for base := 0; base < len(text); {
		// offsets[i] is the byte offset of the chunk's i-th character.
		offsets := make([]int, 0, min(maxChunk, len(text)-base)+1)
		end := base
		for end < len(text) && len(offsets) < maxChunk {
			offsets = append(offsets, end-base)
			_, size := utf8.DecodeRuneInString(text[end:])
			end += size
		}
		offsets = append(offsets, end-base)
		chunk := text[base:end]
		if strings.TrimSpace(chunk) != "" {
			n := len(offsets) - 1
			res, err := p.analyze(ctx, chunk, names, threshold, n/maxSpansPer+64)
			if err != nil {
				return nil, err
			}
			for _, r := range res {
				// Only the entities asked for are taken: a service that
				// answered with any other name (the text itself, say)
				// would have it printed as an entity by compare-detectors.
				if r.Start < 0 || r.End > n || r.Start >= r.End || !slices.Contains(presidioEntities, r.EntityType) {
					continue
				}
				spans = append(spans, Span{Start: base + offsets[r.Start], End: base + offsets[r.End], Entity: r.EntityType})
			}
		}
		base = end
	}
	return spans, nil
}

// maxPresidioResponse caps the body Presidio's answer is read from: a real
// answer for one chunk is far smaller, and a hostile or broken service
// sending without end would otherwise fill memory.
const maxPresidioResponse = 16 << 20

// analyze sends text to Presidio and reads its answer, refusing one of more
// than most entities. The answer is read one entity at a time and refused
// as soon as it has too many, so a body of many tiny entities costs memory
// for at most most of them, not for all it holds (a 15 MiB answer of empty
// entities, decoded whole, held over 600 MiB).
func (p *Presidio) analyze(ctx context.Context, text string, names []string, threshold float64, most int) ([]presidioResult, error) {
	body := presidioRequest{Text: text, Language: "en", Entities: presidioEntities, ScoreThreshold: threshold}
	if len(names) > 0 {
		body.AdHoc = []presidioRecognizer{{Name: "exemplar_header_names", SupportedLanguage: "en", SupportedEntity: EntityPerson, DenyList: names}}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL+"/analyze", bytes.NewReader(data))
	if err != nil {
		// The parse error quotes the URL, which can hold a password
		// (https://user:secret@host): it is never given. Locally the
		// reason is, which can quote a bad escape ("%zz").
		safe := "the Presidio URL is not valid (look for a space, a line break or a % not followed by two hex digits)"
		local := safe
		var ue *url.Error
		if errors.As(err, &ue) {
			local = "the Presidio URL is not valid: " + ue.Err.Error()
		}
		return nil, &presidioFailure{safe: safe, err: errors.New(local)}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return nil, &presidioFailure{safe: "calling Presidio: " + transportFailure(err), err: fmt.Errorf("calling Presidio: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, &presidioStatus{status: statusLine(resp.StatusCode), body: strings.TrimSpace(string(msg))}
	}
	lr := &io.LimitedReader{R: resp.Body, N: maxPresidioResponse + 1}
	out, err := decodeResults(json.NewDecoder(lr), most, utf8.RuneCountInString(text))
	if err != nil {
		var many tooManyEntities
		if errors.As(err, &many) {
			return nil, err
		}
		if lr.N <= 0 {
			return nil, fmt.Errorf("the answer from Presidio is over %d MiB", maxPresidioResponse>>20)
		}
		return nil, &presidioFailure{safe: "decoding Presidio response: the answer is not the JSON Presidio sends", err: fmt.Errorf("decoding Presidio response: %w", err)}
	}
	return out, nil
}

// tooManyEntities: Presidio answered with more entities than the text sent
// could hold (see maxSpansPer).
type tooManyEntities struct{ chars int }

func (e tooManyEntities) Error() string {
	return fmt.Sprintf("presidio found more entities than a text of %d characters can hold", e.chars)
}

// decodeResults reads Presidio's answer, a JSON array of entities (or
// null), one entity at a time, failing once it holds more than most. chars
// is the text's length, for the error.
func decodeResults(dec *json.Decoder, most, chars int) ([]presidioResult, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok == nil {
		return nil, nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, errors.New("the answer is not a list")
	}
	var out []presidioResult
	for dec.More() {
		if len(out) == most {
			return nil, tooManyEntities{chars: chars}
		}
		var r presidioResult
		if err := dec.Decode(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

// patterns are the Go recognisers, run on every text in addition to Presidio:
// Australian formats Presidio does not cover by default, and the formats the
// rest of the anonymiser relies on.
var patterns = []struct {
	entity string
	re     *regexp.Regexp
	group  int
	// check, when set, must accept a match for it to count.
	check func(string) bool
}{
	{EntityEmail, regexp.MustCompile(`[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`), 0, nil},
	{EntityURL, regexp.MustCompile(`(?i)\bhttps?://[^\s<>"')\]]+`), 0, nil},
	{EntityURL, regexp.MustCompile(`(?i)\bwww\.[a-z0-9-]+(?:\.[a-z0-9-]+)+[^\s<>"')\]]*`), 0, nil},
	{EntityMoney, regexp.MustCompile(`(?:AUD|USD|NZD|EUR|GBP|A\$|US\$|\$|£|€)\s?\d[\d,]*(?:\.\d{1,2})?(?:\s?[kKmM]\b)?`), 0, nil},
	{EntityMoney, regexp.MustCompile(`\b\d[\d,]*\.\d{2}\s?(?:AUD|USD|NZD|EUR|GBP|dollars)\b`), 0, nil},
	// Mobiles: 0412 345 678 with spaces, hyphens or dots, and 04 1234
	// 5678 or (04) 1234 5678, written like a landline.
	{EntityPhone, regexp.MustCompile(`(?:\+?61\s?|\b0)4\d{2}[\s.-]?\d{3}[\s.-]?\d{3}\b`), 0, nil},
	{EntityPhone, regexp.MustCompile(`(?:\+?61\s?\(?0?|\(?\b0)4\)?[\s.-]?\d{4}[\s.-]?\d{4}\b`), 0, nil},
	{EntityPhone, regexp.MustCompile(`(?:\+?61\s?\(?0?|\(?\b0)[2378]\)?[\s.-]?\d{4}[\s.-]?\d{4}\b`), 0, nil},
	{EntityPhone, regexp.MustCompile(`\b1[38]00[\s-]?\d{3}[\s-]?\d{3}\b`), 0, nil},
	// Any country's number written with its calling code ("+1 469-555-0100",
	// "+213 662 34 59 10"): the "+" says it is a phone number, whatever the
	// country writes it like. 8 to 15 digits, as E.164 allows.
	{EntityPhone, regexp.MustCompile(`\B\+\d[\d ().-]{5,22}\d\b`), 0, phoneDigits(8, 15)},
	// Any country's number after a phone label ("Tel: 0803 424 8179",
	// "Mobile 07064 794884", "Phone (08) 9123 4567", "Direct line 9123
	// 4567"): the label says what it is. 6 to 15 digits, so an extension or
	// a year is not taken, ending in a group of two or more, so a digit
	// after it ("Mobile 0412 345 678 2 units") is not. "Direct" alone is
	// too common a word ("direct debit"), so it needs a colon or "line".
	{EntityPhone, regexp.MustCompile(`(?i)\b(?:ph(?:one)?|tel(?:ephone)?|mob(?:ile)?|cell(?:phone)?|fax|landline|direct\s+(?:line|dial))\b\.?\s*(?:no\.?|number|#)?\s*[:.]?\s*(\+?\(?\d[\d ().-]{2,19}\d{2})\b`), 1, phoneDigits(6, 15)},
	{EntityPhone, regexp.MustCompile(`(?i)\bdirect\s*:\s*(\+?\(?\d[\d ().-]{2,19}\d{2})\b`), 1, phoneDigits(6, 15)},
	{EntityABN, regexp.MustCompile(`(?i)\bABN[:\s]\s*(\d{2}\s?\d{3}\s?\d{3}\s?\d{3})\b`), 1, nil},
	{EntityACN, regexp.MustCompile(`(?i)\bACN[:\s]\s*(\d{3}\s?\d{3}\s?\d{3})\b`), 1, nil},
	// Tax file and Medicare card numbers: after their labels ("TFN: 123 456
	// 782", "Tax file number 123456782", "Medicare No. 2123 45670 1")
	// whatever the digits; without one, only a number standing alone,
	// written as these are, whose check digit holds, so few other numbers
	// are taken for one.
	{EntityTFN, regexp.MustCompile(`(?i)\b(?:TFN|tax\s+file\s+(?:no\.?|number|#))\s*[:.]?\s*(\d(?:[\s-]?\d){7,8})\b`), 1, nil},
	{EntityTFN, digitRun, 0, validTFN},
	{EntityMedicare, regexp.MustCompile(`(?i)\bmedicare(?:\s+card)?(?:\s*(?:no\.?|number|#))?\s*[:.]?\s*(\d(?:[\s-]?\d){9,10})\b`), 1, nil},
	{EntityMedicare, digitRun, 0, validMedicare},
	// Card numbers, IBANs and IP addresses are found by extraSpans
	// (numbers.go), which can shorten a match or look either side of it.
	// Bank details by their labels: "BSB: 062-000", "Account No. 1234 5678",
	// "Account Number 987 654 321", "A/C #12345678".
	{EntityBankAccount, regexp.MustCompile(`(?i)\bBSB(?:\s*(?:No\.?|Number|#))?\s*[:.]?\s*(\d{3}[\s-]?\d{3})\b`), 1, nil},
	{EntityBankAccount, regexp.MustCompile(`(?i)\b(?:Account|Acct|A/C)\s*(?:No\.?|Number|Num|#)\s*[:.]?\s*(\d(?:[\s-]?\d){4,15})\b`), 1, nil},
	{EntityStreet, regexp.MustCompile(`\b(?:(?:Unit|Suite|Level|Shop)\s+\d+[A-Za-z]?[,/]?\s*)?\d{1,5}[A-Za-z]?(?:-\d{1,5})?\s+(?:[A-Z][a-z]+\s){1,3}(?:Street|St|Road|Rd|Avenue|Ave|Drive|Dr|Court|Ct|Place|Pl|Lane|Ln|Parade|Pde|Highway|Hwy|Boulevard|Blvd|Crescent|Cres|Terrace|Tce|Way|Close|Cl)\b\.?`), 0, nil},
	{EntityStreet, regexp.MustCompile(`\b(?:PO|P\.O\.)\s?Box\s+\d{1,6}\b`), 0, nil},
	{EntityCompany, regexp.MustCompile(`\b(?:[A-Z][A-Za-z0-9&'\-]+\s){1,5}(?:Pty\.?\s?Ltd\.?|Limited|Ltd\.?|Inc\.?|LLC|Group|Holdings)\b`), 0, nil},
}

// digitRun is a run of digits with single spaces or hyphens between their
// groups, taken whole, so a check sees every digit of a number and never a
// piece of a longer one (the last nine digits of an ABN, say).
var digitRun = regexp.MustCompile(`\b\d+(?:[ -]\d+)*\b`)

// digitGroups returns a number's digits and the length of each group.
func digitGroups(v string) ([]int, []int) {
	var digits, groups []int
	for _, g := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == '-' }) {
		for _, r := range g {
			digits = append(digits, int(r-'0'))
		}
		groups = append(groups, len(g))
	}
	return digits, groups
}

// shaped reports whether groups is one of shapes, and the digits are not
// all the same (a run of zeros passes most check digits).
func shaped(digits, groups []int, shapes ...[]int) bool {
	same := true
	for _, d := range digits {
		same = same && d == digits[0]
	}
	if len(digits) == 0 || same {
		return false
	}
	for _, sh := range shapes {
		if slices.Equal(groups, sh) {
			return true
		}
	}
	return false
}

// validTFN reports whether v is a tax file number as written (123 456 782,
// or the nine digits together) whose check digit holds: the digits,
// weighted 1 4 3 7 5 8 6 9 10, add up to a multiple of 11.
func validTFN(v string) bool {
	digits, groups := digitGroups(v)
	if !shaped(digits, groups, []int{9}, []int{3, 3, 3}) {
		return false
	}
	sum := 0
	for i, w := range []int{1, 4, 3, 7, 5, 8, 6, 9, 10} {
		sum += digits[i] * w
	}
	return sum%11 == 0
}

// validMedicare reports whether v is a Medicare card number as written
// (2123 45670 1, with the holder's number after it or not, or the digits
// together) whose check digit holds: it starts with 2 to 6, and its first
// eight digits, weighted 1 3 7 9 1 3 7 9, add up to the ninth, modulo 10.
func validMedicare(v string) bool {
	digits, groups := digitGroups(v)
	if !shaped(digits, groups, []int{10}, []int{11}, []int{4, 5, 1}, []int{4, 5, 2}, []int{4, 5, 1, 1}) {
		return false
	}
	if digits[0] < 2 || digits[0] > 6 {
		return false
	}
	sum := 0
	for i, w := range []int{1, 3, 7, 9, 1, 3, 7, 9} {
		sum += digits[i] * w
	}
	return sum%10 == digits[8]
}

// phoneDigits accepts a phone number with min to max digits.
func phoneDigits(min, max int) func(string) bool {
	return func(v string) bool {
		n := 0
		for _, r := range v {
			if r >= '0' && r <= '9' {
				n++
			}
		}
		return n >= min && n <= max
	}
}

// capsRun is a run of two or more words with at least one written in
// capitals ("PETRA VANCLIFF", "Rui TALLOW").
var capsRun = regexp.MustCompile(`\b(?:\p{Lu}[\p{L}'-]*[ \t]+)+\p{Lu}[\p{L}'-]*\b`)

// titleCaps returns text with each word written in capitals, in a run of
// words that includes one, title-cased ("PETRA VANCLIFF" becomes "Petra
// Vancliff"), byte for byte as long, so the detector's offsets fit the text.
// Presidio's model reads names in capitals poorly. It also returns the runs
// it changed.
func titleCaps(text string) (string, [][2]int) {
	b := []byte(text)
	var changed [][2]int
	for _, run := range capsRun.FindAllStringIndex(text, -1) {
		did := false
		for _, w := range wordSpans(text[run[0]:run[1]]) {
			word := text[run[0]+w[0] : run[0]+w[1]]
			if utf8.RuneCountInString(word) < 2 || strings.ToUpper(word) != word {
				continue
			}
			first, size := utf8.DecodeRuneInString(word)
			titled := string(first) + strings.ToLower(word[size:])
			if len(titled) != len(word) {
				continue // a letter whose lower case is longer: left as it is
			}
			copy(b[run[0]+w[0]:], titled)
			did = true
		}
		if did {
			changed = append(changed, [2]int{run[0], run[1]})
		}
	}
	return string(b), changed
}

// capsContext is how much of a run's line either side of it goes to the
// detector with it: enough to read a name by.
const capsContext = 200

// capsText is the parts of a text around its runs of capitals, title-cased
// and joined by blank lines, for the detector to read again. Sending only
// these, not the whole text, keeps the second read small.
type capsText struct {
	text string
	// parts holds each part's start in the original text, its start in
	// capsText.text and its length.
	parts [][3]int
}

// capsParts returns text's runs of capitals in their context, or false
// when there are none to read again.
func capsParts(text string) (capsText, bool) {
	titled, runs := titleCaps(text)
	if len(runs) == 0 {
		return capsText{}, false
	}
	var windows [][2]int
	for _, r := range runs {
		lineStart := strings.LastIndexByte(text[:r[0]], '\n') + 1
		lineEnd := len(text)
		if i := strings.IndexByte(text[r[1]:], '\n'); i >= 0 {
			lineEnd = r[1] + i
		}
		start, end := max(lineStart, r[0]-capsContext), min(lineEnd, r[1]+capsContext)
		for start < r[0] && !utf8.RuneStart(text[start]) {
			start++
		}
		for end > r[1] && end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		if n := len(windows); n > 0 && start <= windows[n-1][1] {
			windows[n-1][1] = max(windows[n-1][1], end)
			continue
		}
		windows = append(windows, [2]int{start, end})
	}
	var c capsText
	var b strings.Builder
	for _, w := range windows {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		c.parts = append(c.parts, [3]int{w[0], b.Len(), w[1] - w[0]})
		b.WriteString(titled[w[0]:w[1]])
	}
	c.text = b.String()
	return c, true
}

// at maps a span of c.text to the original text; false when the span is
// malformed or not inside one part. The parts are in order in c.text, so
// the one a span starts in is found by binary search: a text of many runs
// of capitals returns about as many spans, and walking the parts for each
// cost their product.
func (c capsText) at(s Span) (Span, bool) {
	if s.Start < 0 || s.Start >= s.End {
		return Span{}, false
	}
	i := sort.Search(len(c.parts), func(i int) bool { return c.parts[i][1] > s.Start }) - 1
	if i < 0 {
		return Span{}, false
	}
	p := c.parts[i]
	if s.End > p[1]+p[2] {
		return Span{}, false
	}
	return Span{Start: s.Start - p[1] + p[0], End: s.End - p[1] + p[0], Entity: s.Entity}, true
}

// wordSpans returns the byte spans of s's space-separated words.
func wordSpans(s string) [][2]int {
	var out [][2]int
	start := -1
	for i, r := range s {
		switch {
		case unicode.IsSpace(r) && start >= 0:
			out = append(out, [2]int{start, i})
			start = -1
		case !unicode.IsSpace(r) && start < 0:
			start = i
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(s)})
	}
	return out
}

func patternSpans(text string) []Span {
	var spans []Span
	for _, p := range patterns {
		for _, m := range p.re.FindAllStringSubmatchIndex(text, -1) {
			start, end := m[2*p.group], m[2*p.group+1]
			if p.check == nil || p.check(text[start:end]) {
				spans = append(spans, Span{Start: start, End: end, Entity: p.entity})
			}
		}
	}
	return append(spans, extraSpans(text)...)
}

// found collects detected values for one message, each with its entity type.
type found struct {
	profile  *Profile
	entities map[string]string
	// spanned holds the values found at a place in a text, and bounded
	// those of them found at least once at word boundaries (see addIn).
	spanned, bounded map[string]bool
	// exact holds the values replaced only as written or in capitals (see
	// Engine.sets).
	exact map[string]bool
	// cards are the cards written a group per table cell (see cardRuns).
	cards []cardRun
}

func newFound(p *Profile) *found {
	return &found{profile: p, entities: map[string]string{}, spanned: map[string]bool{}, bounded: map[string]bool{}}
}

// addIn adds value, found in text[start:end], and notes whether it stands
// there at word boundaries. A value found only beside a hyphen or inside an
// identifier ("…1111-expiry", "192.168.1.20-ref") would be left as it was
// by the word-boundary replacer, so sets puts it in the loose set.
func (f *found) addIn(text string, start, end int, value, entity string) {
	f.add(value, entity)
	clean := cleanValue(value)
	if _, ok := f.entities[clean]; !ok {
		return
	}
	i := strings.Index(text[start:end], clean)
	if i < 0 {
		return
	}
	f.spanned[clean] = true
	if textswap.WordBounded(text, start+i, start+i+len(clean)) {
		f.bounded[clean] = true
	}
}

// cleanValue trims the space and punctuation around a found value. A value
// with two colons or more is an IPv6 address, whose colons at either end
// are part of it ("::1", "fe80::"): trimmed, "::2024" would become "2024",
// and every 2024 in the text would be replaced.
func cleanValue(v string) string {
	v = strings.TrimSpace(v)
	if strings.Count(v, ":") >= 2 {
		return strings.Trim(v, `.,;()[]<>"'`)
	}
	return strings.Trim(v, `.,;:()[]<>"'`)
}

func (f *found) add(value, entity string) {
	value = cleanValue(value)
	if len(value) < 2 || f.profile.isStop(value) {
		return
	}
	if entity == EntityPerson || entity == EntityOrganization {
		allStop := true
		for _, w := range strings.Fields(value) {
			if !f.profile.isStop(w) {
				allStop = false
			}
		}
		if allStop {
			return
		}
	}
	if existing, ok := f.entities[value]; !ok || priority[entity] > priority[existing] {
		f.entities[value] = entity
	}
}

// dropFragments removes URL matches that are pieces of email addresses or
// Content-IDs ("tom.ba" from "tom.baker@...").
func (f *found) dropFragments() {
	var addrs []string
	for v, e := range f.entities {
		if e == EntityEmail || e == EntityContentID {
			addrs = append(addrs, strings.ToLower(v))
		}
	}
	for v, e := range f.entities {
		if e != EntityURL {
			continue
		}
		for _, a := range addrs {
			if strings.Contains(a, strings.ToLower(v)) {
				delete(f.entities, v)
				break
			}
		}
	}
}

// trimName drops the words with no letter in them from either end of a
// detected name. The detector can run a name into the number beside it
// ("Sarah Lane 0412" out of "Sarah Lane 0412 345 678"); the name's
// match would then overlap the phone number's and keep it from being
// replaced.
func trimName(v string) string {
	hasLetter := func(s string) bool { return strings.IndexFunc(s, unicode.IsLetter) >= 0 }
	v = strings.TrimSpace(v)
	for i := strings.LastIndexFunc(v, unicode.IsSpace); i >= 0 && !hasLetter(v[i:]); i = strings.LastIndexFunc(v, unicode.IsSpace) {
		v = strings.TrimSpace(v[:i])
	}
	for i := strings.IndexFunc(v, unicode.IsSpace); i >= 0 && !hasLetter(v[:i]); i = strings.IndexFunc(v, unicode.IsSpace) {
		v = strings.TrimSpace(v[i:])
	}
	return v
}

// plausibleName filters NER noise that would damage structure if replaced:
// spans across lines, protocol tokens and all-caps acronyms or keywords.
func plausibleName(v string) bool {
	if strings.ContainsAny(v, "\r\n:@/") {
		return false
	}
	if len(strings.Fields(v)) == 1 && strings.ToUpper(v) == v {
		return false
	}
	return strings.IndexFunc(v, unicode.IsLetter) >= 0
}

var (
	skipBlocks = regexp.MustCompile(`(?is)<(style|script|head)\b.*?</(style|script|head)>`)
	blockTags  = regexp.MustCompile(`(?i)<(br|p|div|tr|li|td|h[1-6])\b[^>]*>`)
	attrValues = regexp.MustCompile(`(?i)\b(?:alt|title|href)\s*=\s*"([^"]*)"`)
	tags       = regexp.MustCompile(`<[^>]*>`)
)

// htmlText returns an HTML body's visible text plus alt/title/href values, for
// detection only (replacement works on the raw HTML).
func htmlText(doc string) string {
	doc = skipBlocks.ReplaceAllString(doc, " ")
	var extra strings.Builder
	for _, m := range attrValues.FindAllStringSubmatch(doc, -1) {
		extra.WriteString("\n" + strings.TrimPrefix(html.UnescapeString(m[1]), "mailto:") + "\n")
	}
	doc = blockTags.ReplaceAllString(doc, "\n")
	doc = tags.ReplaceAllString(doc, " ")
	return html.UnescapeString(doc) + extra.String()
}
