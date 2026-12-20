package main

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"time"
)

// stream is what the header of a video or music file says about it.
type stream struct {
	duration      float64 // in seconds
	width, height int
	created       time.Time
}

var errNoHeader = errors.New("unknown or damaged container")

// maxHeader limits how much of a header is read into memory.
const maxHeader = 64 << 20

// mp4Boxes calls visit for each box in data.
func mp4Boxes(data []byte, visit func(kind string, content []byte)) {
	for len(data) >= 8 {
		size := uint64(binary.BigEndian.Uint32(data))
		start := uint64(8)
		if size == 1 && len(data) >= 16 {
			size, start = binary.BigEndian.Uint64(data[8:]), 16
		} else if size == 0 {
			size = uint64(len(data))
		}
		if size < start || size > uint64(len(data)) {
			return
		}
		visit(string(data[4:8]), data[start:size])
		data = data[size:]
	}
}

// mp4Header returns the content of the box "moov", which can be at the start or at the end.
func mp4Header(file io.ReaderAt, size int64) ([]byte, error) {
	for position := int64(0); position+8 <= size; {
		head := make([]byte, 16)
		if count, err := file.ReadAt(head, position); count < 8 {
			return nil, err
		}
		length, start := int64(binary.BigEndian.Uint32(head)), int64(8)
		if length == 1 {
			length, start = int64(binary.BigEndian.Uint64(head[8:])), 16
		} else if length == 0 {
			length = size - position
		}
		if length < start || length > size-position {
			return nil, errNoHeader
		}
		if string(head[4:8]) == "moov" {
			if length > maxHeader {
				return nil, errNoHeader
			}
			content := make([]byte, length-start)
			_, err := io.ReadFull(io.NewSectionReader(file, position+start, length-start), content)
			return content, err
		}
		position += length
	}
	return nil, errNoHeader
}

func parseMP4(header []byte) (stream, error) {
	result := stream{}
	mp4Boxes(header, func(kind string, content []byte) {
		switch {
		case kind == "mvhd" && len(content) >= 20 && content[0] == 0:
			result.setMP4Times(uint64(binary.BigEndian.Uint32(content[4:])), binary.BigEndian.Uint32(content[12:]),
				uint64(binary.BigEndian.Uint32(content[16:])))
		case kind == "mvhd" && len(content) >= 32 && content[0] == 1:
			result.setMP4Times(binary.BigEndian.Uint64(content[4:]), binary.BigEndian.Uint32(content[20:]), binary.BigEndian.Uint64(content[24:]))
		case kind == "trak":
			mp4Boxes(content, func(kind string, content []byte) {
				// The size is at the end of the box, as numbers with 16 bits after the point.
				if kind == "tkhd" && len(content) >= 84 {
					end := content[len(content)-8:]
					width, height := int(binary.BigEndian.Uint16(end)), int(binary.BigEndian.Uint16(end[4:]))
					if width*height > result.width*result.height {
						result.width, result.height = width, height
					}
				}
			})
		}
	})
	if result.duration <= 0 {
		return result, errNoHeader
	}
	return result, nil
}

func (s *stream) setMP4Times(created uint64, scale uint32, duration uint64) {
	if scale > 0 && duration < math.MaxUint32*uint64(scale) {
		s.duration = float64(duration) / float64(scale)
	}
	const from1904To1970 = 2082844800
	if created > from1904To1970 && created < from1904To1970+1<<32 {
		s.created = time.Unix(int64(created-from1904To1970), 0).UTC()
	}
}

// mkvNumber reads a number with a variable length. Element names keep the marker of the length.
func mkvNumber(data []byte, keepsMarker bool) (value uint64, length int, isUnknown bool) {
	if len(data) == 0 || data[0] == 0 {
		return 0, 0, false
	}
	length = 1
	for mask := byte(0x80); data[0]&mask == 0; mask >>= 1 {
		length++
	}
	if len(data) < length {
		return 0, 0, false
	}
	for _, part := range data[:length] {
		value = value<<8 | uint64(part)
	}
	marker := uint64(1) << (7 * length)
	isUnknown = value == marker<<1-1
	if !keepsMarker {
		value &^= marker
	}
	return value, length, isUnknown
}

const (
	mkvSegment  = 0x18538067
	mkvInfo     = 0x1549A966
	mkvScale    = 0x2AD7B1
	mkvDuration = 0x4489
	mkvTracks   = 0x1654AE6B
	mkvTrack    = 0xAE
	mkvVideo    = 0xE0
	mkvWidth    = 0xB0
	mkvHeight   = 0xBA
	mkvCluster  = 0x1F43B675
)

// parseMKV reads the start of a Matroska or WebM file. Everything needed comes before the first cluster.
func parseMKV(data []byte) (stream, error) {
	result, scale, duration := stream{}, uint64(1_000_000), 0.0
	isDone := false
	number := func(content []byte) uint64 {
		value := uint64(0)
		for _, part := range content[:min(8, len(content))] {
			value = value<<8 | uint64(part)
		}
		return value
	}
	var walk func(data []byte)
	walk = func(data []byte) {
		width, height := 0, 0
		for len(data) > 0 && !isDone {
			id, idLength, _ := mkvNumber(data, true)
			if idLength == 0 {
				return
			}
			size, sizeLength, isUnknown := mkvNumber(data[idLength:], false)
			if sizeLength == 0 {
				return
			}
			content := data[idLength+sizeLength:]
			if !isUnknown && size < uint64(len(content)) {
				content = content[:size]
			}
			switch id {
			case mkvSegment, mkvInfo, mkvTracks, mkvTrack, mkvVideo:
				walk(content)
			case mkvScale:
				scale = number(content)
			case mkvDuration:
				if len(content) == 4 {
					duration = float64(math.Float32frombits(uint32(number(content))))
				} else if len(content) == 8 {
					duration = math.Float64frombits(number(content))
				}
			case mkvWidth:
				width = int(number(content) & 0xFFFF)
			case mkvHeight:
				height = int(number(content) & 0xFFFF)
			case mkvCluster:
				isDone = true
			}
			data = data[idLength+sizeLength+len(content):]
		}
		if width*height > result.width*result.height {
			result.width, result.height = width, height
		}
	}
	walk(data)
	result.duration = duration * float64(scale) / 1e9
	if !(result.duration > 0) || math.IsInf(result.duration, 0) {
		return result, errNoHeader
	}
	return result, nil
}

func parseAVI(data []byte) (stream, error) {
	// RIFF, size, "AVI ", LIST, size, "hdrl", "avih", size, then the numbers.
	if len(data) < 72 || string(data[:4]) != "RIFF" || string(data[8:12]) != "AVI " || string(data[24:28]) != "avih" {
		return stream{}, errNoHeader
	}
	number := func(index int) int64 { return int64(binary.LittleEndian.Uint32(data[32+4*index:])) }
	result := stream{duration: float64(number(0)) * float64(number(4)) / 1e6, width: int(number(8)), height: int(number(9))}
	if result.duration <= 0 {
		return result, errNoHeader
	}
	return result, nil
}
