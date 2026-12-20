package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

// testMP3 has an ID3 tag and frames of 128 kbit/s at 44.1 kHz, about 26 ms each.
func testMP3(artist, title, album string, frames int) string {
	tags := []byte{}
	for name, text := range map[string]string{"TPE1": artist, "TIT2": title, "TALB": album} {
		if text != "" {
			tags = append(binary.BigEndian.AppendUint32(append(tags, name...), uint32(len(text)+1)), 0, 0, 3)
			tags = append(tags, text...)
		}
	}
	head := append([]byte("ID3\x03\x00\x00"), byte(len(tags)>>21&0x7F), byte(len(tags)>>14&0x7F), byte(len(tags)>>7&0x7F), byte(len(tags)&0x7F))
	frame := append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 413)...)
	return string(head) + string(tags) + strings.Repeat(string(frame), frames)
}

// testFLAC has a header with the length and a comment with the tags.
func testFLAC(artist, title string, seconds uint64) string {
	info := make([]byte, 34)
	binary.BigEndian.PutUint64(info[10:], 44100<<44|1<<41|15<<36|seconds*44100)
	text := func(value string) []byte {
		return append(binary.LittleEndian.AppendUint32(nil, uint32(len(value))), value...)
	}
	comment := bytes.Join([][]byte{text("test"), {2, 0, 0, 0}, text("ARTIST=" + artist), text("TITLE=" + title)}, nil)
	return "fLaC\x00\x00\x00\x22" + string(info) + "\x84\x00\x00" + string([]byte{byte(len(comment))}) + string(comment) + strings.Repeat("x", 5000)
}

func TestAudioLength(t *testing.T) {
	vbr := []byte(testMP3("", "", "", 10))
	copy(vbr[10+36:], "Xing\x00\x00\x00\x01\x00\x00\x03\xE8") // 1000 frames
	ogg := []byte("OggS" + strings.Repeat("\x00", 24) + "\x01vorbis\x00\x00\x00\x00\x02" + "\x44\xAC\x00\x00" + strings.Repeat("\x00", 20) + "OggS\x00\x04" + "\x40\x62\x05\x00\x00\x00\x00\x00" + strings.Repeat("\x00", 20))
	wav := make([]byte, 44+88200)
	copy(wav, "RIFF....WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[28:], 88200)
	for name, test := range map[string]struct {
		data string
		want float64
	}{
		"mp3": {testMP3("a", "b", "", 400), 10.4}, "vbr": {string(vbr), 26.1}, "flac": {testFLAC("a", "b", 200), 200},
		"ogg": {string(ogg), 8}, "wav": {string(wav), 1}, "m4a": {testMP4(30, 0, 0, "x"), 30}, "nonsense": {strings.Repeat("nonsense", 100), 0}, "short": {"x", 0},
	} {
		got, err := audioLength(bytes.NewReader([]byte(test.data)), int64(len(test.data)))
		if math.Abs(got-test.want) > 0.1 || (err != nil) != (test.want == 0) {
			t.Errorf("%s: %.2f, want %.2f (%v)", name, got, test.want, err)
		}
	}
}

func TestSong(t *testing.T) {
	tests := []struct {
		path, artist, title string
		want                string
	}{
		{"/m/01.mp3", "Die Ärzte", "Schrei nach Liebe (2005 Remastered)", "dieärzte|schreinachliebe"},
		{"/m/x.mp3", "A feat. B", "Song [feat. C]", "a|song"},
		{"/m/03 - Queen - Bohemian Rhapsody (1).mp3", "", "", "queen|bohemianrhapsody"},
		{"/m/1-07 Yesterday.flac", "", "", "|yesterday"},
		{"/m/x.mp3", "Queen", "Love of My Life (Live)", "queen|loveofmylifelive"},
	}
	for _, test := range tests {
		file := analyzedFile{indexedFile: indexedFile{foundFile: foundFile{path: test.path}}, details: details{Artist: test.artist, Title: test.title}}
		if artist, title := file.song(); artist+"|"+title != test.want {
			t.Errorf("%s: %s|%s, want %s", test.path, artist, title, test.want)
		}
	}
}

func TestSimilarMusic(t *testing.T) {
	useFFmpeg(t, "/nonexistent")
	nas := newTestNAS(t)
	nas.write("music/Queen/song.flac", testFLAC("Queen", "Innuendo", 104))
	nas.write("music/mp3/song.mp3", testMP3("QUEEN", "Innuendo", "Greatest Hits II", 4000)) // 104.5 seconds
	nas.write("music/mp3/Queen - Innuendo.mp3", testMP3("", "", "", 4010))
	nas.write("music/mp3/live.mp3", testMP3("Queen", "Innuendo (Live)", "", 4000))
	nas.write("music/mp3/long.mp3", testMP3("Queen", "Innuendo", "", 5000))
	nas.write("music/mp3/Track 01.mp3", testMP3("Queen", "Track 01", "", 4000))
	nas.write("music/mp3/track01.mp3", testMP3("Queen", "Track 01", "x", 4000))
	nas.analyze()
	nas.expectSimilar(kindMusic, "lossless: music/Queen/song.flac music/mp3/song.mp3 music/mp3/Queen - Innuendo.mp3")
}
