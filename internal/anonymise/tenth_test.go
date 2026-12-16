package anonymise

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// contactsCSV is a table of n rows of a name, an address and a mobile,
// each row its own values.
func contactsCSV(n int) []byte {
	given := []string{"Priya", "Callum", "Sarah", "Liam", "Grace", "Noah", "Chloe", "Ethan"}
	sur := []string{"Shah", "Moore", "Lane", "Nguyen", "Walsh", "Patel", "Kelly", "Brown"}
	var b strings.Builder
	b.WriteString("Name,Email,Phone\n")
	for i := 0; i < n; i++ {
		g, s := given[i%len(given)], sur[(i/len(given))%len(sur)]
		fmt.Fprintf(&b, "%s %s,%s.%s%d@example.com,04%02d %03d %03d\n", g, s, strings.ToLower(g), strings.ToLower(s), i, i%100, i%1000, (i*7)%1000)
	}
	return []byte(b.String())
}

// The leftover count of a table grows with its length, not with rows times
// values: 4000 rows took about half a minute when each cell re-split every
// value.
func TestLeftoversLinearInRows(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	run := func(n int) time.Duration {
		start := time.Now()
		out, err := ninthEngine(t).Anonymise(ctx, File{Name: "c.csv", Data: contactsCSV(n)})
		if err != nil {
			t.Fatal(err)
		}
		if out.Unreplaced != 0 {
			t.Errorf("%d rows: Unreplaced = %d", n, out.Unreplaced)
		}
		return time.Since(start)
	}
	small, big := run(1000), run(4000)
	t.Logf("1000 rows %v, 4000 rows %v", small, big)
	if big > 10*small+2*time.Second {
		t.Errorf("4000 rows took %v against %v for 1000: not linear", big, small)
	}
}

// A text of many lines in capitals is read in time that grows with its
// length: mapping each name found back to its place walked every part.
func TestCapsLinesLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	run := func(lines int) time.Duration {
		data := []byte(strings.Repeat("PRIYA SHAH\n", lines))
		start := time.Now()
		out, err := ninthEngine(t).Anonymise(ctx, File{Name: "caps.txt", Data: data})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out.Data), "PRIYA SHAH") {
			t.Errorf("%d lines: name kept", lines)
		}
		return time.Since(start)
	}
	small, big := run(50000), run(200000)
	t.Logf("50000 lines %v, 200000 lines %v", small, big)
	if big > 8*small+2*time.Second {
		t.Errorf("200000 lines took %v against %v for 50000: not linear", big, small)
	}
}

// at finds the part a span falls in, and refuses one that crosses parts.
func TestCapsTextAt(t *testing.T) {
	c, ok := capsParts("x\nPRIYA SHAH paid\ny\nCALLUM MOORE\n")
	if !ok {
		t.Fatal("no parts")
	}
	for _, name := range []string{"Priya Shah", "Callum Moore"} {
		i := strings.Index(c.text, name)
		m, ok := c.at(Span{Start: i, End: i + len(name), Entity: EntityPerson})
		if !ok || strings.ToUpper(name) != "x\nPRIYA SHAH paid\ny\nCALLUM MOORE\n"[m.Start:m.End] {
			t.Errorf("%s: %v %v", name, m, ok)
		}
	}
	if _, ok := c.at(Span{Start: 0, End: len(c.text)}); ok {
		t.Error("a span across parts mapped")
	}
	if _, ok := c.at(Span{Start: -1, End: 2}); ok {
		t.Error("a negative span mapped")
	}
}

// A card written a group per cell is replaced even when the batch already
// maps the joined card text to a name (a header display name written as
// the card), whose letters cannot be cut into the cells.
func TestCardCellsWithBatchPair(t *testing.T) {
	mail := File{Name: "mail.eml", Data: []byte("From: \"4111 1111 1111 1111\" <x@y.example>\r\nTo: a@b.example\r\nSubject: cards\r\n\r\nSee the attached export.\r\n")}
	sheet := File{Name: "export.csv", Data: []byte("Card number,Note\n4111,1111,1111,1111,paid\n")}
	e := ninthEngine(t)
	for _, err := range e.Prepare(ctx, []File{mail, sheet}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Anonymise(ctx, mail); err != nil {
		t.Fatal(err)
	}
	out, err := e.Anonymise(ctx, sheet)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out.Data)
	if strings.Contains(s, "4111,1111,1111,1111") {
		t.Fatalf("card kept:\n%s", s)
	}
	row := strings.Split(strings.Split(s, "\n")[1], ",")
	if len(row) != 5 || !allDigitCells(row[:4]) || row[1] == "1111" {
		t.Errorf("cells are not a card: %q", row)
	}
}

// Keys are never changed, so a value found elsewhere and also used as a
// key stands in the output and is counted.
func TestJSONKeysCounted(t *testing.T) {
	for in, want := range map[string]int{
		`{"owner":"Priya Shah","staff":{"Priya Shah":"0490 378 645"}}`: 1,
		`{"tel":"0412 345 678","by":{"0412 345 678":1}}`:               1,
		`{"owner":"Callum Moore","staff":{"team":"0490 378 645"}}`:     0,
	} {
		out, err := ninthEngine(t).Anonymise(ctx, File{Name: "crm.json", Data: []byte(in)})
		if err != nil {
			t.Fatal(err)
		}
		if out.Unreplaced != want {
			t.Errorf("%s: Unreplaced = %d, want %d\n%s", in, out.Unreplaced, want, out.Data)
		}
	}
}

// An attached message in quoted-printable is written back in it, so the
// count reads it: a value left in it counts as it does unencoded.
func TestQuotedPrintableAttachedMessage(t *testing.T) {
	inner := "From: Sarah Lane <sarah.lane@acme-plumbing.com.au>\r\nTo: a@b.com.au\r\nSubject: Drawings\r\n" +
		"Content-Type: multipart/report; report-type=delivery-status; boundary=i\r\n\r\n" +
		"--i\r\nContent-Type: text/plain\r\n\r\nPlease see Lane-2024.pdf for the drawing.\r\n" +
		"--i\r\nContent-Type: message/delivery-status\r\n\r\nReporting-MTA: dns; mx.example\r\n--i--\r\n"
	counts := map[string]int{}
	for _, cte := range []string{"", "quoted-printable"} {
		body, hdr := inner, ""
		if cte != "" {
			var qp bytes.Buffer
			w := quotedprintable.NewWriter(&qp)
			_, _ = w.Write([]byte(inner))
			_ = w.Close()
			body, hdr = qp.String(), "Content-Transfer-Encoding: "+cte+"\r\n"
		}
		outer := "From: a@b.com.au\r\nTo: c@d.com.au\r\nSubject: fwd\r\n" +
			"Content-Type: multipart/mixed; boundary=o\r\n\r\n" +
			"--o\r\nContent-Type: text/plain\r\n\r\nSee attached.\r\n" +
			"--o\r\nContent-Type: message/rfc822\r\n" + hdr + "\r\n" + body + "\r\n--o--\r\n"
		out, err := ninthEngine(t).Anonymise(ctx, File{Name: "o.eml", Data: []byte(outer)})
		if err != nil {
			t.Fatal(err)
		}
		counts[cte] = out.Unreplaced
		texts, err := outputText(ctx, emailHandler{}, File{Name: "o.eml", Data: out.Data})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(texts, "\n"), "Reporting-MTA") {
			t.Errorf("cte %q: the attached message does not read back", cte)
		}
	}
	if counts[""] == 0 || counts["quoted-printable"] != counts[""] {
		t.Errorf("Unreplaced: plain %d, quoted-printable %d", counts[""], counts["quoted-printable"])
	}
}

// An answer of many tiny entities is refused once it holds more than the
// text can, before the rest is decoded: decoded whole, a 15 MiB answer
// held over 600 MiB.
func TestPresidioManyEntitiesStaySmall(t *testing.T) {
	body := []byte("[" + strings.Repeat("{},", 5_000_000) + "{}]")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	defer srv.Close()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := NewPresidio(srv.URL).Detect(ctx, "Sarah Lane", nil, 0.5)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "more entities than a text of 10 characters") {
		t.Errorf("err = %v", err)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 8<<20 {
		t.Errorf("reading the answer allocated %d MiB", grown>>20)
	}
	for answer, ok := range map[string]bool{"null": true, "[]": true, "{}": false, `"x"`: false, "[{}": false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(answer)) }))
		_, err := NewPresidio(srv.URL).Detect(ctx, "Sarah Lane", nil, 0.5)
		srv.Close()
		if (err == nil) != ok {
			t.Errorf("answer %s: err %v", answer, err)
		}
	}
}

// pdfcpu quotes what it read when it refuses a file; none of it reaches
// the error, which a skipped-file reason and the server log print.
func TestPDFErrorsQuoteNothing(t *testing.T) {
	for _, filter := range []string{"/Sarah#20Lane#200412#20345#20678", "/#1B[2J#1B[HCLEARED"} {
		data := buildPDF("",
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>",
			pdfStreamObj("/Filter "+filter, "BT ET"),
		)
		_, err := ninthEngine(t).Anonymise(ctx, File{Name: "a.pdf", Data: data})
		if err == nil {
			t.Fatalf("%s: accepted", filter)
		}
		if msg := err.Error(); strings.Contains(msg, "Sarah") || strings.Contains(msg, "0412") || strings.ContainsRune(msg, 0x1b) || strings.Contains(msg, "CLEARED") {
			t.Errorf("%s: the error quotes the file: %q", filter, msg)
		}
	}
	if err := pdfcpuError("x", context.Canceled); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("a cancelled run: %v", err)
	}
}
