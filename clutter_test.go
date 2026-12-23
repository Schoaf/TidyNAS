package main

import (
	"image"
	"image/color"
	"image/draw"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// paper paints a page with lines of writing.
func paper() *image.RGBA {
	picture := image.NewRGBA(image.Rect(0, 0, 320, 320))
	draw.Draw(picture, picture.Bounds(), image.NewUniform(color.RGBA{225, 222, 212, 255}), image.Point{}, draw.Src)
	for y := 20; y < 300; y += 10 {
		for x := 20; x < 300; x++ {
			if x%5 < 2 && x%41 > 6 {
				for line := range 5 {
					picture.SetRGBA(x, y+line, color.RGBA{50, 50, 70, 255})
				}
			}
		}
	}
	return picture
}

func (n *testNAS) clutterNames(kind string) string {
	n.t.Helper()
	page, err := n.store.clutterPage(kind, nil, 0, 50)
	if err != nil {
		n.t.Fatal(err)
	}
	names := []string{}
	for _, photo := range page.Photos {
		names = append(names, strings.TrimPrefix(photo.Path, n.path("photo")+"/"))
	}
	return strings.Join(names, " ")
}

func TestClutter(t *testing.T) {
	nas := newTestNAS(t)
	sharp := scenery(1, 0)
	for y := 0; y < 480; y += 3 {
		for x := range 640 {
			sharp.SetRGBA(x, y, color.RGBA{uint8(x), 90, 30, 255})
		}
	}
	nas.write("photo/sharp.jpg", encode(t, sharp, 640, 92, ""))
	nas.write("photo/note.jpg", encode(t, paper(), 320, 92, takenExif("2024:05:06 07:08:09")))
	nas.write("photo/blurred.jpg", encode(t, scenery(1, 0), 640, 92, ""))
	nas.write("photo/black.jpg", encode(t, image.NewRGBA(image.Rect(0, 0, 640, 480)), 640, 92, ""))
	nas.write("photo/Bildschirmfoto 2024.jpg", encode(t, sharp, 300, 92, ""))
	nas.write("photo/broken.jpg", "nonsense")
	// A photo that ends too early.
	whole := encode(t, sharp, 640, 92, "")
	nas.write("photo/damaged.jpg", whole[:len(whole)/2])
	nas.write("video/damaged.jpg.mp4", "x")
	nas.analyze()
	page, err := nas.store.clutterPage(clutterBroken, nil, 0, 50)
	if err != nil || len(page.Photos) != 1 || page.Photos[0].Path != nas.path("photo/damaged.jpg") || page.Photos[0].Problem == "" {
		t.Errorf("broken = %+v, %v", page, err)
	}
	// It is not read again until it changes.
	photos := analysisSteps()[slices.IndexFunc(analysisSteps(), func(step analysisStep) bool { return step.kind == "photo" })]
	files, err := nas.store.withoutDetails(photos)
	if err != nil || slices.ContainsFunc(files, func(file indexedFile) bool { return strings.HasSuffix(file.path, "damaged.jpg") }) {
		t.Errorf("to read again = %v, %v", files, err)
	}
	for kind, want := range map[string]string{
		clutterDocument: "note.jpg", clutterFailed: "black.jpg blurred.jpg", clutterScreenshot: "Bildschirmfoto 2024.jpg",
	} {
		if got := nas.clutterNames(kind); got != want {
			t.Errorf("%s = %q, want %q", kind, got, want)
		}
	}

	// What was looked at and kept is not shown again, until that is undone.
	batch := nas.cleaner.clean(cleanupRequest{Photos: []fileRef{nas.ref("photo/black.jpg")}, Keep: []fileRef{nas.ref("photo/blurred.jpg")}})
	nas.expectResult(batch, 1, 0)
	nas.analyze()
	if got := nas.clutterNames(clutterFailed); got != "" {
		t.Errorf("after the review: %q", got)
	}
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 1, 0)
	nas.analyze()
	if got := nas.clutterNames(clutterFailed); got != "black.jpg blurred.jpg" {
		t.Errorf("after undo: %q", got)
	}
	handler := nas.handler()
	expectStatus(t, send(t, handler, http.MethodGet, "/api/clutter?kind=document", ""), http.StatusOK)
	expectStatus(t, send(t, handler, http.MethodGet, "/api/clutter?kind=other", ""), http.StatusBadRequest)
}

func TestIsScreenshot(t *testing.T) {
	tests := []struct {
		path    string
		details details
		want    bool
	}{
		{"/photo/Screenshot_20240101.jpg", details{}, true},
		{"/photo/Screenshots/a.jpg", details{}, true},
		{"/photo/IMG_1.PNG", details{Width: 1170, Height: 2532}, true},
		{"/photo/IMG_1.PNG", details{IsScreenshot: true}, true},
		{"/photo/logo.png", details{Width: 1080, Height: 1080}, false},
		{"/photo/IMG_1.jpg", details{Width: 1080, Height: 1920}, false},
		{"/photo/Screenshots/a.jpg", details{Camera: "Pixel 8"}, false},
	}
	for _, test := range tests {
		file := analyzedFile{indexedFile: indexedFile{foundFile: foundFile{path: test.path}}, details: test.details}
		if got := file.isScreenshot(); got != test.want {
			t.Errorf("%s %+v: %v", test.path, test.details, got)
		}
	}
	if file := (analyzedFile{}); file.isScreenshot() {
		t.Error("a file without details is no screenshot")
	}
}
