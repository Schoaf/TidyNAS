package main

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// prose makes a text of words that look real, the same for the same seed.
func prose(seed uint64, count int) []string {
	syllables := []string{"ka", "lo", "mi", "ne", "ru", "sta", "ber", "gen", "ho", "fe", "un", "ter", "wa", "di", "so"}
	random := rand.New(rand.NewPCG(seed, 7))
	words := make([]string, count)
	for index := range words {
		word := ""
		for range 1 + random.IntN(3) {
			word += syllables[random.IntN(len(syllables))]
		}
		words[index] = word
	}
	return words
}

func docx(t *testing.T, title, text string) string {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	parts := map[string]string{
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="w"><w:body><w:p><w:r><w:t>` +
			strings.Replace(text, " ", `</w:t></w:r><w:r><w:t xml:space="preserve"> `, 3) + `</w:t></w:r></w:p></w:body></w:document>`,
		"docProps/core.xml": `<cp:coreProperties xmlns:cp="c" xmlns:dc="d"><dc:title>` + title + `</dc:title></cp:coreProperties>`,
		"docProps/app.xml":  `<Properties><Pages>3</Pages></Properties>`,
	}
	for name, content := range parts {
		part, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte(content))
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

// pdf makes a PDF with one page per text, written in pieces as programs do.
func pdf(t *testing.T, texts ...string) string {
	var out strings.Builder
	out.WriteString("%PDF-1.4\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n2 0 obj << /Type /Pages /Count 1 >> endobj\n")
	out.WriteString("9 0 obj << /Title (Brief an \\(die\\) Bank) >> endobj\n")
	for index, text := range texts {
		var content bytes.Buffer
		content.WriteString("BT /F1 12 Tf 72 700 Td\n")
		for _, line := range strings.SplitAfter(text, ". ") {
			words := strings.Fields(line)
			half := len(words) / 2
			fmt.Fprintf(&content, "[(%s ) -40 (%s)] TJ 0 -14 Td\n", strings.Join(words[:half], " "), strings.Join(words[half:], " "))
		}
		content.WriteString("ET")
		var packed bytes.Buffer
		writer := zlib.NewWriter(&packed)
		writer.Write(content.Bytes())
		writer.Close()
		fmt.Fprintf(&out, "%d 0 obj << /Type /Page /Parent 2 0 R /Contents %d 0 R >> endobj\n", 10+index, 20+index)
		fmt.Fprintf(&out, "%d 0 obj << /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream endobj\n", 20+index, packed.Len(), packed.String())
	}
	out.WriteString("trailer << /Root 1 0 R /Info 9 0 R >>\n%%EOF\n")
	return out.String()
}

func TestReadDocuments(t *testing.T) {
	text := strings.Join(prose(1, 300), " ")
	nas := newTestNAS(t)
	nas.write("documents/letter.pdf", pdf(t, text[:len(text)/2], text[len(text)/2:]))
	nas.write("documents/letter.docx", docx(t, "Brief", text))
	for _, name := range []string{"letter.pdf", "letter.docx"} {
		file := foundFile{path: nas.path("documents/" + name)}
		open, err := openRegular(file.path)
		if err != nil {
			t.Fatal(err)
		}
		info, _ := open.Stat()
		file.size = info.Size()
		found, print, err := readDocument(t.Context(), open, file)
		open.Close()
		if err != nil || found.Words < 290 || len(print) != textPrintBytes {
			t.Errorf("%s: %+v, %d bytes, %v", name, found, len(print), err)
		}
		if name == "letter.pdf" && (found.Pages != 2 || found.Title != "Brief an (die) Bank") {
			t.Errorf("pdf: %+v", found)
		}
		if name == "letter.docx" && (found.Pages != 3 || found.Title != "Brief") {
			t.Errorf("docx: %+v", found)
		}
	}
}

func TestSimilarDocuments(t *testing.T) {
	text := prose(1, 400)
	edited := append(append(append([]string{}, text[:150]...), prose(2, 40)...), text[150:]...) // a paragraph more
	nas := newTestNAS(t)
	nas.write("documents/Vertrag.docx", docx(t, "Vertrag", strings.Join(text, " ")))
	nas.write("documents/Export/Vertrag.pdf", pdf(t, strings.Join(text, " ")))
	nas.write("documents/Vertrag.txt", strings.Join(text, "\n"))
	nas.write("documents/Vertrag v2.docx", docx(t, "Vertrag", strings.Join(edited, " ")))
	nas.write("documents/other.docx", docx(t, "Other", strings.Join(prose(3, 400), " ")))
	nas.write("documents/Scan Rechnung.pdf", "%PDF-1.4\nonly a picture\n%%EOF")
	nas.write("documents/Scan Rechnung.docx", docx(t, "", "Rechnung"))
	nas.write("documents/a/Notes.doc", "binary one")
	// Two invoices from the same template: the same words, other numbers.
	invoice := func(number int) string {
		words := slices.Clone(prose(5, 120))
		for index := range 8 {
			words[index*15] = fmt.Sprintf("%d%d", number, index)
		}
		return strings.Join(words, " ")
	}
	nas.write("documents/Rechnung 1.docx", docx(t, "", invoice(1)))
	nas.write("documents/Rechnung 2.docx", docx(t, "", invoice(2)))
	nas.write("documents/b/Notes.doc", "binary two")
	// The new version is from later. The other ones were saved at the same time.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(nas.path("documents/Vertrag v2.docx"), later, later); err != nil {
		t.Fatal(err)
	}
	nas.analyze()
	got := strings.Join(nas.similarNames(kindDocument), " | ")
	// The newest one comes first. Only the name tells about the scan.
	want := "newest: documents/Vertrag v2.docx documents/Vertrag.txt documents/Vertrag.docx documents/Export/Vertrag.pdf | largest file: documents/Scan Rechnung.docx documents/Scan Rechnung.pdf"
	if got != want {
		t.Errorf("groups\n got %s\nwant %s", got, want)
	}
	page, err := nas.store.similar(kindDocument, groupQuery{Limit: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if page.Groups[0].Files[0].SameText != nil {
		t.Error("the first file has nothing to compare with")
	}
	for _, file := range page.Groups[0].Files[1:] {
		if file.SameText == nil || *file.SameText < 60 {
			t.Errorf("%s: same text %v", file.Path, file.SameText)
		}
	}
}

func TestBrokenPDF(t *testing.T) {
	for _, data := range []string{strings.Repeat("[", 1_000_000), strings.Repeat("<<", 500_000), "1 0 obj << /Type /Page /Contents 1 0 R >> endobj", "(unclosed", "<abc"} {
		if _, _, _, err := readPDF(t.Context(), strings.NewReader(data)); err != nil {
			t.Error(err)
		}
	}
}
