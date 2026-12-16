package anonymise

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/martinsuchenak/exemplar/internal/mimetree"
)

func ninthEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A listed surname with an apostrophe is found however the apostrophe is
// typed: word processors and mail clients type ’, and HTML writes &#8217;.
func TestCurlyApostropheSurnames(t *testing.T) {
	for name, in := range map[string]string{
		"ascii":  "Please ask Niamh O'Sullivan about the invoice.\n",
		"curly":  "Please ask Niamh O’Sullivan about the invoice.\n",
		"modlet": "Please ask Niamh Oʼ Brien and Niamh OʼBrien about it.\n",
		"signed": "Kind regards,\nNiamh O’Sullivan\n",
	} {
		out, err := ninthEngine(t).Anonymise(ctx, File{Name: "n.txt", Data: []byte(in)})
		if err != nil {
			t.Fatal(err)
		}
		if s := string(out.Data); strings.Contains(s, "Sullivan") || strings.Contains(s, "OʼBrien") {
			t.Errorf("%s: kept\n%s", name, s)
		}
	}
	out, err := ninthEngine(t).Anonymise(ctx, File{Name: "p.html", Data: []byte("<p>Please ask Niamh O&#8217;Sullivan about it.</p>")})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Data), "Sullivan") {
		t.Errorf("html: kept\n%s", out.Data)
	}
	for _, w := range []string{"O’Sullivan", "OʼNeill"} {
		if !inList(lists().surname, fold(w)) {
			t.Errorf("%s does not fold to a listed surname", w)
		}
	}
}

// A number glued to a word of another script is a word of its own, as the
// patterns read it: it is replaced, not found and then dropped uncounted.
func TestNumbersGluedToOtherScripts(t *testing.T) {
	for _, in := range []string{
		"电话0412 345 678",
		"卡号4111 1111 1111 1111",
		"账号GB82WEST12345698765432",
		"Телефон0412 345 678",
		"بطاقة4111 1111 1111 1111",
	} {
		out, err := ninthEngine(t).Anonymise(ctx, File{Name: "n.txt", Data: []byte(in + "\n")})
		if err != nil {
			t.Fatal(err)
		}
		s := string(out.Data)
		for _, v := range []string{"0412 345 678", "4111 1111 1111 1111", "GB82WEST12345698765432"} {
			if strings.Contains(s, v) {
				t.Errorf("%q: kept %q (unreplaced %d)", in, v, out.Unreplaced)
			}
		}
	}
	// The count reads words the same way: a value glued to another
	// script's word is left over, one glued to a Latin word is not a
	// place it stands, and '_' ends a word.
	for text, want := range map[string]int{
		"电话0412 345 678":       1,
		"INV0412 345 678":      0,
		"vancliff_budget.xlsx": 1,
	} {
		if got := leftovers([]string{text}, []string{"0412 345 678", "vancliff"}, nil, nil); got != want {
			t.Errorf("leftovers(%q) = %d, want %d", text, got, want)
		}
	}
}

// A name split by an inline tag is found in the text detection reads but
// cannot be replaced in the markup: it is counted, in a page and in an
// email's HTML body.
func TestHTMLSplitNameCounted(t *testing.T) {
	page := "<p>Priya <b>Okonkwo</b> approved the quote.</p>"
	out, err := ninthEngine(t).Anonymise(ctx, File{Name: "p.html", Data: []byte(page)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Data), "Okonkwo") && out.Unreplaced == 0 {
		t.Errorf("page: left uncounted\n%s", out.Data)
	}
	mail := "From: a@b.com.au\r\nTo: c@d.com.au\r\nSubject: Quote\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + page + "\r\n"
	out, err = ninthEngine(t).Anonymise(ctx, File{Name: "m.eml", Data: []byte(mail)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Data), "Okonkwo") && out.Unreplaced == 0 {
		t.Errorf("email: left uncounted\n%s", out.Data)
	}
}

// A rewritten delivery report is written back in its own transfer
// encoding, so it still decodes and what is left in it is counted.
func TestReportPartKeepsItsEncoding(t *testing.T) {
	report := "Reporting-MTA: dns; mx.example\r\nX-Original-Subject: Drawings Lane-2024.pdf\r\n\r\nFinal-Recipient: rfc822; sarah.lane@acme-plumbing.com.au\r\nAction: failed\r\n"
	mail := "From: Sarah Lane <sarah.lane@acme-plumbing.com.au>\r\nTo: a@b.com.au\r\nSubject: Undelivered\r\n" +
		"Content-Type: multipart/report; report-type=delivery-status; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\nYour mail was not delivered.\r\n" +
		"--b\r\nContent-Type: message/delivery-status\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString([]byte(report)) + "\r\n--b--\r\n"
	out, err := ninthEngine(t).Anonymise(ctx, File{Name: "m.eml", Data: []byte(mail)})
	if err != nil {
		t.Fatal(err)
	}
	if out.Unreplaced != 1 {
		t.Errorf("unreplaced %d, want 1 (Lane in Lane-2024.pdf)", out.Unreplaced)
	}
	root, err := mimetree.Parse(out.Data)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	root.Walk(func(p *mimetree.Part) {
		if mt, _ := p.MediaType(); mt == "message/delivery-status" {
			found = true
			b, err := p.Decoded()
			if err != nil || !strings.Contains(string(b), "Reporting-MTA") || strings.Contains(string(b), "sarah.lane@") {
				t.Errorf("report part: %v\n%s", err, b)
			}
		}
	})
	if !found {
		t.Fatal("no report part in the output")
	}
}

// The Presidio client follows no redirect: the text is never sent again,
// to whatever host a redirect names.
func TestPresidioNoRedirect(t *testing.T) {
	var got atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer other.Close()
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusFound} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/analyze", code)
		}))
		_, err := NewPresidio(srv.URL).Detect(ctx, "Sarah Lane called", nil, 0.5)
		srv.Close()
		if err == nil || !strings.Contains(DetectorFailure(err), http.StatusText(code)) {
			t.Errorf("%d: err %v", code, err)
		}
	}
	if got.Load() != 0 {
		t.Errorf("the redirect target was called %d times", got.Load())
	}
}

// An answer with more entities than its text can hold is refused, so what
// a hostile service sends for each chunk does not pile up.
func TestPresidioTooManySpans(t *testing.T) {
	text := "Sarah Lane called about the quote today."
	one := `{"entity_type":"PERSON","start":0,"end":10,"score":1}`
	for n, ok := range map[int]bool{1: true, len(text)/maxSpansPer + 64: true, len(text)/maxSpansPer + 65: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("[" + strings.Repeat(one+",", n-1) + one + "]"))
		}))
		_, err := NewPresidio(srv.URL).Detect(ctx, text, nil, 0.5)
		srv.Close()
		if (err == nil) != ok {
			t.Errorf("%d spans: err %v", n, err)
		}
	}
}

// A long text is read for detection in pieces, cut at a blank line where
// one falls in a piece's second half, and the pieces are the text.
func TestDetectPieces(t *testing.T) {
	para := strings.Repeat("word ", 30) + "\n\n"
	text := strings.Repeat(para, 20)
	pieces := detectPieces(text, 400)
	if strings.Join(pieces, "") != text {
		t.Fatal("the pieces are not the text")
	}
	for _, p := range pieces[:len(pieces)-1] {
		if len(p) > 400 || !strings.HasSuffix(p, "\n\n") {
			t.Errorf("piece of %d bytes ends %q", len(p), p[max(0, len(p)-5):])
		}
	}
	one := strings.Repeat("é", 300) // no break at all: cut on a character
	for _, p := range detectPieces(one, 101) {
		if !strings.HasPrefix(p, "é") {
			t.Errorf("cut inside a character: %q", p[:2])
		}
	}
	// A name found in one piece is replaced in every piece.
	long := "Kind regards,\nSarah Lane\n\n" + strings.Repeat(para, maxDetectPiece/len(para)+1) + "Ask Lane about it.\n"
	out, err := ninthEngine(t).Anonymise(ctx, File{Name: "n.txt", Data: []byte(long)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Data), "Lane") {
		t.Errorf("Lane kept (unreplaced %d)", out.Unreplaced)
	}
}
