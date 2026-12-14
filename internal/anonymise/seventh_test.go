package anonymise

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// What the rewrite changes is all read back for the count: a multipart's
// preamble and epilogue, an HTML page's scripts, styles and attributes,
// and an attachment of a known format with a long extension.
func TestLeftoversInRewrittenText(t *testing.T) {
	p := *defaultProfile(t)
	p.Attachments = AttachmentsAnonymise
	e, err := New(testKey(t), &p, Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	from := "From: Sarah Lane <sarah.lane@acme-plumbing.com.au>\r\nTo: a@b.com.au\r\nSubject: Files\r\n"
	multi := from + "Content-Type: multipart/mixed; boundary=b\r\n\r\n"
	for name, f := range map[string]File{
		"preamble": {Name: "m.eml", Data: []byte(multi + "See Lane-2024.pdf\r\n--b\r\nContent-Type: text/plain\r\n\r\nHi.\r\n--b--\r\n")},
		"epilogue": {Name: "m.eml", Data: []byte(multi + "--b\r\nContent-Type: text/plain\r\n\r\nHi.\r\n--b--\r\nSee Lane-2024.pdf\r\n")},
		"markdown": {Name: "m.eml", Data: []byte(multi + "--b\r\nContent-Type: text/plain\r\n\r\nHi.\r\n--b\r\n" +
			"Content-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=staff.markdown\r\n\r\n# Staff\r\n\r\nSee Lane-2024.pdf\r\n--b--\r\n")},
		"html attribute": {Name: "p.html", Data: []byte(`<p>Sarah Lane wrote.</p><div data-file="Sarah Lane-2024.pdf">x</div>`)},
		"html script":    {Name: "p.html", Data: []byte(`<p>Sarah Lane wrote.</p><script>var f = "Sarah Lane-2024.pdf";</script>`)},
	} {
		// A fresh engine for each, so no case learns a name from another.
		e, err := New(testKey(t), &p, Native{}, newMemRegistry())
		if err != nil {
			t.Fatal(err)
		}
		out, err := e.Anonymise(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		texts, err := outputText(ctx, mustFormat(t, f.Name).handler, File{Name: f.Name, Data: out.Data})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(texts, "\n"), "Lane-2024.pdf") || out.Unreplaced != 1 {
			t.Errorf("%s: unreplaced %d\n%s", name, out.Unreplaced, out.Data)
		}
	}
	// A known format keeps its extension, however long; another long one
	// is still dropped.
	for name, want := range map[string]string{"staff.markdown": ".markdown", "Lane contract.agreement": ""} {
		if got := renamedExt(t, e, name); got != want {
			t.Errorf("%s: extension %q, want %q", name, got, want)
		}
	}
}

func renamedExt(t *testing.T, e *Engine, name string) string {
	t.Helper()
	msg := "From: a@b.com.au\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: application/octet-stream\r\n" +
		"Content-Disposition: attachment; filename=\"" + name + "\"\r\n\r\nx\r\n--b--\r\n"
	out, err := e.Anonymise(ctx, File{Name: "m.eml", Data: []byte(msg)})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Data)
	i := strings.Index(s, "filename=")
	if i < 0 {
		t.Fatalf("no file name:\n%s", s)
	}
	v := strings.Trim(strings.SplitN(s[i+len("filename="):], "\r\n", 2)[0], `"`)
	if j := strings.LastIndex(v, "."); j >= 0 {
		return v[j:]
	}
	return ""
}

// A failure reading Presidio's answer is named by kind in a log: the
// errors net/http and encoding/json make quote the answer's bytes.
func TestPresidioFailureQuotesNothing(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"entity_type":"PERSON","start":4111111111111111123456782,"end":1}]`))
	}))
	defer bad.Close()
	_, err := NewPresidio(bad.URL).Detect(ctx, "Sarah Lane, card 4111 1111 1111 1111", nil, 0.5)
	if err == nil {
		t.Fatal("no error")
	}
	if got := DetectorFailure(err); strings.Contains(got, "4111") || got != "decoding Presidio response: the answer is not the JSON Presidio sends" {
		t.Errorf("DetectorFailure = %q", got)
	}
	if !strings.Contains(err.Error(), "4111") {
		t.Errorf("locally the error is shown whole: %q", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		r := bufio.NewReader(c)
		for {
			l, err := r.ReadString('\n')
			if err != nil || l == "\r\n" {
				break
			}
		}
		_, _ = c.Write([]byte("HTTP/1.1 Hi Sarah\r\n\r\n"))
	}()
	_, err = NewPresidio("http://"+ln.Addr().String()).Detect(ctx, "Hi Sarah", nil, 0.5)
	if got := DetectorFailure(err); got != "calling Presidio: the answer is not HTTP" {
		t.Errorf("DetectorFailure = %q (err %v)", got, err)
	}
	refused := NewPresidio("http://" + ln.Addr().String())
	_ = ln.Close()
	if _, err := refused.Detect(ctx, "Hi Sarah", nil, 0.5); err == nil || !strings.Contains(DetectorFailure(err), "connection refused") {
		t.Errorf("a network error is named: %v", err)
	}
}

// Only the entities asked for are taken from Presidio's answer.
func TestPresidioUnknownEntityDropped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"entity_type":"Sarah Lane","start":0,"end":10,"score":1},{"entity_type":"PERSON","start":0,"end":10,"score":1}]`))
	}))
	defer srv.Close()
	spans, err := NewPresidio(srv.URL).Detect(ctx, "Sarah Lane called", nil, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 1 || spans[0].Entity != EntityPerson {
		t.Errorf("spans = %+v", spans)
	}
}

// A title row may stand above the labels: every row of the table is
// labelled. A row with no cells ends the table.
func TestCardRunsBelowATitle(t *testing.T) {
	data := []tableCell{{0, "Jane"}, {1, "4111"}, {2, "1111"}, {3, "1111"}, {4, "1111"}}
	rows := [][]tableCell{{{0, "Customer export"}}, {{0, "Name"}, {1, "Card number"}}, data, data, data}
	if got := len(cardRuns(rows)); got != 3 {
		t.Errorf("%d cards, want 3", got)
	}
	rows = append(rows, nil, data)
	if got := len(cardRuns(rows)); got != 3 {
		t.Errorf("a new table took the label: %d cards", got)
	}
}

// A card group under a phone column, in a number cell already made a
// phone number, is rewritten once: the file is anonymised, not refused.
func TestXLSXCardUnderPhoneColumn(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	book := `<workbook ` + xNS + ` ` + rNS + `><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`
	is := func(ref, v string) string { return `<c r="` + ref + `" t="inlineStr"><is><t>` + v + `</t></is></c>` }
	num := func(ref, v string) string { return `<c r="` + ref + `"><v>` + v + `</v></c>` }
	sheet := `<worksheet ` + xNS + `><sheetData><row r="1">` + is("A1", "Card number") + is("B1", "Phone") + is("C1", "Ref") + `</row>` +
		`<row r="2">` + num("A2", "3714") + num("B2", "496353") + num("C2", "98431") + `</row></sheetData></worksheet>`
	out, err := e.Anonymise(ctx, File{Name: "c.xlsx", Data: minimalXLSX(t, book, sheet)})
	if err != nil {
		t.Fatal(err)
	}
	got := unzipped(t, out.Data, "xl/worksheets/sheet1.xml")
	if strings.Contains(got, ">496353<") || strings.Contains(got, ">3714<") {
		t.Errorf("card kept: %s", got)
	}
}

// A long shared string used in many cells is not read whole for each cell
// to look for column labels.
func TestXLSXLongSharedStringLabels(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	book := `<workbook ` + xNS + ` ` + rNS + `><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`
	var row strings.Builder
	for range 2000 {
		row.WriteString(`<c t="s"><v>0</v></c>`)
	}
	shared := `<sst ` + xNS + `><si><t>` + strings.Repeat("ab ", 1<<18) + `</t></si></sst>`
	sheet := `<worksheet ` + xNS + `><sheetData><row>` + row.String() + `</row></sheetData></worksheet>`
	start := time.Now()
	if _, err := e.Anonymise(ctx, File{Name: "c.xlsx", Data: minimalXLSX(t, book, sheet, [2]string{"xl/sharedStrings.xml", xmlH + shared})}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("took %s", d)
	}
	u := ooxmlUnit{pieces: []ooxmlPiece{{value: "Phone"}, {value: " number"}}}
	if v, ok := u.short(maxLabel); !ok || v != "Phone number" {
		t.Errorf("short = %q, %v", v, ok)
	}
	if _, ok := (&ooxmlUnit{pieces: []ooxmlPiece{{value: strings.Repeat("x", maxLabel+1)}}}).short(maxLabel); ok {
		t.Error("a long text is not short")
	}
}

func mustFormat(t *testing.T, name string) *formatDef {
	t.Helper()
	def, err := findFormat(name)
	if err != nil {
		t.Fatal(err)
	}
	return def
}
