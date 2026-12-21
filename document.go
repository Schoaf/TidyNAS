package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const kindDocument = "document"

// noText is the print of a document without readable text. It is not empty, so that the document is not read again.
var noText = []byte{0}

func hasText(file analyzedFile) bool { return len(file.prints) == textPrintBytes }

const (
	maxDocumentRead = 64 << 20 // larger documents are only compared by name
	maxDocumentText = 4 << 20  // enough text to compare
	minWords        = 40       // fewer words say too little about a text
	shingleWords    = 3
	minHashes       = 64
	hashBands       = 16 // minHashes / hashBands hashes have to agree to compare two texts
	// minTextLikeness is the share of word groups that two texts must have in common. Another version
	// of a text has most of them, another text with the same subject only a few. Line breaks within
	// words and headers on each page cost some.
	minTextLikeness = 0.5
	// Letters and invoices from the same template share most words but not the numbers in them,
	// such as dates, amounts and customer numbers.
	numberHashes      = 16
	minNumbers        = 5
	minNumberLikeness = 0.5
	textPrintBytes    = 4 * (minHashes + numberHashes)
	// minPlausibleWords is the share of words that have to look like words. PDFs with fonts of their own
	// often only give numbers of glyphs.
	minPlausibleWords = 0.6
)

// readDocument reads the text of a document and makes a print of it, so that other formats and versions
// of the same text can be found.
func readDocument(ctx context.Context, open *os.File, file foundFile) (details, []byte, error) {
	found := details{}
	if file.size > maxDocumentRead {
		return found, noText, nil
	}
	var text string
	var err error
	switch extension := strings.ToLower(filepath.Ext(file.path)); extension {
	case ".pdf":
		text, found.Title, found.Pages, err = readPDF(ctx, open)
	case ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp", ".epub":
		text, found.Title, found.Pages, err = readOfficeDocument(open, file.size, extension)
	case ".txt", ".md", ".csv", ".rtf":
		text, err = readPlainText(open, extension == ".rtf")
	default: // older binary formats and those of Apple are compared by name
		return found, noText, nil
	}
	if err != nil {
		return found, noText, err
	}
	words := documentWords(text)
	found.Words = len(words)
	if len(words) < minWords || plausibleShare(words) < minPlausibleWords {
		found.Words = 0
		return found, noText, nil
	}
	return found, textPrint(words), nil
}

// documentWords returns the words of a text in lower case, without punctuation.
func documentWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(character rune) bool {
		return !unicode.IsLetter(character) && !unicode.IsDigit(character)
	})
}

func plausibleShare(words []string) float64 {
	plausible := 0
	for _, word := range words {
		hasVowel := strings.ContainsAny(word, "aeiouyäöüàáâèéêìíîòóôùúûæøå")
		if utf8.RuneCountInString(word) <= 20 && (hasVowel || strings.IndexFunc(word, unicode.IsDigit) >= 0 || !isLatin(word)) {
			plausible++
		}
	}
	return float64(plausible) / float64(len(words))
}

func isLatin(word string) bool {
	return strings.IndexFunc(word, func(character rune) bool { return !unicode.Is(unicode.Latin, character) && !unicode.IsDigit(character) }) < 0
}

// textPrint is a MinHash of the groups of words, then one of the numbers: the share of equal values tells
// how much of two texts is the same.
func textPrint(words []string) []byte {
	print := make([]uint32, minHashes+numberHashes)
	for index := range print {
		print[index] = ^uint32(0)
	}
	add := func(part []uint32, value uint64) {
		for index := range part {
			if mixed := uint32(mix(value ^ uint64(index+1)*0x9e3779b97f4a7c15)); mixed < part[index] {
				part[index] = mixed
			}
		}
	}
	key := func(words ...string) uint64 {
		hash := fnv.New64a()
		for _, word := range words {
			hash.Write([]byte(word))
			hash.Write([]byte{0})
		}
		return hash.Sum64()
	}
	for start := 0; start+shingleWords <= len(words); start++ {
		add(print[:minHashes], key(words[start:start+shingleWords]...))
	}
	numbers := map[string]bool{}
	for _, word := range words {
		if strings.IndexFunc(word, unicode.IsDigit) >= 0 {
			numbers[word] = true
		}
	}
	// Too few numbers say nothing, so the part stays empty.
	if len(numbers) >= minNumbers {
		for number := range numbers {
			add(print[minHashes:], key(number))
		}
	}
	data := make([]byte, textPrintBytes)
	for index, value := range print {
		binary.LittleEndian.PutUint32(data[4*index:], value)
	}
	return data
}

// mix spreads the bits of a number (splitmix64).
func mix(value uint64) uint64 {
	value = (value ^ value>>30) * 0xbf58476d1ce4e5b9
	value = (value ^ value>>27) * 0x94d049bb133111eb
	return value ^ value>>31
}

func textLikeness(a, b []byte) float64 {
	if len(a) != textPrintBytes || len(b) != textPrintBytes {
		return 0
	}
	return sameShare(a[:4*minHashes], b[:4*minHashes])
}

// numberLikeness is 1 when one of the texts has too few numbers to tell.
func numberLikeness(a, b []byte) float64 {
	empty := bytes.Repeat([]byte{0xff}, 4*numberHashes)
	if len(a) != textPrintBytes || len(b) != textPrintBytes || bytes.Equal(a[4*minHashes:], empty) || bytes.Equal(b[4*minHashes:], empty) {
		return 1
	}
	return sameShare(a[4*minHashes:], b[4*minHashes:])
}

func sameShare(a, b []byte) float64 {
	same := 0
	for index := 0; index < len(a); index += 4 {
		if bytes.Equal(a[index:index+4], b[index:index+4]) {
			same++
		}
	}
	return float64(same) / float64(len(a)/4)
}

func readPlainText(open io.Reader, isRTF bool) (string, error) {
	data, err := io.ReadAll(io.LimitReader(open, maxDocumentText))
	if err != nil {
		return "", err
	}
	if isRTF {
		data = rtfControl.ReplaceAll(data, []byte(" "))
	}
	if utf8.Valid(data) {
		return string(data), nil
	}
	return latin1(data), nil
}

var rtfControl = regexp.MustCompile(`\\[a-z]+-?\d* ?|\\'[0-9a-f]{2}|[{}]`)

func latin1(data []byte) string {
	runes := make([]rune, len(data))
	for index, value := range data {
		runes[index] = rune(value)
	}
	return string(runes)
}

// The parts of office documents that hold the text, and the elements after which a word ends.
var (
	officeText = map[string]*regexp.Regexp{
		".docx": regexp.MustCompile(`^word/(document|footnotes|endnotes)\.xml$`),
		".xlsx": regexp.MustCompile(`^xl/sharedStrings\.xml$`),
		".pptx": regexp.MustCompile(`^ppt/slides/slide\d+\.xml$`),
		".odt":  regexp.MustCompile(`^content\.xml$`),
		".ods":  regexp.MustCompile(`^content\.xml$`),
		".odp":  regexp.MustCompile(`^content\.xml$`),
		".epub": regexp.MustCompile(`\.x?html?$`),
	}
	wordEnds = []string{"p", "br", "tab", "tc", "si", "h", "li", "div", "td", "tr", "s", "line-break", "title", "cr"}
)

func readOfficeDocument(open io.ReaderAt, size int64, extension string) (text, title string, pages int, err error) {
	archive, err := zip.NewReader(open, size)
	if err != nil {
		return "", "", 0, err
	}
	var all strings.Builder
	for _, part := range archive.File {
		switch {
		case officeText[extension].MatchString(part.Name):
			if all.Len() < maxDocumentText {
				if err := xmlText(part, &all, nil); err != nil {
					return "", "", 0, err
				}
				all.WriteByte(' ')
			}
		case part.Name == "docProps/core.xml" || part.Name == "meta.xml":
			var found strings.Builder
			_ = xmlText(part, &found, []string{"title"})
			title = strings.TrimSpace(found.String())
		case part.Name == "docProps/app.xml":
			var found strings.Builder
			_ = xmlText(part, &found, []string{"Pages", "Slides"})
			pages = number(strings.TrimSpace(found.String()))
		}
	}
	if extension == ".pptx" && pages == 0 {
		pages = len(slices.DeleteFunc(slices.Clone(archive.File), func(part *zip.File) bool { return !officeText[".pptx"].MatchString(part.Name) }))
	}
	return all.String(), title, pages, nil
}

func number(text string) int {
	result := 0
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return 0
		}
		result = result*10 + int(digit-'0')
	}
	return result
}

// xmlText writes the text of a part. With only, it takes the text of those elements only.
func xmlText(part *zip.File, out *strings.Builder, only []string) error {
	reader, err := part.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	decoder := xml.NewDecoder(io.LimitReader(reader, maxDocumentText))
	decoder.Strict = false
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	depth := 0 // inside one of the wanted elements
	for out.Len() < maxDocumentText {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch element := token.(type) {
		case xml.StartElement:
			if slices.Contains(only, element.Name.Local) {
				depth++
			}
		case xml.EndElement:
			if slices.Contains(only, element.Name.Local) {
				depth--
			}
			if slices.Contains(wordEnds, element.Name.Local) {
				out.WriteByte(' ')
			}
		case xml.CharData:
			if only == nil || depth > 0 {
				out.Write(element)
			}
		}
	}
	return nil
}

func hexBytes(text []byte) []byte {
	digits := bytes.Map(func(character rune) rune {
		if unicode.Is(unicode.ASCII_Hex_Digit, character) {
			return character
		}
		return -1
	}, text)
	if len(digits)%2 == 1 {
		digits = append(digits, '0')
	}
	result := make([]byte, len(digits)/2)
	for index := range result {
		high, low := hexValue(digits[2*index]), hexValue(digits[2*index+1])
		result[index] = high<<4 | low
	}
	return result
}

func hexValue(digit byte) byte {
	switch {
	case digit >= 'a':
		return digit - 'a' + 10
	case digit >= 'A':
		return digit - 'A' + 10
	}
	return digit - '0'
}

// isSameDocument tells whether two documents hold the same text, or else have the same name in different formats.
func isSameDocument(a, b analyzedFile) bool {
	if hasText(a) && hasText(b) {
		return textLikeness(a.prints, b.prints) >= minTextLikeness && numberLikeness(a.prints, b.prints) >= minNumberLikeness
	}
	// Without text, for example in a scan, the name has to do. Only different formats count, because
	// documents with the same name and format in different folders are often different ones.
	name := plainName(a.path)
	return utf8.RuneCountInString(name) >= 4 && name == plainName(b.path) &&
		!strings.EqualFold(filepath.Ext(a.path), filepath.Ext(b.path))
}

// groupDocuments puts each document into the group of the best one that holds the same. Only documents that
// agree in a band of the print, or have the same name, are compared.
func groupDocuments(ctx context.Context, s *store) error {
	documents, err := s.analyzed(kindDocument)
	if err != nil {
		return err
	}
	candidates := map[string][]int{}
	keys := func(file analyzedFile) []string {
		result := []string{"name " + plainName(file.path)}
		if hasText(file) {
			size := 4 * minHashes / hashBands
			for band := range hashBands {
				result = append(result, string(rune('a'+band))+string(file.prints[band*size:(band+1)*size]))
			}
		}
		return result
	}
	for index, file := range documents {
		for _, key := range keys(file) {
			candidates[key] = append(candidates[key], index)
		}
	}
	order := make([]int, len(documents))
	for index := range order {
		order[index] = index
	}
	slices.SortStableFunc(order, func(a, b int) int { return criteria[kindDocument].compare(documents[a], documents[b]) })
	isGrouped := make([]bool, len(documents))
	groups := [][]analyzedFile{}
	for _, best := range order {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if isGrouped[best] {
			continue
		}
		isGrouped[best] = true
		group := []analyzedFile{documents[best]}
		for _, key := range keys(documents[best]) {
			for _, other := range candidates[key] {
				if !isGrouped[other] && isSameDocument(documents[best], documents[other]) {
					isGrouped[other] = true
					group = append(group, documents[other])
				}
			}
		}
		if len(group) > 1 {
			groups = append(groups, group)
		}
	}
	return s.saveSimilar(kindDocument, groups)
}
