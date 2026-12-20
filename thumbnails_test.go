package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"net/url"
	"os"
	"testing"
	"time"
)

// testPhoto is red on the left and blue on the right, with an Exif orientation.
func testPhoto(t *testing.T, orientation byte) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 800, 400))
	for y := range 400 {
		for x := range 800 {
			pixel := color.RGBA{R: 255, A: 255}
			if x >= 400 {
				pixel = color.RGBA{B: 255, A: 255}
			}
			picture.SetRGBA(x, y, pixel)
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, nil); err != nil {
		t.Fatal(err)
	}
	exif := []byte("\xFF\xE1\x00\x22Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	exif[4+6+8+2+9] = orientation
	return append(append([]byte{0xFF, 0xD8}, exif...), buffer.Bytes()[2:]...)
}

func TestThumbnailIsTurned(t *testing.T) {
	data, err := makeThumbnail(bytes.NewReader(testPhoto(t, 6)), 200)
	if err != nil {
		t.Fatal(err)
	}
	result, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if size := result.Bounds().Size(); size != image.Pt(100, 200) {
		t.Fatalf("size = %v", size)
	}
	// Turned clockwise, the left side is on top.
	if red, _, blue, _ := result.At(50, 20).RGBA(); red < blue {
		t.Error("the photo was not turned clockwise")
	}
}

func TestThumbnailHandler(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", string(testPhoto(t, 1)))
	nas.write("photo/b.heic", "not decodable")
	nas.write("photo/broken.jpg", "nonsense")
	nas.write("photo/@eaDir/b.heic/SYNOPHOTO_THUMB_M.jpg", "made by DSM")
	nas.scan()
	handler := nas.handler()
	cookies := login(t, handler)
	get := func(ref fileRef) int {
		query := url.Values{"path": {ref.Path}, "version": {ref.Version}, "size": {"small"}}
		return send(t, handler, "GET", "/api/thumbnail?"+query.Encode(), "", cookies).Code
	}
	for range 2 { // the second one comes from the cache
		if code := get(nas.ref("photo/a.jpg")); code != 200 {
			t.Errorf("a.jpg: %d", code)
		}
	}
	if code := get(nas.ref("photo/b.heic")); code != 200 {
		t.Errorf("b.heic: %d", code)
	}
	if code := get(nas.ref("photo/broken.jpg")); code != 404 {
		t.Errorf("broken.jpg: %d", code)
	}
	if code := get(fileRef{"/etc/hosts", "1-1"}); code != 404 {
		t.Errorf("file outside the index: %d", code)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(nas.path("photo/@eaDir/b.heic/SYNOPHOTO_THUMB_M.jpg"), old, old); err != nil {
		t.Fatal(err)
	}
	if code := get(nas.ref("photo/b.heic")); code != 404 {
		t.Errorf("outdated DSM thumbnail was used: %d", code)
	}

	nas.thumbs.trim(0)
	if entries, _ := os.ReadDir(nas.thumbs.folder); len(entries) == 1 {
		files, _ := os.ReadDir(nas.thumbs.folder + "/" + entries[0].Name())
		if len(files) != 0 {
			t.Errorf("cache still holds %d files", len(files))
		}
	}
}
