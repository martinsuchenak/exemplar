package anonymise

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// Every part that kept text is read back for the count, whatever its name:
// a calendar part named .ics, and an attachment rewritten by its media type
// whose name gives no format.
func TestLeftoversInEveryPart(t *testing.T) {
	p := *defaultProfile(t)
	p.Attachments = AttachmentsAnonymise
	e, err := New(testKey(t), &p, Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	head := "From: Sarah Lane <sarah.lane@acme-plumbing.com.au>\r\nTo: a@b.com.au\r\nSubject: Files\r\n" +
		"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nHello.\r\n--b\r\n"
	for name, part := range map[string]string{
		"calendar .ics": "Content-Type: text/calendar; method=REQUEST; name=invite.ics\r\n\r\nBEGIN:VCALENDAR\r\nSUMMARY:Agenda for Lane-2024.pdf\r\nEND:VCALENDAR\r\n",
		"csv as .dat":   "Content-Type: text/csv; name=notes.dat\r\nContent-Disposition: attachment; filename=notes.dat\r\n\r\nNote,File\r\nSee,Lane-2024.pdf\r\n",
		"csv no ext":    "Content-Type: text/csv; name=notes\r\nContent-Disposition: attachment; filename=notes\r\n\r\nNote,File\r\nSee,Lane-2024.pdf\r\n",
	} {
		out, err := e.Anonymise(ctx, File{Name: "m.eml", Data: []byte(head + part + "--b--\r\n")})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out.Data), "Lane-2024.pdf") || out.Unreplaced != 1 {
			t.Errorf("%s: unreplaced %d\n%s", name, out.Unreplaced, out.Data)
		}
		texts, err := ReadText(ctx, File{Name: "m.eml", Data: out.Data})
		if err != nil || !strings.Contains(strings.Join(texts, "\n"), "Lane-2024.pdf") {
			t.Errorf("%s: --check does not read the part: %v", name, err)
		}
	}
}

// Only a word for a card labels a table: "Cardboard" does not, "Cards",
// "Cardholder" and "Credit card" do.
func TestCardLabelWords(t *testing.T) {
	row := []tableCell{{0, "Box"}, {1, "2021"}, {2, "3035"}, {3, "3915"}, {4, "4905"}}
	for label, want := range map[string]int{"Cardboard": 0, "Cardiff": 0, "Cards": 1, "Cardholder": 1, "Credit card": 1, "Card no.": 1, "MasterCard": 1} {
		rows := [][]tableCell{{{0, "Item"}, {1, label}}, row}
		if got := len(cardRuns(rows)); got != want {
			t.Errorf("%q: %d cards, want %d", label, got, want)
		}
	}
	if !isCardLabel("Card"+strings.Repeat(" ", maxLabel)) || isCardLabel(strings.Repeat(" ", maxLabel)+"Card") {
		t.Error("a label is looked for in a cell's first maxLabel bytes only")
	}
}

// A wide row of card-shaped groups with no label costs its width, not its
// square: 64,000 cells took minutes before.
func TestCardRunsWideRow(t *testing.T) {
	row := make([]tableCell, 64000)
	for i := range row {
		v := "1111"
		if i%4 == 0 {
			v = "4111"
		}
		row[i] = tableCell{i, v}
	}
	start := time.Now()
	if got := cardRuns([][]tableCell{{{0, "Amount"}}, row}); len(got) != 0 {
		t.Errorf("%d cards with no label", len(got))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %s", d)
	}
}

// A card group in a cell of several runs (part of it bold) is changed: the
// new value goes in the first run.
func TestXLSXCardInRichCells(t *testing.T) {
	e, err := New(testKey(t), defaultProfile(t), Native{}, newMemRegistry())
	if err != nil {
		t.Fatal(err)
	}
	book := `<workbook ` + xNS + ` ` + rNS + `><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`
	rich := func(a, b string) string {
		return `<c t="inlineStr"><is><r><rPr><b/></rPr><t>` + a + `</t></r><r><t>` + b + `</t></r></is></c>`
	}
	sheet := `<worksheet ` + xNS + `><sheetData><row><c t="inlineStr"><is><t>Card</t></is></c></row><row>` +
		rich("41", "11") + rich("11", "11") + rich("11", "11") + rich("11", "11") + `</row></sheetData></worksheet>`
	out, err := e.Anonymise(ctx, File{Name: "c.xlsx", Data: minimalXLSX(t, book, sheet)})
	if err != nil {
		t.Fatal(err)
	}
	got := unzipped(t, out.Data, "xl/worksheets/sheet1.xml")
	if strings.Contains(got, "<t>41</t>") || strings.Count(got, "<t>11</t>") > 0 || out.Unreplaced != 0 {
		t.Errorf("unreplaced %d: %s", out.Unreplaced, got)
	}
}

// A shared string used in many cells is read once for the table, and only
// as far as a label needs: its text is not copied for each cell.
func TestXLSXTableRowsLongSharedString(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	u := ooxmlUnit{pieces: []ooxmlPiece{{value: long[:600]}, {value: long[600:]}}}
	if got := u.prefix(maxLabel); len(got) != maxLabel+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("prefix is %d bytes", len(got))
	}
	short := ooxmlUnit{pieces: []ooxmlPiece{{value: "41"}, {value: "11"}}}
	if got := short.prefix(maxLabel); got != "4111" {
		t.Errorf("prefix = %q", got)
	}
	book := `<workbook ` + xNS + ` ` + rNS + `><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`
	var row strings.Builder
	for range 200 {
		row.WriteString(`<c t="s"><v>0</v></c>`)
	}
	shared := `<sst ` + xNS + `><si><t>` + strings.Repeat("ab ", 100000) + `</t></si></sst>`
	sheet := `<worksheet ` + xNS + `><sheetData><row>` + row.String() + `</row></sheetData></worksheet>`
	pkg, err := xlsxFormat.open(minimalXLSX(t, book, sheet, [2]string{"xl/sharedStrings.xml", xmlH + shared}))
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := pkg.state.(*xlsxBook).tableRows(pkg)
	for _, c := range rows[0] {
		if len(c.value) > maxLabel+len("…") {
			t.Fatalf("a cell holds %d bytes", len(c.value))
		}
	}
}

// Presidio's reason phrase is the server's own text and can quote what it
// was sent: the error uses the standard text for the code instead, and a
// body shown locally is quoted, so control characters stay inert.
func TestPresidioReasonPhraseNotUsed(t *testing.T) {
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
		_, _ = c.Write([]byte("HTTP/1.1 500 cannot analyse: Sarah Lane\r\nContent-Length: 9\r\nConnection: close\r\n\r\n\x1b[2Jfailed"))
	}()
	_, err = NewPresidio("http://"+ln.Addr().String()).Detect(ctx, "Sarah Lane called", nil, 0.5)
	if err == nil {
		t.Fatal("no error")
	}
	if got := DetectorFailure(err); got != "presidio returned 500 Internal Server Error" {
		t.Errorf("DetectorFailure = %q", got)
	}
	if strings.Contains(err.Error(), "Sarah") || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("err = %q", err)
	}
	if statusLine(799) != "799" {
		t.Errorf("statusLine(799) = %q", statusLine(799))
	}
}
