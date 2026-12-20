package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/draw"
)

// scenery paints a picture that depends on the seed. A shift moves it a little, as in a series.
func scenery(seed, shift float64) *image.RGBA {
	picture := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := range 480 {
		for x := range 640 {
			u, v := float64(x)+shift, float64(y)
			value := math.Sin(u/(60+7*seed)+seed) + math.Cos(v/(45+5*seed)+2*seed) + math.Sin((u+v*seed)/90)
			level := uint8(128 + 40*value)
			picture.SetRGBA(x, y, color.RGBA{level, uint8(float64(level) * 0.9), 255 - level, 255})
		}
	}
	return picture
}

func encode(t *testing.T, picture image.Image, width, quality int, exif string) string {
	t.Helper()
	height := picture.Bounds().Dy() * width / picture.Bounds().Dx()
	scaled := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.BiLinear.Scale(scaled, scaled.Bounds(), picture, picture.Bounds(), draw.Src, nil)
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, scaled, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return "\xFF\xD8" + exif + buffer.String()[2:]
}

// takenExif is an Exif segment with the date taken and a camera.
func takenExif(taken string) string {
	order := binary.BigEndian
	data := []byte("MM\x00*\x00\x00\x00\x08")
	entry := func(tag, kind uint16, count, value uint32) {
		data = order.AppendUint32(order.AppendUint32(order.AppendUint16(order.AppendUint16(data, tag), kind), count), value)
	}
	data = order.AppendUint16(data, 2)
	entry(0x0110, 2, 4, order.Uint32([]byte("Cam\x00")))
	entry(0x8769, 4, 1, 38)
	data = append(data, 0, 0, 0, 0)
	data = order.AppendUint16(data, 1)
	entry(0x9003, 2, 20, 56)
	data = append(data, 0, 0, 0, 0)
	data = append(data, taken...)
	data = append(data, 0)
	segment := append([]byte("Exif\x00\x00"), data...)
	return string(append(order.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(segment)+2)), segment...))
}

func (n *testNAS) analyze() {
	n.t.Helper()
	n.scan()
	<-n.analyzer.done
	if state := n.analyzer.current(); state.Result != "done" {
		n.t.Fatalf("analysis = %+v", state)
	}
}

func (n *testNAS) similarNames(kind string) []string {
	n.t.Helper()
	page, err := n.store.similar(kind, groupQuery{Limit: 100}, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	names := []string{}
	for _, group := range page.Groups {
		files := []string{group.KeepReason + ":"}
		for _, file := range group.Files {
			files = append(files, strings.TrimPrefix(file.Path, n.path("")+"/"))
		}
		names = append(names, strings.Join(files, " "))
	}
	return names
}

func (n *testNAS) expectSimilar(kind string, want ...string) {
	n.t.Helper()
	if got := n.similarNames(kind); strings.Join(got, "|") != strings.Join(want, "|") {
		n.t.Errorf("similar %s = %q, want %q", kind, got, want)
	}
}

func TestReadExif(t *testing.T) {
	found := readExif([]byte("\xFF\xD8" + takenExif("2024:05:06 07:08:09")))
	if want := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC); !found.taken.Equal(want) || found.camera != "Cam" || found.orientation != 1 {
		t.Errorf("exif = %+v", found)
	}
	for _, data := range []string{"", "\xFF\xD8", "MM\x00*\xFF\xFF\xFF\xFF", "II*\x00\x08\x00\x00\x00\xFF\xFF", "\xFF\xD8" + takenExif("2024")[:50]} {
		readExif([]byte(data)) // must not fail
	}
	heic := "ftypheic....ispe\x00\x00\x00\x00\x00\x00\x02\x00\x00\x00\x02\x00....ispe\x00\x00\x00\x00\x00\x00\x0F\xC0\x00\x00\x0B\xD0"
	if width, height := heifSize([]byte(heic)); width != 4032 || height != 3024 {
		t.Errorf("heic size = %d × %d", width, height)
	}
}

func (n *testNAS) writeSimilarPhotos() {
	n.t.Helper()
	original := encode(n.t, scenery(1, 0), 640, 92, takenExif("2024:05:06 07:08:09"))
	n.write("photo/Meer/a.jpg", original)
	n.write("photo/copy/a.jpg", original)
	n.write("photo/WhatsApp/IMG-1.jpg", encode(n.t, scenery(1, 0), 320, 50, ""))
	n.write("photo/WhatsApp/tiny.jpg", encode(n.t, scenery(1, 0), 100, 60, ""))
	n.write("photo/other.jpg", encode(n.t, scenery(2, 0), 640, 92, ""))
	n.write("photo/empty1.jpg", encode(n.t, image.NewRGBA(image.Rect(0, 0, 640, 480)), 640, 92, ""))
	n.write("photo/empty2.jpg", encode(n.t, image.NewRGBA(image.Rect(0, 0, 640, 480)), 320, 92, ""))
	n.write("photo/broken.jpg", "nonsense")
	n.analyze()
}

const similarPhotos = "highest resolution: photo/Meer/a.jpg photo/WhatsApp/IMG-1.jpg photo/WhatsApp/tiny.jpg"

func TestSimilarPhotos(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeSimilarPhotos()
	nas.expectSimilar(kindPhoto, similarPhotos)
	page, err := nas.store.similar(kindPhoto, groupQuery{Limit: 1}, nil)
	if err != nil || page.Groups[0].Files[0].Copies != 1 {
		t.Errorf("the identical copy is not counted: %+v, %v", page, err)
	}

	// All of them stay, wherever they are moved. Another one brings the group back.
	refs := []fileRef{}
	for _, file := range page.Groups[0].Files {
		refs = append(refs, file.fileRef)
	}
	if _, err := nas.store.keepSimilar(refs, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(nas.path("photo/WhatsApp/tiny.jpg"), nas.path("photo/tiny.jpg")); err != nil {
		t.Fatal(err)
	}
	nas.analyze()
	nas.expectSimilar(kindPhoto)
	nas.write("photo/medium.jpg", encode(t, scenery(1, 0), 400, 70, ""))
	nas.analyze()
	if got := nas.similarNames(kindPhoto); len(got) != 1 {
		t.Errorf("similar = %q", got)
	}
}

func TestPhotoSeries(t *testing.T) {
	nas := newTestNAS(t)
	for index, second := range []string{"00", "02", "05", "30"} {
		nas.write("photo/"+second+".jpg", encode(t, scenery(1, float64(3*index)), 640, 92, takenExif("2024:05:06 07:08:"+second)))
	}
	nas.write("photo/else.jpg", encode(t, scenery(3, 0), 640, 92, takenExif("2024:05:06 07:08:03")))
	nas.analyze()
	nas.expectSimilar(kindPhoto)
	got := nas.similarNames(kindSeries)
	// Another motif in between ends the series.
	if len(got) != 1 || !strings.Contains(got[0], "photo/00.jpg") || !strings.Contains(got[0], "photo/02.jpg") || strings.Contains(got[0], "30") {
		t.Errorf("series = %q", got)
	}
}

func TestRawPairIsNotSimilar(t *testing.T) {
	photo := analyzedFile{indexedFile: indexedFile{foundFile: foundFile{path: "/a/IMG_1.JPG"}}}
	raw := analyzedFile{indexedFile: indexedFile{foundFile: foundFile{path: "/a/IMG_1.nef"}}}
	if !isRawPair(photo, raw) || isRawPair(photo, photo) {
		t.Error("a photo and its raw file belong together")
	}
}

func TestCleanSimilarAndUndo(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeSimilarPhotos()
	best, middle, tiny := nas.ref("photo/Meer/a.jpg"), nas.ref("photo/WhatsApp/IMG-1.jpg"), nas.ref("photo/WhatsApp/tiny.jpg")

	// Nothing goes when the file to keep is gone, or when it is the same one.
	for _, keep := range [][]fileRef{{}, {tiny}, {{best.Path, "1-1"}}} {
		nas.expectResult(nas.cleaner.clean(cleanupRequest{Similar: []similarCleanup{{Keep: keep, Remove: []fileRef{tiny}}}}), 0, 1)
	}
	batch := nas.cleaner.clean(cleanupRequest{Similar: []similarCleanup{{Keep: []fileRef{best, middle}, Remove: []fileRef{tiny}}}})
	nas.expectResult(batch, 1, 0)
	nas.expectFiles(map[string]bool{"photo/WhatsApp/tiny.jpg": false, "photo/WhatsApp/IMG-1.jpg": true})
	nas.expectSimilar(kindPhoto) // both were chosen to stay

	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 1, 0)
	nas.expectSimilar(kindPhoto, similarPhotos)
}

func TestSimilarHandlers(t *testing.T) {
	nas := newTestNAS(t)
	handler := nas.handler()
	expectStatus(t, send(t, handler, http.MethodGet, "/api/similar?kind=photo", ""), http.StatusOK)
	expectStatus(t, send(t, handler, http.MethodGet, "/api/similar?kind=nothing", ""), http.StatusBadRequest)
	expectStatus(t, send(t, handler, http.MethodPost, "/api/similar/keep", `[]`), http.StatusBadRequest)
	expectStatus(t, send(t, handler, http.MethodPost, "/api/similar/keep", `[{"path":"/a","version":"1"},{"path":"/b","version":"2"}]`), http.StatusOK)
	expectStatus(t, send(t, handler, http.MethodGet, "/api/decisions", ""), http.StatusOK)
	expectStatus(t, send(t, handler, http.MethodDelete, "/api/similar/keep/1", ""), http.StatusOK)
	expectStatus(t, send(t, handler, http.MethodDelete, "/api/analysis", ""), http.StatusOK)
}

func TestKeyIndex(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		wanted := key{random.Uint64(), random.Uint64()}
		other := wanted
		for range 15 {
			other[random.IntN(2)] ^= 1 << random.IntN(64)
		}
		isFound := false
		newKeyIndex([]key{{}, other}).near(wanted, func(position int32) { isFound = isFound || position == 1 })
		if !isFound {
			t.Fatalf("%x was not found for %x", other, wanted)
		}
	}
}
