package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func box(kind string, content ...[]byte) []byte {
	joined := bytes.Join(content, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(joined)+8)), kind...), joined...)
}

// testMP4 is a file with a header that tells the length and the size, then some content.
func testMP4(seconds float64, width, height uint16, content string) string {
	movie := make([]byte, 100)
	binary.BigEndian.PutUint32(movie[12:], 1000)
	binary.BigEndian.PutUint32(movie[16:], uint32(seconds*1000))
	track := make([]byte, 84)
	binary.BigEndian.PutUint16(track[76:], width)
	binary.BigEndian.PutUint16(track[80:], height)
	return string(bytes.Join([][]byte{box("ftyp", []byte("isom")), box("mdat", []byte(content)), box("moov", box("mvhd", movie), box("trak", box("tkhd", track)))}, nil))
}

func element(id uint32, content ...[]byte) []byte {
	joined := bytes.Join(content, nil)
	name := bytes.TrimLeft(binary.BigEndian.AppendUint32(nil, id), "\x00")
	return append(binary.BigEndian.AppendUint32(name, uint32(len(joined))|0x10000000), joined...)
}

func testMKV(seconds float64) []byte {
	info := element(mkvInfo, element(mkvScale, []byte{0x0F, 0x42, 0x40}), element(mkvDuration, binary.BigEndian.AppendUint64(nil, math.Float64bits(seconds*1000))))
	tracks := element(mkvTracks, element(mkvTrack, element(mkvVideo, element(mkvWidth, []byte{0x07, 0x80}), element(mkvHeight, []byte{0x04, 0x38}))))
	// The segment has an unknown size, as in a recording.
	head := append(element(0x1A45DFA3, []byte("x")), 0x18, 0x53, 0x80, 0x67, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	return bytes.Join([][]byte{head, info, tracks, element(mkvCluster, []byte("pictures"))}, nil)
}

func TestContainers(t *testing.T) {
	video := testMP4(61.5, 1920, 1080, "pictures")
	header, err := mp4Header(bytes.NewReader([]byte(video)), int64(len(video)))
	if err != nil {
		t.Fatal(err)
	}
	if found, err := parseMP4(header); err != nil || found.duration != 61.5 || found.width != 1920 || found.height != 1080 {
		t.Errorf("mp4 = %+v, %v", found, err)
	}
	matroska := testMKV(61.5)
	if found, err := parseMKV(matroska); err != nil || found.duration != 61.5 || found.width != 1920 || found.height != 1080 {
		t.Errorf("mkv = %+v, %v", found, err)
	}
	avi := make([]byte, 72)
	copy(avi, "RIFF....AVI LIST....hdrlavih")
	for index, value := range map[int]uint32{0: 40000, 4: 250, 8: 640, 9: 480} {
		binary.LittleEndian.PutUint32(avi[32+4*index:], value)
	}
	if found, err := parseAVI(avi); err != nil || found.duration != 10 || found.width != 640 || found.height != 480 {
		t.Errorf("avi = %+v, %v", found, err)
	}
	// Cut off and changed files must not fail in a worse way than with an error.
	for length := range len(matroska) {
		_, _ = parseMKV(matroska[:length])
	}
	for length := range len(video) {
		if header, err := mp4Header(bytes.NewReader([]byte(video[:length])), int64(length)); err == nil {
			_, _ = parseMP4(header)
		}
	}
	for index := range header {
		changed := bytes.Clone(header)
		changed[index] = 0xFF
		_, _ = parseMP4(changed)
	}
	for index := range matroska {
		changed := bytes.Clone(matroska)
		changed[index] = 0xFF
		_, _ = parseMKV(changed)
	}
}

func TestPlainName(t *testing.T) {
	for path, want := range map[string]string{
		"/a/Urlaub 2024 (1).mp4":               "urlaub 2024",
		"/a/Urlaub_2024-720p.mkv":              "urlaub 2024",
		"/a/Film.1080p.x265.mkv":               "film",
		"/a/Der Kopierer.mp4":                  "der kopierer",
		"/a/Urlaub 2024 - Kopie.converted.mp4": "urlaub 2024",
	} {
		if got := plainName(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

func useFFmpeg(t *testing.T, path string) {
	t.Helper()
	before := ffmpegPaths
	ffmpegPaths = []string{path}
	t.Cleanup(func() { ffmpegPaths = before })
}

// pixels are the colors of a small picture, as FFmpeg writes them.
func pixels(seed float64) string {
	frame := decodeFrame(seed)
	result := []byte{}
	for index := 0; index < len(frame.Pix); index += 4 {
		result = append(result, frame.Pix[index:index+3]...)
	}
	return string(result)
}

func decodeFrame(seed float64) *image.RGBA {
	large, small := scenery(seed, 0), image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			small.SetRGBA(x, y, large.RGBAAt(x*10, y*7))
		}
	}
	return small
}

func (n *testNAS) writeVideos() {
	n.t.Helper()
	n.write("video/Urlaub/film.mp4", testMP4(60, 1920, 1080, pixels(1)+"long version"))
	n.write("video/Handy/VID-1.mp4", testMP4(60.2, 640, 360, pixels(1)))
	n.write("video/Handy/other.mp4", testMP4(60.1, 640, 360, pixels(2)))
	n.write("video/Handy/film (1).mp4", testMP4(90, 640, 360, pixels(1)))
	n.write("video/Handy/broken.mp4", "nonsense")
	n.analyze()
}

func TestSimilarVideos(t *testing.T) {
	// This stands in for FFmpeg. It finds the picture after the box "ftyp" and the start of "mdat".
	tool := filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do [ \"$1\" = -i ] && input=${2#file:}; shift; done\ntail -c +21 \"$input\" | head -c 12288\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	useFFmpeg(t, tool)
	nas := newTestNAS(t)
	nas.writeVideos()
	nas.expectSimilar(kindVideo, "highest resolution: video/Urlaub/film.mp4 video/Handy/VID-1.mp4")
}

func TestSimilarVideosWithoutFFmpeg(t *testing.T) {
	useFFmpeg(t, "/nonexistent")
	nas := newTestNAS(t)
	nas.writeVideos()
	nas.expectSimilar(kindVideo)
	nas.write("video/Handy/film 720p.mp4", testMP4(60.3, 1280, 720, "x"))
	poster := encode(t, scenery(1, 0), 320, 80, "")
	nas.write("video/Handy/@eaDir/VID-1.mp4/SYNOPHOTO_THUMB_M.jpg", poster)
	nas.write("video/clip.mp4", testMP4(60.2, 1280, 720, "y"))
	nas.write("video/@eaDir/clip.mp4/SYNOPHOTO_THUMB_M.jpg", poster)
	nas.write("video/Handy/VID-1.mp4", testMP4(60.2, 640, 360, pixels(1)+"new"))
	nas.write("video/Handy/@eaDir/VID-1.mp4/SYNOPHOTO_THUMB_M.jpg", poster)
	nas.analyze()
	// By the same name, and by the same preview of DSM.
	nas.expectSimilar(kindVideo, "highest resolution: video/clip.mp4 video/Handy/VID-1.mp4",
		"highest resolution: video/Urlaub/film.mp4 video/Handy/film 720p.mp4")
}

func TestVideoPrints(t *testing.T) {
	print := newPrint(scenery(1, 0))
	for _, prints := range []videoPrints{{}, {poster: print}, {frames: []picturePrint{print, print, print}}, {print, []picturePrint{print, print, print}}} {
		got := decodeVideoPrints(prints.encode())
		if !bytes.Equal(got.poster, prints.poster) || len(got.frames) != len(prints.frames) {
			t.Errorf("poster %d, frames %d", len(got.poster), len(got.frames))
		}
	}
	if _, err := askFFmpeg(context.Background(), "/nonexistent"); err == nil {
		t.Error("there is nothing to read")
	}
}
