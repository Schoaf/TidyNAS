package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/dhowden/tag"
)

const kindMusic = "music"

func readMusic(ctx context.Context, open *os.File, file foundFile) (details, []byte, error) {
	found := details{}
	extension := strings.ToLower(filepath.Ext(file.path))
	found.IsLossless = slices.Contains([]string{".flac", ".wav", ".aiff", ".aif", ".ape", ".alac", ".dsf"}, extension)
	if _, err := open.Seek(0, io.SeekStart); err != nil {
		return found, nil, err
	}
	if tags, err := tag.ReadFrom(open); err == nil {
		clean := func(text string) string {
			return strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", " "), ""))
		}
		found.Artist, found.Title, found.Album = clean(tags.Artist()), clean(tags.Title()), clean(tags.Album())
		found.IsLossless = found.IsLossless || tags.FileType() == tag.ALAC
	}
	duration, err := audioLength(open, file.size)
	if err != nil {
		var asked stream
		if asked, err = askFFmpeg(ctx, file.path); err != nil {
			return found, nil, err
		}
		duration = asked.duration
	}
	found.Duration = duration
	return found, []byte{1}, nil
}

// audioLength reads the length in seconds from the header of the usual formats.
func audioLength(file io.ReaderAt, size int64) (float64, error) {
	offset := int64(0)
	head := make([]byte, 10)
	if _, err := file.ReadAt(head, 0); err != nil {
		return 0, errNoHeader
	}
	if bytes.HasPrefix(head, []byte("ID3")) {
		// The length of the tag has 7 bits in each byte.
		offset = 10 + int64(head[6]&0x7F)<<21 + int64(head[7]&0x7F)<<14 + int64(head[8]&0x7F)<<7 + int64(head[9]&0x7F)
	}
	start := make([]byte, 64<<10)
	count, err := file.ReadAt(start, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	start = start[:count]
	seconds := 0.0
	switch {
	case bytes.HasPrefix(start, []byte("fLaC")) && len(start) >= 26:
		packed := binary.BigEndian.Uint64(start[18:]) // 20 bits sample rate, 8 bits format, 36 bits samples
		seconds = float64(packed&(1<<36-1)) / float64(packed>>44)
	case bytes.HasPrefix(start, []byte("OggS")):
		seconds = oggLength(file, start, size)
	case bytes.HasPrefix(start, []byte("RIFF")) && len(start) >= 36 && string(start[8:16]) == "WAVEfmt ":
		seconds = float64(size-44) / float64(binary.LittleEndian.Uint32(start[28:]))
	case len(start) >= 12 && string(start[4:8]) == "ftyp":
		header, err := mp4Header(file, size)
		if err != nil {
			return 0, err
		}
		found, err := parseMP4(header)
		return found.duration, err
	default:
		seconds = mp3Length(start, size-offset)
	}
	if !(seconds > 0) || math.IsInf(seconds, 0) {
		return 0, errNoHeader
	}
	return seconds, nil
}

// oggLength divides the position of the last page by the sample rate.
func oggLength(file io.ReaderAt, start []byte, size int64) float64 {
	rate := 0.0
	if index := bytes.Index(start, []byte("\x01vorbis")); index >= 0 && index+16 <= len(start) {
		rate = float64(binary.LittleEndian.Uint32(start[index+12:]))
	} else if bytes.Contains(start, []byte("OpusHead")) {
		rate = 48000
	}
	end := make([]byte, min(size, 128<<10))
	if _, err := file.ReadAt(end, size-int64(len(end))); err != nil && !errors.Is(err, io.EOF) {
		return 0
	}
	last := bytes.LastIndex(end, []byte("OggS"))
	if last < 0 || last+14 > len(end) || rate == 0 {
		return 0
	}
	return float64(binary.LittleEndian.Uint64(end[last+6:])) / rate
}

var (
	mp3Bitrates = map[bool][3][16]int{ // by whether it is MPEG 1, then by layer 1 to 3, in kbit/s
		true: {
			{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448},
			{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384},
			{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320},
		},
		false: {
			{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256},
			{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
			{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
		},
	}
	mp3Rates = [3]int{44100, 48000, 32000}
)

type mp3Frame struct {
	bitrate, rate, samples, length int
}

func parseMP3Frame(data []byte) (mp3Frame, bool) {
	if len(data) < 4 || data[0] != 0xFF || data[1]&0xE0 != 0xE0 {
		return mp3Frame{}, false
	}
	version, layer := data[1]>>3&3, 4-int(data[1]>>1&3) // version: 0 is MPEG 2.5, 2 is MPEG 2, 3 is MPEG 1
	rateIndex := data[2] >> 2 & 3
	if version == 1 || layer == 4 || rateIndex == 3 {
		return mp3Frame{}, false
	}
	isFirst := version == 3
	frame := mp3Frame{bitrate: mp3Bitrates[isFirst][layer-1][data[2]>>4] * 1000, rate: mp3Rates[rateIndex], samples: 1152}
	switch version {
	case 2:
		frame.rate /= 2
	case 0:
		frame.rate /= 4
	}
	if layer == 1 {
		frame.samples = 384
	} else if layer == 3 && !isFirst {
		frame.samples = 576
	}
	padding := int(data[2] >> 1 & 1)
	frame.length = frame.samples/8*frame.bitrate/frame.rate + padding
	if layer == 1 {
		frame.length = (12*frame.bitrate/frame.rate + padding) * 4
	}
	return frame, frame.bitrate > 0
}

// mp3Length uses the number of frames if an encoder wrote it down, else the bitrate.
func mp3Length(data []byte, size int64) float64 {
	for position := 0; position+4 <= len(data); position++ {
		frame, isFrame := parseMP3Frame(data[position:])
		if !isFrame || position+frame.length >= len(data) {
			continue
		}
		if _, isFollowed := parseMP3Frame(data[position+frame.length:]); !isFollowed {
			continue // these bytes only looked like a frame
		}
		content := data[position : position+frame.length]
		for _, name := range []string{"Xing", "Info"} {
			if index := bytes.Index(content, []byte(name)); index >= 0 && index+12 <= len(content) && content[index+7]&1 != 0 {
				return float64(binary.BigEndian.Uint32(content[index+8:])) * float64(frame.samples) / float64(frame.rate)
			}
		}
		if index := bytes.Index(content, []byte("VBRI")); index >= 0 && index+18 <= len(content) {
			return float64(binary.BigEndian.Uint32(content[index+14:])) * float64(frame.samples) / float64(frame.rate)
		}
		return float64(size-int64(position)) * 8 / float64(frame.bitrate)
	}
	return 0
}

var (
	trackNumber = regexp.MustCompile(`^(\d{1,2}-)?\d{1,3}[\s._-]+`)
	// Titles that only say which track it was.
	emptyTitle   = regexp.MustCompile(`^(audio)?(track|titel|unknown|unbekannt)?\d*$`)
	songAddition = regexp.MustCompile(`(?i)[\s(\[-]*(\b(feat|ft|featuring)\b.*|(\d{4}\s+)?(digital(ly)?\s+)?remaster(ed)?\b.*)$`)
)

// song returns who plays what, in a form that can be compared. Without tags, the file name has to do.
func (f analyzedFile) song() (artist, title string) {
	artist, title = f.Artist, f.Title
	if title == "" {
		name := strings.TrimSuffix(filepath.Base(f.path), filepath.Ext(f.path))
		name = trackNumber.ReplaceAllString(nameAddition.ReplaceAllString(name, ""), "")
		title = name
		if before, after, isFound := strings.Cut(name, " - "); isFound {
			title = after
			if artist == "" {
				artist = before
			}
		}
	}
	return onlyWords(artist), onlyWords(title)
}

func onlyWords(text string) string {
	return strings.Map(func(character rune) rune {
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			return unicode.ToLower(character)
		}
		return -1
	}, songAddition.ReplaceAllString(text, ""))
}

func isSameSong(a, b analyzedFile) bool {
	if !isSameLength(a, b) {
		return false
	}
	artistA, titleA := a.song()
	artistB, titleB := b.song()
	return titleA == titleB && !emptyTitle.MatchString(titleA) && (artistA == artistB || artistA == "" || artistB == "")
}

func groupMusic(ctx context.Context, s *store) error {
	songs, err := s.analyzed(kindMusic)
	if err != nil {
		return err
	}
	groups, err := groupByLength(ctx, songs, kindMusic, isSameSong)
	if err != nil {
		return err
	}
	return s.saveSimilar(kindMusic, groups)
}
