package anonymise

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/mail"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/martinsuchenak/exemplar/internal/mimetree"
	"github.com/martinsuchenak/exemplar/internal/synth"
)

var ctx = context.Background()

// memRegistry is an in-memory Registry.
type memRegistry struct {
	tokens map[string]string
	people map[string]synth.Person
	n      int
}

func newMemRegistry() *memRegistry {
	return &memRegistry{tokens: map[string]string{}, people: map[string]synth.Person{}}
}

func (m *memRegistry) Token(_ context.Context, hash, fake string) (string, error) {
	if v, ok := m.tokens[hash]; ok {
		return v, nil
	}
	m.tokens[hash] = fake
	return fake, nil
}

func (m *memRegistry) LookupToken(_ context.Context, hash string) (string, bool, error) {
	v, ok := m.tokens[hash]
	return v, ok, nil
}

func (m *memRegistry) Person(_ context.Context, hashes []string, p synth.Person) (synth.Person, error) {
	for _, h := range hashes {
		if found, ok := m.people[h]; ok {
			for _, h2 := range hashes {
				m.people[h2] = found
			}
			return found, nil
		}
	}
	m.n++
	p.ID = "person-" + string(rune('a'+m.n))
	for _, h := range hashes {
		m.people[h] = p
	}
	return p, nil
}

// wordDetector finds the given names as PERSON, like NER would.
type wordDetector struct{ names []string }

func (d wordDetector) Detect(_ context.Context, text string, extra []string, _ float64) ([]Span, error) {
	var spans []Span
	for _, n := range append(append([]string{}, d.names...), extra...) {
		for i := 0; ; {
			j := strings.Index(text[i:], n)
			if j < 0 {
				break
			}
			spans = append(spans, Span{Start: i + j, End: i + j + len(n), Entity: EntityPerson})
			i += j + len(n)
		}
	}
	return spans, nil
}

func testKey(t testing.TB) Key {
	t.Helper()
	k, err := NewKey([]byte("0123456789abcdef-test-key"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func defaultProfile(t testing.TB) *Profile {
	t.Helper()
	ps, err := LoadProfiles("")
	if err != nil {
		t.Fatal(err)
	}
	return ps["default"]
}

var pdfB64 = base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 real invoice for Acme Plumbing"))
var pngB64 = base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nreal logo bytes"))

// original is an Outlook-style message with the shapes real mail has.
var original = strings.ReplaceAll(`Received: from mail.acme-plumbing.com.au (203.0.113.7) by mx.example.net
DKIM-Signature: v=1; a=rsa-sha256; d=acme-plumbing.com.au; s=sel; b=abc
X-Originating-IP: 203.0.113.7
From: "Lane, Sarah" <sarah.lane@acme-plumbing.com.au>
To: Tom Baker <tom.baker@harbour-freight.com.au>
Cc: accounts@acme-plumbing.com.au, Priya Shah <priya.shah@gmail.com>
Subject: Invoice for Acme Plumbing - call 0412 345 678
Date: Mon, 3 Feb 2025 09:15:00 +1100
Message-ID: <CAF123abc@mail.acme-plumbing.com.au>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="MIX"

--MIX
Content-Type: multipart/related; boundary="REL"

--REL
Content-Type: multipart/alternative; boundary="ALT"

--ALT
Content-Type: text/plain; charset=utf-8
Content-Transfer-Encoding: 7bit

Hi Tom,

Please find the invoice attached. Priya will follow up.
Pay $1,234.56 to ABN 51 824 753 556 by Friday.

Kind regards,
Sarah Lane
Acme Plumbing Pty Ltd | 12 Smith Street Fitzroy | 0412 345 678
https://www.acme-plumbing.com.au/invoices?id=991
--ALT
Content-Type: text/html; charset=utf-8

<html><body><p>Hi Tom,</p><p>Please find the invoice attached. Priya will follow up.</p>
<p>Kind regards,<br>Sarah Lane<br><a href="mailto:sarah.lane@acme-plumbing.com.au">sarah.lane@acme-plumbing.com.au</a></p>
<img src="cid:logo123@acme-plumbing.com.au" alt="Acme Plumbing"></body></html>
--ALT--
--REL
Content-Type: image/png; name="acme-logo.png"
Content-Disposition: inline; filename="acme-logo.png"
Content-ID: <logo123@acme-plumbing.com.au>
Content-Transfer-Encoding: base64

`+pngB64+`
--REL--
--MIX
Content-Type: application/pdf; name="Invoice-Acme-991.pdf"
Content-Disposition: attachment; filename="Invoice-Acme-991.pdf"
Content-Transfer-Encoding: base64

`+pdfB64+`
--MIX--
`, "\n", "\r\n")

// reply mentions Sarah only in its body and quotes the original's headers.
var reply = strings.ReplaceAll(`From: Tom Baker <tom.baker@harbour-freight.com.au>
To: noreply@acme-plumbing.com.au
Subject: RE: Invoice for Acme Plumbing
Date: Mon, 3 Feb 2025 10:00:00 +1100
Message-ID: <reply-777@harbour-freight.com.au>
In-Reply-To: <CAF123abc@mail.acme-plumbing.com.au>
References: <CAF123abc@mail.acme-plumbing.com.au>
MIME-Version: 1.0
Content-Type: text/plain; charset=windows-1252
Content-Transfer-Encoding: 8bit

Thanks Sarah, paid. Caf`+"\xe9"+` receipt attached `+"\x96"+` Tom
`, "\n", "\r\n")

var secrets = []string{
	"Sarah", "Lane", "Tom", "Baker", "Priya", "Shah", "acme-plumbing", "harbour-freight", "Acme Plumbing",
	"0412 345 678", "51 824 753 556", "1,234.56", "12 Smith Street", "203.0.113.7", "CAF123abc",
	"logo123", "Invoice-Acme-991", "acme-logo", "real invoice", "real logo", "invoices?id=991",
}

func run(t *testing.T, e *Engine, emails ...string) []*Output {
	t.Helper()
	files := make([]File, len(emails))
	for i, m := range emails {
		files[i] = eml(m)
	}
	for i, err := range e.Prepare(ctx, files) {
		if err != nil {
			t.Fatalf("preparing email %d: %v", i, err)
		}
	}
	outs := make([]*Output, len(emails))
	for i, f := range files {
		out, err := e.Anonymise(ctx, f)
		if err != nil {
			t.Fatalf("email %d: %v", i, err)
		}
		outs[i] = out
	}
	return outs
}

// eml is an email as a file to anonymise.
func eml(data string) File {
	return File{Name: "message.eml", Data: []byte(data)}
}

func newEngine(t *testing.T, reg Registry) *Engine {
	t.Helper()
	e, err := New(testKey(t), defaultProfile(t), wordDetector{names: []string{"Priya", "Sarah Lane"}}, reg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// decodedText returns every decoded leaf, so secrets hidden by an encoding are found.
func decodedText(t *testing.T, data []byte) string {
	t.Helper()
	root, err := mimetree.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, f := range root.Header.Fields {
		b.WriteString(f.Name + ": " + mimetree.DecodeHeader(f.Value) + "\n")
	}
	root.Walk(func(p *mimetree.Part) {
		for _, f := range p.Header.Fields {
			b.WriteString(f.Value + "\n")
		}
		if !p.IsMultipart() {
			if s, err := p.Text(); err == nil {
				b.WriteString(s)
			}
		}
	})
	return b.String()
}

func TestNoSecretSurvives(t *testing.T) {
	outs := run(t, newEngine(t, newMemRegistry()), original, reply)
	for i, out := range outs {
		text := decodedText(t, out.Data) + string(out.Data)
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(text), strings.ToLower(s)) {
				t.Errorf("email %d still contains %q", i, s)
			}
		}
	}
}

func TestStructureAndHeaders(t *testing.T) {
	outs := run(t, newEngine(t, newMemRegistry()), original, reply)
	a, b := outs[0], outs[1]

	before, _ := mimetree.Parse([]byte(original))
	after, _ := mimetree.Parse(a.Data)
	types := func(p *mimetree.Part) string {
		var ts []string
		p.Walk(func(q *mimetree.Part) { mt, _ := q.MediaType(); ts = append(ts, mt+"/"+q.Encoding()) })
		return strings.Join(ts, ",")
	}
	if types(before) != types(after) {
		t.Errorf("structure changed:\n%s\n%s", types(before), types(after))
	}
	for _, h := range []string{"Received", "DKIM-Signature", "X-Originating-IP"} {
		if after.Header.Get(h) != "" {
			t.Errorf("%s not dropped", h)
		}
	}
	if len(a.DroppedHeaders) != 3 || a.Attachments != 2 {
		t.Errorf("dropped %v, attachments %d", a.DroppedHeaders, a.Attachments)
	}

	msgA, _ := mail.ReadMessage(bytes.NewReader(a.Data))
	msgB, _ := mail.ReadMessage(bytes.NewReader(b.Data))
	if msgB.Header.Get("In-Reply-To") != msgA.Header.Get("Message-ID") || msgB.Header.Get("References") != msgA.Header.Get("Message-ID") {
		t.Errorf("thread broken: %q vs %q", msgB.Header.Get("In-Reply-To"), msgA.Header.Get("Message-ID"))
	}
	from, _ := mail.ParseAddress(msgA.Header.Get("From"))
	if !strings.Contains(from.Name, ", ") || !strings.HasSuffix(from.Address, ".example") {
		t.Errorf("From = %q (want 'Last, First' kept and a .example address)", msgA.Header.Get("From"))
	}
	cc, _ := mail.ParseAddressList(msgA.Header.Get("Cc"))
	if !strings.HasPrefix(cc[0].Address, "accounts@") || !strings.HasSuffix(cc[1].Address, "@gmail.com") {
		t.Errorf("Cc = %v (system local part and kept domain should stay)", cc)
	}
	to, _ := mail.ParseAddress(msgB.Header.Get("To"))
	if !strings.HasPrefix(to.Address, "noreply@") || strings.HasSuffix(to.Address, "acme-plumbing.com.au") {
		t.Errorf("noreply To = %q", to.Address)
	}
	if len(a.People) != 3 {
		t.Errorf("people links = %+v (want from, to and the gmail cc)", a.People)
	}
}

func TestConsistentAcrossEmails(t *testing.T) {
	outs := run(t, newEngine(t, newMemRegistry()), original, reply)
	msgA, _ := mail.ReadMessage(bytes.NewReader(outs[0].Data))
	from, _ := mail.ParseAddress(msgA.Header.Get("From"))
	parts := strings.Split(from.Name, ", ")
	fakeFirst := parts[1]
	// The reply's body names Sarah, known only from the first email's headers,
	// and its Windows-1252 text is now UTF-8.
	if !strings.Contains(decodedText(t, outs[1].Data), "Thanks "+fakeFirst+", paid. Café receipt attached – ") {
		t.Errorf("reply body does not use %q:\n%s", fakeFirst, decodedText(t, outs[1].Data))
	}
	if !strings.Contains(decodedText(t, outs[0].Data), fakeFirst+" "+parts[0]) {
		t.Error("signature name does not match the From header")
	}
	// Tom is the same fake in both emails.
	toA, _ := mail.ParseAddress(msgA.Header.Get("To"))
	msgB, _ := mail.ReadMessage(bytes.NewReader(outs[1].Data))
	fromB, _ := mail.ParseAddress(msgB.Header.Get("From"))
	if toA.Address != fromB.Address || toA.Name != fromB.Name {
		t.Errorf("Tom differs: %v vs %v", toA, fromB)
	}
}

func TestLinksAndAttachments(t *testing.T) {
	out := run(t, newEngine(t, newMemRegistry()), original)[0]
	root, _ := mimetree.Parse(out.Data)
	var html, img, pdf *mimetree.Part
	root.Walk(func(p *mimetree.Part) {
		switch mt, _ := p.MediaType(); mt {
		case "text/html":
			html = p
		case "image/png":
			img = p
		case "application/pdf":
			pdf = p
		}
	})
	cid := strings.Trim(img.Header.Get("Content-ID"), "<>")
	h, _ := html.Text()
	if !strings.Contains(h, "cid:"+cid) {
		t.Errorf("HTML does not reference the new Content-ID %s", cid)
	}
	if !strings.HasPrefix(filename(img), "image-") || !strings.HasPrefix(filename(pdf), "attachment-") || !strings.HasSuffix(filename(pdf), ".pdf") {
		t.Errorf("filenames = %s, %s", filename(img), filename(pdf))
	}
	data, _ := pdf.Decoded()
	if !bytes.HasPrefix(data, []byte("%PDF-1.4")) || bytes.Contains(data, []byte("real invoice")) {
		t.Error("PDF attachment not replaced with a valid PDF")
	}
	png, _ := img.Decoded()
	if !bytes.HasPrefix(png, []byte("\x89PNG")) || len(png) >= signatureImageLimit {
		t.Errorf("image replacement = %d bytes", len(png))
	}
}

func TestDeterministicForTheSameKey(t *testing.T) {
	a := run(t, newEngine(t, newMemRegistry()), original, reply)
	b := run(t, newEngine(t, newMemRegistry()), original, reply)
	for i := range a {
		if !bytes.Equal(a[i].Data, b[i].Data) {
			t.Errorf("email %d differs between runs with the same key", i)
		}
	}
	other, _ := New(mustKey(t, "another-key-0123456789"), defaultProfile(t), wordDetector{}, newMemRegistry())
	c := run(t, other, original, reply)
	if bytes.Equal(a[0].Data, c[0].Data) {
		t.Error("a different key gave the same output")
	}
}

func TestDatesAreKept(t *testing.T) {
	out := run(t, newEngine(t, newMemRegistry()), original)[0]
	if _, err := mail.ReadMessage(bytes.NewReader(out.Data)); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^Date: Mon, 3 Feb 2025 09:15:00 \+1100\r$`).Match(out.Data) {
		t.Error("Date header changed; dates are kept")
	}
}

func mustKey(t *testing.T, s string) Key {
	t.Helper()
	k, err := NewKey([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// TestRealPresidio runs the engine against a running Presidio Analyzer. It
// runs only when EXEMPLAR_TEST_PRESIDIO_URL is set (task test:presidio).
func TestRealPresidio(t *testing.T) {
	url := os.Getenv("EXEMPLAR_TEST_PRESIDIO_URL")
	if url == "" {
		t.Skip("set EXEMPLAR_TEST_PRESIDIO_URL to run against a real Presidio Analyzer")
	}
	e, err := New(testKey(t), defaultProfile(t), NewPresidio(url), newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	outs := run(t, e, original, reply)
	for i, out := range outs {
		text := decodedText(t, out.Data) + string(out.Data)
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(text), strings.ToLower(s)) {
				t.Errorf("email %d still contains %q", i, s)
			}
		}
	}
}

// A detector can run a name into the number beside it. The name is trimmed
// to its words, so the phone number it ran into is still replaced whole.
func TestNameRunIntoPhone(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), wordDetector{names: []string{"Sarah Lane 0412"}}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.Anonymise(context.Background(), File{Name: "contact.txt", Data: []byte("Sarah Lane 0412 345 678, 0498 765 432\n")})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"Sarah", "Lane", "345 678", "0412", "765 432"} {
		if strings.Contains(string(out.Data), secret) {
			t.Errorf("%q kept: %s", secret, out.Data)
		}
	}
}

// A surname alone takes the last-name fake: the one its full name gave it
// in the same text, or a new last name when the lists know it as a surname.
func TestLoneSurnameKeepsItsRole(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte("Dear Ms Lane,\nI met Sarah Lane today.\n")})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`Dear Ms (\S+),\nI met (\S+) (\S+) today`).FindStringSubmatch(string(out.Data))
	if m == nil || m[1] != m[3] || m[1] == "Lane" || m[2] == "Sarah" {
		t.Errorf("out = %q", out.Data)
	}

	// No full name: a known surname still gets a last-name fake, the same
	// one "Lane" gets as a last name anywhere.
	alone, err := e.Anonymise(context.Background(), File{Name: "b.txt", Data: []byte("Please call Mr Lane.\n")})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Please call Mr " + m[3] + ".\n"; string(alone.Data) != want {
		t.Errorf("alone = %q, want %q", alone.Data, want)
	}
}

// A card, IBAN or IP address beside a hyphen is replaced, not only found:
// the scanners take it there, so the replacer must too.
func TestNumbersBesideHyphensAreReplaced(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	in := "Card 4111 1111 1111 1111-expiry 12/27\nsrc=10.0.0.1-10.0.0.50 dst=203.0.113.9\nGB82WEST12345698765432-REF01\n"
	out, err := e.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte(in)})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"4111 1111 1111 1111", "10.0.0.1", "10.0.0.50", "203.0.113.9", "GB82WEST12345698765432"} {
		if strings.Contains(string(out.Data), v) {
			t.Errorf("%q survives in %q", v, out.Data)
		}
	}
	// What stands beside it stays.
	for _, v := range []string{"-expiry 12/27", "src=", "-REF01"} {
		if !strings.Contains(string(out.Data), v) {
			t.Errorf("%q lost from %q", v, out.Data)
		}
	}
}

// A name written surname first shares its fakes with the same name written
// given name first, and keeps the order; an initial stays one letter.
func TestSurnameFirstAndInitials(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	in := "From: Vancliff, Ottoline <o@client.example>\nSent: Monday\n\nDear Sarah J. Lane,\nPlease see.\n\nThanks,\nOttoline Vancliff\n"
	out, err := e.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte(in)})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`From: (\S+), (\S+) <[^>]*>\nSent: Monday\n\nDear (\S+) (\S)\. (\S+),\nPlease see\.\n\nThanks,\n(\S+) (\S+)\n`).FindStringSubmatch(string(out.Data))
	if m == nil {
		t.Fatalf("out = %q", out.Data)
	}
	if m[1] != m[7] || m[2] != m[6] {
		t.Errorf("header %s, %s does not match sign-off %s %s", m[1], m[2], m[6], m[7])
	}
	for _, v := range []string{"Vancliff", "Ottoline", "Sarah", "Lane"} {
		if strings.Contains(string(out.Data), v) {
			t.Errorf("%q survives in %q", v, out.Data)
		}
	}
}

// An IPv6 address with few digits is still changed: its hex letters are
// faked too, all but the first two, and always the same way.
func TestIPv6AddressesChange(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"fd00::1", "fc00::1", "cafe::babe", "fd00:0:0:0:0:0:0:1", "2001:DB8::1"} {
		a := e.fakeIPv6(v)
		if strings.EqualFold(a, v) || a[:2] != v[:2] || len(a) != len(v) || strings.Count(a, ":") != strings.Count(v, ":") {
			t.Errorf("fakeIPv6(%q) = %q", v, a)
		}
		if b := e.fakeIPv6(v); b != a {
			t.Errorf("fakeIPv6(%q) = %q, then %q", v, a, b)
		}
	}
	if got := e.fakeIPv6("2001:DB8::1"); strings.ToUpper(got) != got {
		t.Errorf("case not kept: %q", got)
	}
	out, err := e.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte("host fd00::1 and cafe::babe up\n")})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(out.Data); strings.Contains(s, "fd00::1") || strings.Contains(s, "cafe::babe") {
		t.Errorf("out = %q", s)
	}
}

// anonymiseText runs the native engine over one text file.
func anonymiseText(t *testing.T, text string) string {
	t.Helper()
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte(text)})
	if err != nil {
		t.Fatal(err)
	}
	return string(out.Data)
}

func TestIPv6ColonsAtTheEndsKept(t *testing.T) {
	out := anonymiseText(t, "Audit year 2024. Hosts ::2024 and fe80:: are down.\n")
	if !strings.Contains(out, "Audit year 2024.") {
		t.Errorf("another number changed: %q", out)
	}
	for _, v := range []string{"::2024 ", "fe80:: "} {
		if strings.Contains(out, v) {
			t.Errorf("%q kept: %q", v, out)
		}
	}
	for in, want := range map[string]string{"::1": "::1", " fe80::.": "fe80::", "(fe80::1),": "fe80::1", "Name:": "Name", "(10:30)": "10:30"} {
		if got := cleanValue(in); got != want {
			t.Errorf("cleanValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNonLatinNamesReplaced(t *testing.T) {
	for _, text := range []string{
		"Dear Иван Петров,\n\nThe meter is fine.\n",
		"Dear Γιώργος Παπαδόπουλος,\n\nThe meter is fine.\n",
		"Dear Łukasz Żebrowski,\n\nThe meter is fine.\n",
	} {
		name := strings.TrimSuffix(strings.SplitN(text, "\n", 2)[0][5:], ",")
		out := anonymiseText(t, text)
		for _, w := range strings.Fields(name) {
			if strings.Contains(out, w) {
				t.Errorf("%q kept in %q", w, out)
			}
		}
		if !strings.HasPrefix(out, "Dear ") || !strings.Contains(out, ",\n\nThe meter is fine.") {
			t.Errorf("text around the name changed: %q", out)
		}
	}
}

func TestThirdScanCases(t *testing.T) {
	for text, gone := range map[string][]string{
		"Order 88213 4111 1111 1111 1111 paid.\n":                                    {"4111 1111 1111 1111"},
		"To: noreply@acme.example, Rufus Tallow <r@x.example>\n\nTallow agreed.\n":   {"Rufus", "Tallow"},
		"To: Ottoline Vancliff <o@x.example>,\n Rufus Tallow <r@x.example>\n\nHi.\n": {"Rufus", "Tallow", "Ottoline"},
	} {
		out := anonymiseText(t, text)
		for _, v := range gone {
			if strings.Contains(out, v) {
				t.Errorf("%q kept in %q", v, out)
			}
		}
	}
	text := "From: Sydney, Australia (AU)\n\nWe ship from Sydney.\n"
	if out := anonymiseText(t, text); !strings.Contains(out, "We ship from Sydney.") {
		t.Errorf("a place was taken for a name: %q", out)
	}
}

// spanDetector finds each of its values wherever it stands, even inside a
// word, as a model can.
type spanDetector struct{ values []string }

func (d spanDetector) Detect(_ context.Context, text string, _ []string, _ float64) ([]Span, error) {
	var out []Span
	for _, v := range d.values {
		for i := 0; ; {
			j := strings.Index(text[i:], v)
			if j < 0 {
				break
			}
			out = append(out, Span{Start: i + j, End: i + j + len(v), Entity: EntityPerson})
			i += j + len(v)
		}
	}
	return out, nil
}

func TestCountOnlyWhatWasReplaced(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), spanDetector{values: []string{"Tallow"}}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	// "Tallow" is found only inside a word, where no name is replaced:
	// the report does not claim it, and it is not left standing on its
	// own, so it is not counted either.
	out, err := e.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte("Sent from Tallowmere, call 0412 345 678.\n")})
	if err != nil {
		t.Fatal(err)
	}
	if out.Unreplaced != 0 || len(out.Replacements) != 1 {
		t.Errorf("unreplaced %d, replacements %v", out.Unreplaced, out.Report())
	}
	for _, l := range out.Report() {
		if l.Original == "Tallow" {
			t.Error("the report claims a replacement that did not happen")
		}
	}
	// A part of a longer value that was replaced is not unreplaced.
	e2, err := New(testKey(t), defaultProfile(t), spanDetector{values: []string{"Rufus Tallow", "Rufus"}}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	out, err = e2.Anonymise(context.Background(), File{Name: "a.txt", Data: []byte("Rufus Tallow agreed.\n")})
	if err != nil {
		t.Fatal(err)
	}
	if out.Unreplaced != 0 || strings.Contains(string(out.Data), "Rufus") {
		t.Errorf("unreplaced %d, out %q", out.Unreplaced, out.Data)
	}
}

func TestFourthScanCases(t *testing.T) {
	for text, gone := range map[string][]string{
		// A labelled pattern no longer wins over a card or IP address, and
		// a value found only beside a hyphen is replaced whatever won it.
		"Account Number 4111 1111 1111 1111-expiry 12/27\n": {"4111 1111 1111 1111"},
		"A/C # 4111 1111 1111 1111-refund\n":                {"4111 1111 1111 1111"},
		"Mobile 192.168.1.20-ref is the host\n":             {"192.168.1.20"},
		// A window over a reference number and a card's head.
		"Order: 6107 5017 8567 4111 1111 1111 1111\n": {"4111", "1111"},
		// Header names with a department, and names split at commas.
		"To: Ottoline Vancliff (Sales),\n Rufus Tallow (AU)\nSubject: hi\n\nOttoline Vancliff and Rufus Tallow met.\n": {"Ottoline", "Vancliff", "Rufus", "Tallow"},
		"To: Ottoline Vancliff, Rufus Tallow\nSubject: hi\n\nOttoline Vancliff and Rufus Tallow met.\n":                {"Ottoline", "Vancliff", "Rufus", "Tallow"},
	} {
		out := anonymiseText(t, text)
		for _, v := range gone {
			if strings.Contains(out, v) {
				t.Errorf("%q kept in %q", v, out)
			}
		}
	}
}

func TestCardsAGroupPerCell(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ in, keep string }{
		// The card's cells change where it stands; "1111" elsewhere is
		// no card and stays.
		"cards.tsv": {"name\tcard\tqty\nSarah Lane\t4111\t1111\t1111\t1111\t7\n\t1111\n", "\n\t1111\n"},
		"cards.csv": {"name,card,qty\nSarah Lane,4111,1111,1111,1111,7\n,1111\n", "\n,1111\n"},
		// A label in the row itself.
		"row.csv": {"Kim,Visa,4111,1111,1111,1111\n,1111\n", "\n,1111\n"},
		// Ordinary figures that join into a valid card number stay, with
		// no card label anywhere.
		"ledger.csv": {"Year,Revenue,Costs,Staff,Vehicles\n2021,4820,3610,1240,3180\n2023,5870,4210,1340,3510\n\nThe 2023 restatement.\n",
			"Year,Revenue,Costs,Staff,Vehicles\n2021,4820,3610,1240,3180\n2023,5870,4210,1340,3510\n\nThe 2023 restatement.\n"},
	} {
		out, err := e.Anonymise(context.Background(), File{Name: name, Data: []byte(c.in)})
		if err != nil {
			t.Fatal(err)
		}
		s := string(out.Data)
		if !strings.HasSuffix(s, c.keep) {
			t.Errorf("%s: %q, want it to end %q", name, s, c.keep)
		}
		if name != "ledger.csv" && strings.Contains(strings.TrimSuffix(s, c.keep), "4111") {
			t.Errorf("%s: the card is still there: %q", name, s)
		}
	}
	cells := func(vs ...string) []tableCell {
		out := make([]tableCell, len(vs))
		for i, v := range vs {
			out[i] = tableCell{col: i + 1, value: v}
		}
		return out
	}
	got := cardRuns([][]tableCell{
		cells("Card"),
		cells("12", "4111", "1111", "1111", "1111", "x"),
		cells("1234", "5678", "9012"),
		{{col: 1, value: "4111"}, {col: 2, value: "1111"}, {col: 4, value: "1111"}, {col: 5, value: "1111"}}, // not adjacent
	})
	if len(got) != 1 || got[0] != (cardRun{row: 1, first: 1, n: 4, card: "4111 1111 1111 1111"}) {
		t.Errorf("runs = %+v", got)
	}
	if v := cellFakes(got[0], "4000 1234 5678 9010"); !reflect.DeepEqual(v, []string{"4000", "1234", "5678", "9010"}) {
		t.Errorf("cellFakes = %v", v)
	}
	if v := cellFakes(got[0], "4000 1234"); v != nil {
		t.Errorf("cellFakes of a short fake = %v", v)
	}
}

func TestMergeNumberSpans(t *testing.T) {
	got := mergeNumberSpans([]Span{
		{Start: 0, End: 5, Entity: EntityPerson},
		{Start: 10, End: 20, Entity: EntityPhone},
		{Start: 15, End: 30, Entity: EntityCreditCard},
		{Start: 30, End: 35, Entity: EntityPhone}, // touching, not overlapping
		{Start: 2, End: 4, Entity: EntityPerson},
	})
	want := []Span{
		{Start: 0, End: 5, Entity: EntityPerson},
		{Start: 2, End: 4, Entity: EntityPerson},
		{Start: 10, End: 30, Entity: EntityCreditCard},
		{Start: 30, End: 35, Entity: EntityPhone},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
