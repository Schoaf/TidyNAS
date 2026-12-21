package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// A small reader for the text of PDF files. It follows the pages to their content and fonts, and uses the
// table of characters that most programs put into their fonts (ToUnicode).

type (
	pdfRef  int
	pdfName string
	pdfDict map[string]any
	// pdfKeyword is an operator in a content stream, or true, false and null.
	pdfKeyword string
)

type pdfObject struct {
	value  any
	stream []byte // still packed
}

type pdfLexer struct {
	data  []byte
	at    int
	depth int
}

// maxPDFDepth limits nested arrays and dictionaries, so that a broken file can't use up the stack.
const maxPDFDepth = 64

func isPDFSpace(character byte) bool {
	return character == ' ' || character == '\n' || character == '\r' || character == '\t' || character == '\f' || character == 0
}

func isPDFDelimiter(character byte) bool {
	return strings.IndexByte("()<>[]{}/%", character) >= 0
}

func (l *pdfLexer) skipSpace() {
	for l.at < len(l.data) {
		switch {
		case isPDFSpace(l.data[l.at]):
			l.at++
		case l.data[l.at] == '%':
			for l.at < len(l.data) && l.data[l.at] != '\n' && l.data[l.at] != '\r' {
				l.at++
			}
		default:
			return
		}
	}
}

// value reads the next value. It returns nil at the end, and the closing ">>" and "]" as keywords.
func (l *pdfLexer) value() any {
	l.skipSpace()
	if l.at >= len(l.data) || l.depth > maxPDFDepth {
		return nil
	}
	l.depth++
	defer func() { l.depth-- }()
	switch character := l.data[l.at]; {
	case character == '(':
		return l.literal()
	case character == '<' && l.at+1 < len(l.data) && l.data[l.at+1] == '<':
		l.at += 2
		dictionary := pdfDict{}
		for {
			key := l.value()
			name, isName := key.(pdfName)
			if !isName {
				return dictionary // ">>" or the end
			}
			dictionary[string(name)] = l.value()
		}
	case character == '<':
		end := bytes.IndexByte(l.data[l.at:], '>')
		if end < 0 {
			l.at = len(l.data)
			return nil
		}
		text := hexBytes(l.data[l.at+1 : l.at+end])
		l.at += end + 1
		return text
	case character == '>' && l.at+1 < len(l.data) && l.data[l.at+1] == '>':
		l.at += 2
		return pdfKeyword(">>")
	case character == '[':
		l.at++
		array := []any{}
		for {
			item := l.value()
			if item == nil || item == pdfKeyword("]") {
				return array
			}
			array = append(array, item)
		}
	case character == ']':
		l.at++
		return pdfKeyword("]")
	case character == '/':
		l.at++
		return pdfName(l.word())
	case character == '{' || character == '}' || character == ')' || character == '>':
		l.at++
		return pdfKeyword(string(character))
	}
	word := l.word()
	number, err := strconv.ParseFloat(word, 64)
	if err != nil {
		return pdfKeyword(word)
	}
	// "12 0 R" is a reference to an object.
	if save := l.at; number == float64(int(number)) {
		l.skipSpace()
		generation := l.word()
		l.skipSpace()
		if _, err := strconv.Atoi(generation); err == nil && l.at < len(l.data) && l.data[l.at] == 'R' &&
			(l.at+1 == len(l.data) || isPDFSpace(l.data[l.at+1]) || isPDFDelimiter(l.data[l.at+1])) {
			l.at++
			return pdfRef(number)
		}
		l.at = save
	}
	return number
}

func (l *pdfLexer) word() string {
	start := l.at
	for l.at < len(l.data) && !isPDFSpace(l.data[l.at]) && !isPDFDelimiter(l.data[l.at]) {
		l.at++
	}
	if l.at == start && l.at < len(l.data) {
		l.at++ // a lone delimiter
	}
	return string(l.data[start:l.at])
}

func (l *pdfLexer) literal() []byte {
	var piece []byte
	depth := 0
	for l.at < len(l.data) {
		character := l.data[l.at]
		l.at++
		switch {
		case character == '\\' && l.at < len(l.data):
			escaped := l.data[l.at]
			l.at++
			switch escaped {
			case 'n', 'r', 't', 'f', 'b':
				piece = append(piece, ' ')
			case '\r', '\n':
			case '0', '1', '2', '3', '4', '5', '6', '7':
				value := int(escaped - '0')
				for count := 0; count < 2 && l.at < len(l.data) && l.data[l.at] >= '0' && l.data[l.at] <= '7'; count++ {
					value = value*8 + int(l.data[l.at]-'0')
					l.at++
				}
				piece = append(piece, byte(value))
			default:
				piece = append(piece, escaped)
			}
			continue
		case character == '(':
			depth++
			if depth == 1 {
				continue
			}
		case character == ')':
			depth--
			if depth == 0 {
				return piece
			}
		}
		piece = append(piece, character)
	}
	return piece
}

var pdfObjectStart = regexp.MustCompile(`(\d+)\s+\d+\s+obj\b`)

type pdfFile struct {
	objects map[int]pdfObject
}

func parsePDF(data []byte) *pdfFile {
	file := &pdfFile{objects: map[int]pdfObject{}}
	for _, match := range pdfObjectStart.FindAllSubmatchIndex(data, -1) {
		number, _ := strconv.Atoi(string(data[match[2]:match[3]]))
		lexer := &pdfLexer{data: data, at: match[1]}
		object := pdfObject{value: lexer.value()}
		lexer.skipSpace()
		if bytes.HasPrefix(data[lexer.at:], []byte("stream")) {
			start := lexer.at + len("stream")
			if start < len(data) && data[start] == '\r' {
				start++
			}
			if start < len(data) && data[start] == '\n' {
				start++
			}
			end := bytes.Index(data[start:], []byte("endstream"))
			if end < 0 {
				end = len(data) - start
			}
			object.stream = bytes.TrimRight(data[start:start+end], "\r\n")
		}
		file.objects[number] = object
	}
	// Newer files pack small objects into object streams.
	for _, object := range file.objects {
		if dictionary, _ := object.value.(pdfDict); dictionary["Type"] == pdfName("ObjStm") {
			file.unpackObjects(object)
		}
	}
	return file
}

func (f *pdfFile) unpackObjects(object pdfObject) {
	dictionary := object.value.(pdfDict)
	data := f.content(object)
	count, _ := f.resolve(dictionary["N"]).(float64)
	first, _ := f.resolve(dictionary["First"]).(float64)
	if int(first) > len(data) {
		return
	}
	header := &pdfLexer{data: data[:int(first)]}
	for range int(count) {
		number, isNumber := header.value().(float64)
		offset, isOffset := header.value().(float64)
		if !isNumber || !isOffset || int(first+offset) >= len(data) {
			return
		}
		if _, isKnown := f.objects[int(number)]; !isKnown {
			f.objects[int(number)] = pdfObject{value: (&pdfLexer{data: data, at: int(first + offset)}).value()}
		}
	}
}

func (f *pdfFile) resolve(value any) any {
	for range 10 { // a reference can lead to another one
		ref, isRef := value.(pdfRef)
		if !isRef {
			return value
		}
		value = f.objects[int(ref)].value
	}
	return nil
}

func (f *pdfFile) dict(value any) pdfDict {
	dictionary, _ := f.resolve(value).(pdfDict)
	return dictionary
}

// content unpacks a stream. Text is only in streams without a filter or with the common FlateDecode.
func (f *pdfFile) content(object pdfObject) []byte {
	dictionary, _ := object.value.(pdfDict)
	switch filter := f.resolve(dictionary["Filter"]).(type) {
	case nil:
		return object.stream
	case pdfName:
		if filter != "FlateDecode" {
			return nil
		}
	case []any:
		if len(filter) != 1 || f.resolve(filter[0]) != pdfName("FlateDecode") {
			return nil
		}
	default:
		return nil
	}
	reader, err := zlib.NewReader(bytes.NewReader(object.stream))
	if err != nil {
		return nil
	}
	defer reader.Close()
	data, _ := io.ReadAll(io.LimitReader(reader, maxDocumentText*4))
	return data
}

func (f *pdfFile) streamOf(value any) []byte {
	if ref, isRef := value.(pdfRef); isRef {
		return f.content(f.objects[int(ref)])
	}
	return nil
}

// pdfFont turns the codes of a string into text.
type pdfFont struct {
	codeLength int
	characters map[string]string // nil: one byte per character
}

func (font *pdfFont) decode(piece []byte) string {
	if font == nil || font.characters == nil {
		return latin1(piece)
	}
	var text strings.Builder
	for index := 0; index+font.codeLength <= len(piece); index += font.codeLength {
		text.WriteString(font.characters[string(piece[index:index+font.codeLength])])
	}
	return text.String()
}

func (f *pdfFile) font(value any) *pdfFont {
	dictionary := f.dict(value)
	if cmap := f.streamOf(dictionary["ToUnicode"]); cmap != nil {
		return parseCMap(cmap)
	}
	// Fonts with codes of two bytes are useless without their table.
	if dictionary["Subtype"] == pdfName("Type0") {
		return &pdfFont{codeLength: 2, characters: map[string]string{}}
	}
	return nil
}

func parseCMap(data []byte) *pdfFont {
	font := &pdfFont{codeLength: 1, characters: map[string]string{}}
	lexer := &pdfLexer{data: data}
	var operands []any
	section := ""
	for {
		value := lexer.value()
		if value == nil {
			return font
		}
		keyword, isKeyword := value.(pdfKeyword)
		if !isKeyword {
			if section != "" {
				operands = append(operands, value)
			}
			continue
		}
		switch keyword {
		case "begincodespacerange", "beginbfchar", "beginbfrange":
			section, operands = string(keyword), nil
		case "endcodespacerange":
			if low, isBytes := firstOf(operands).([]byte); isBytes && len(low) > 0 {
				font.codeLength = len(low)
			}
			section = ""
		case "endbfchar":
			for index := 0; index+1 < len(operands); index += 2 {
				code, isCode := operands[index].([]byte)
				text, isText := operands[index+1].([]byte)
				if isCode && isText {
					font.characters[string(code)] = utf16Text(text)
				}
			}
			section = ""
		case "endbfrange":
			for index := 0; index+2 < len(operands); index += 3 {
				low, isLow := operands[index].([]byte)
				high, isHigh := operands[index+1].([]byte)
				if !isLow || !isHigh || len(low) != len(high) || len(low) == 0 {
					continue
				}
				first, last := codeNumber(low), codeNumber(high)
				for code := first; code <= last && code-first < 65536; code++ {
					key := codeBytes(code, len(low))
					switch target := operands[index+2].(type) {
					case []byte:
						if len(target) >= 2 {
							shifted := append([]byte{}, target...)
							shifted[len(shifted)-1] += byte(code - first) // the last byte counts up
							font.characters[key] = utf16Text(shifted)
						}
					case []any:
						if offset := code - first; offset < len(target) {
							if text, isText := target[offset].([]byte); isText {
								font.characters[key] = utf16Text(text)
							}
						}
					}
				}
			}
			section = ""
		}
	}
}

func firstOf(values []any) any {
	if len(values) == 0 {
		return nil
	}
	return values[0]
}

func codeNumber(code []byte) int {
	result := 0
	for _, part := range code {
		result = result<<8 | int(part)
	}
	return result
}

func codeBytes(number, length int) string {
	result := make([]byte, length)
	for index := length - 1; index >= 0; index-- {
		result[index] = byte(number)
		number >>= 8
	}
	return string(result)
}

func utf16Text(data []byte) string {
	units := make([]uint16, len(data)/2)
	for index := range units {
		units[index] = uint16(data[2*index])<<8 | uint16(data[2*index+1])
	}
	return string(utf16.Decode(units))
}

// pdfString decodes a text string of the document itself: UTF-16 when it starts with its mark, else one byte per character.
func pdfString(piece []byte) string {
	if len(piece) >= 2 && piece[0] == 0xfe && piece[1] == 0xff {
		return utf16Text(piece[2:])
	}
	return latin1(piece)
}

// readPDF returns the text of the pages, the title and the number of pages.
func readPDF(ctx context.Context, open io.Reader) (text, title string, pages int, err error) {
	data, err := io.ReadAll(io.LimitReader(open, maxDocumentRead))
	if err != nil {
		return "", "", 0, err
	}
	file := parsePDF(data)
	if start := bytes.LastIndex(data, []byte("trailer")); start >= 0 {
		trailer, _ := (&pdfLexer{data: data, at: start + len("trailer")}).value().(pdfDict)
		title = file.title(trailer["Info"])
	}
	var all strings.Builder
	for _, number := range slices.Sorted(maps.Keys(file.objects)) {
		if ctx.Err() != nil {
			return "", "", 0, ctx.Err()
		}
		if all.Len() >= maxDocumentText {
			break
		}
		object := file.objects[number]
		page, _ := object.value.(pdfDict)
		if page["Type"] == pdfName("XRef") && title == "" {
			title = file.title(page["Info"])
		}
		if page["Type"] != pdfName("Page") {
			continue
		}
		pages++
		file.pageText(page, &all)
		all.WriteByte(' ')
	}
	return all.String(), title, pages, nil
}

// title reads the title from the information about the document.
func (f *pdfFile) title(info any) string {
	if found, isText := f.resolve(f.dict(info)["Title"]).([]byte); isText {
		return strings.TrimSpace(pdfString(found))
	}
	return ""
}

func (f *pdfFile) pageText(page pdfDict, out *strings.Builder) {
	// Pages can take their resources from the tree above them.
	resources := f.dict(page["Resources"])
	for parent, depth := f.dict(page["Parent"]), 0; resources == nil && parent != nil && depth < 32; parent, depth = f.dict(parent["Parent"]), depth+1 {
		resources = f.dict(parent["Resources"])
	}
	fonts := map[string]*pdfFont{}
	for name, value := range f.dict(resources["Font"]) {
		fonts[name] = f.font(value)
	}
	var content []byte
	switch contents := f.resolve(page["Contents"]).(type) {
	case []any:
		for _, part := range contents {
			content = append(append(content, f.streamOf(part)...), '\n')
		}
	default:
		content = f.streamOf(page["Contents"])
	}
	showText(content, fonts, out)
}

// minWordGap is the gap in a TJ array, in thousandths of the font size, from which on it counts as a space.
const minWordGap = 200

func showText(content []byte, fonts map[string]*pdfFont, out *strings.Builder) {
	lexer := &pdfLexer{data: content}
	var operands []any
	var font *pdfFont
	for out.Len() < maxDocumentText {
		value := lexer.value()
		if value == nil {
			return
		}
		keyword, isKeyword := value.(pdfKeyword)
		if !isKeyword {
			operands = append(operands, value)
			continue
		}
		switch keyword {
		case "Tf":
			if len(operands) >= 2 {
				if name, isName := operands[len(operands)-2].(pdfName); isName {
					font = fonts[string(name)]
				}
			}
		case "Tj", "'", "\"":
			if keyword != "Tj" {
				out.WriteByte(' ')
			}
			if piece, isPiece := lastOf(operands).([]byte); isPiece {
				out.WriteString(font.decode(piece))
			}
		case "TJ":
			if array, isArray := lastOf(operands).([]any); isArray {
				for _, item := range array {
					switch item := item.(type) {
					case []byte:
						out.WriteString(font.decode(item))
					case float64:
						if item <= -minWordGap {
							out.WriteByte(' ')
						}
					}
				}
			}
		case "Td", "TD", "T*", "ET":
			out.WriteByte(' ')
		case "ID": // the data of an inline picture
			end := bytes.Index(content[lexer.at:], []byte("EI"))
			if end < 0 {
				return
			}
			lexer.at += end + 2
		}
		operands = operands[:0]
	}
}

func lastOf(values []any) any {
	if len(values) == 0 {
		return nil
	}
	return values[len(values)-1]
}
