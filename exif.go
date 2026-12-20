package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"time"
)

// exif holds what a camera writes into its photos.
type exif struct {
	orientation int
	taken       time.Time
	camera      string
	hasLocation bool
}

// readStart returns the part of a file that usually holds its metadata.
func readStart(file io.Reader) []byte {
	start := make([]byte, 256<<10)
	count, _ := io.ReadFull(file, start)
	return start[:count]
}

// readExif finds the Exif data in the start of a JPEG, HEIC, TIFF or raw file.
func readExif(data []byte) exif {
	if bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*")) {
		return parseTIFF(data)
	}
	if bytes.HasPrefix(data, []byte{0xFF, 0xD8}) {
		return parseTIFF(jpegExif(data))
	}
	for _, header := range []string{"Exif\x00\x00II*\x00", "Exif\x00\x00MM\x00*"} {
		if index := bytes.Index(data, []byte(header)); index >= 0 {
			return parseTIFF(data[index+6:])
		}
	}
	return exif{orientation: 1}
}

func jpegExif(data []byte) []byte {
	for position := 2; position+4 <= len(data) && data[position] == 0xFF; {
		marker := data[position+1]
		length := int(binary.BigEndian.Uint16(data[position+2:]))
		if marker == 0xDA || length < 2 || position+2+length > len(data) {
			break
		}
		if segment := data[position+4 : position+2+length]; marker == 0xE1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return segment[6:]
		}
		position += 2 + length
	}
	return nil
}

type tiff struct {
	data  []byte
	order binary.ByteOrder
}

// tags calls visit with the 12 bytes of every entry in a directory.
func (t tiff) tags(start uint32, visit func(tag uint16, entry []byte)) {
	if int64(start)+2 > int64(len(t.data)) {
		return
	}
	entries := t.data[start+2:]
	for range t.order.Uint16(t.data[start:]) {
		if len(entries) < 12 {
			return
		}
		visit(t.order.Uint16(entries), entries[:12])
		entries = entries[12:]
	}
}

func (t tiff) text(entry []byte) string {
	length := int64(t.order.Uint32(entry[4:]))
	value := entry[8:12]
	if length > 4 {
		start := int64(t.order.Uint32(entry[8:]))
		if length > 1000 || start+length > int64(len(t.data)) {
			return ""
		}
		value = t.data[start : start+length]
	}
	text, _, _ := strings.Cut(string(value), "\x00")
	return strings.TrimSpace(strings.ToValidUTF8(text, ""))
}

func parseTIFF(data []byte) exif {
	result := exif{orientation: 1}
	if len(data) < 8 {
		return result
	}
	t := tiff{data, binary.LittleEndian}
	if data[0] == 'M' {
		t.order = binary.BigEndian
	}
	taken, fraction := "", ""
	t.tags(t.order.Uint32(data[4:]), func(tag uint16, entry []byte) {
		switch tag {
		case 0x0110:
			result.camera = t.text(entry)
		case 0x0112:
			result.orientation = int(t.order.Uint16(entry[8:]))
		case 0x8769:
			t.tags(t.order.Uint32(entry[8:]), func(tag uint16, entry []byte) {
				switch tag {
				case 0x9003:
					taken = t.text(entry)
				case 0x9291:
					fraction = t.text(entry)
				}
			})
		case 0x8825:
			t.tags(t.order.Uint32(entry[8:]), func(tag uint16, _ []byte) {
				result.hasLocation = result.hasLocation || tag == 2 // the latitude
			})
		}
	})
	// The zone is unknown, so the time only compares with other photos.
	result.taken, _ = time.Parse("2006:01:02 15:04:05", taken)
	if part, err := time.ParseDuration("0." + fraction + "s"); err == nil && !result.taken.IsZero() {
		result.taken = result.taken.Add(part)
	}
	return result
}

// heifSize returns the size of the largest picture that is described in a HEIC or AVIF file.
func heifSize(data []byte) (width, height int) {
	for {
		index := bytes.Index(data, []byte("ispe"))
		if index < 0 || index+16 > len(data) {
			return width, height
		}
		w, h := int(binary.BigEndian.Uint32(data[index+8:])), int(binary.BigEndian.Uint32(data[index+12:]))
		if w < 1<<16 && h < 1<<16 && w*h > width*height {
			width, height = w, h
		}
		data = data[index+4:]
	}
}
