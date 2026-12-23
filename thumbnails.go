package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	maxPixels         = 64_000_000
	maxThumbnailCache = 500 << 20
)

type thumbnailSize struct {
	name   string
	pixels int
	// The thumbnails that DSM makes for its own apps. They exist for HEIC, raw photos and videos too.
	synology []string
}

var thumbnailSizes = map[string]thumbnailSize{
	"small": {"small", 360, []string{"SYNOPHOTO_THUMB_M.jpg", "SYNOPHOTO_THUMB_SM.jpg"}},
	"large": {"large", 1600, []string{"SYNOPHOTO_THUMB_XL.jpg"}},
}

type thumbnailer struct {
	store  *store
	folder string
	slots  chan struct{} // limits the memory for decoding
	// largeSlot is for the large preview someone looks at, so that it doesn't wait behind many small ones.
	largeSlot chan struct{}
}

func newThumbnailer(store *store, dataFolder string) *thumbnailer {
	return &thumbnailer{store, filepath.Join(dataFolder, "thumbnails"), make(chan struct{}, 2), make(chan struct{}, 1)}
}

func (t *thumbnailer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	size, isKnown := thumbnailSizes[query.Get("size")]
	file, err := t.store.file(fileRef{query.Get("path"), query.Get("version")})
	if err != nil || !isKnown {
		http.NotFound(w, r)
		return
	}
	data, err := t.thumbnail(r, file.foundFile, size)
	if err != nil {
		if !errors.Is(err, image.ErrFormat) && !errors.Is(err, errNoHeader) && r.Context().Err() == nil {
			log.Printf("thumbnail of %s: %v", file.path, err)
		}
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(data)
}

func (t *thumbnailer) thumbnail(r *http.Request, file foundFile, size thumbnailSize) ([]byte, error) {
	if data := synologyThumbnail(file, size); data != nil {
		return data, nil
	}

	key := sha256.Sum256([]byte(size.name + "\x00" + file.version() + "\x00" + file.path))
	name := hex.EncodeToString(key[:])
	cached := filepath.Join(t.folder, name[:2], name+".jpg")
	if data, err := os.ReadFile(cached); err == nil {
		return data, nil
	}

	slots := t.slots
	if size.name == "large" {
		slots = t.largeSlot
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	var data []byte
	_, err := hashUnchanged(file, func(open *os.File) (string, error) {
		var err error
		if fileType(file.path) == kindVideo {
			data, err = videoThumbnail(r.Context(), open, file, size.pixels)
		} else {
			data, err = makeThumbnail(open, size.pixels)
		}
		return "", err
	})
	if err != nil {
		return nil, err
	}
	if err := writeFile(cached, data); err != nil {
		log.Printf("cache thumbnail: %v", err)
	}
	return data, nil
}

func synologyThumbnail(file foundFile, size thumbnailSize) []byte {
	for _, name := range size.synology {
		path := filepath.Join(filepath.Dir(file.path), "@eaDir", filepath.Base(file.path), name)
		// An older thumbnail may show what the file was before.
		if info, err := os.Stat(path); err == nil && info.ModTime().UnixNano() >= file.mtime {
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				return data
			}
		}
	}
	return nil
}

// writeFile never leaves a half-written file under the final name.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "new-*")
	if err != nil {
		return err
	}
	_, err = temporary.Write(data)
	if err = errors.Join(err, temporary.Close()); err == nil {
		err = os.Rename(temporary.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return nil
}

// trim removes the oldest thumbnails when the cache has become too large.
func (t *thumbnailer) trim(limit int64) {
	type entry struct {
		path    string
		size    int64
		created time.Time
	}
	entries := []entry{}
	var total int64
	_ = filepath.WalkDir(t.folder, func(path string, item fs.DirEntry, err error) error {
		if err != nil || item.IsDir() {
			return nil
		}
		if info, err := item.Info(); err == nil {
			entries = append(entries, entry{path, info.Size(), info.ModTime()})
			total += info.Size()
		}
		return nil
	})
	slices.SortFunc(entries, func(a, b entry) int { return a.created.Compare(b.created) })
	for _, item := range entries {
		if total <= limit {
			return
		}
		if os.Remove(item.path) == nil {
			total -= item.size
		}
	}
}

func makeThumbnail(file io.ReadSeeker, pixels int) ([]byte, error) {
	picture, err := decodeScaled(file, pixels)
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	err = jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 80})
	return buffer.Bytes(), err
}

// decodeScaled reads a picture, makes it small and turns it upright.
func decodeScaled(file io.ReadSeeker, pixels int) (*image.RGBA, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	config, format, err := image.DecodeConfig(file)
	if err != nil {
		return nil, err
	}
	limit := maxPixels
	if format != "jpeg" {
		limit /= 3 // other formats need more memory for each pixel
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > limit/config.Height {
		return nil, image.ErrFormat
	}
	orientation := 1
	if format == "jpeg" {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		orientation = readExif(readStart(file)).orientation
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	source, _, err := image.Decode(file)
	if err != nil {
		return nil, err
	}

	width, height := source.Bounds().Dx(), source.Bounds().Dy()
	if longest := max(width, height); longest > pixels {
		width, height = max(1, width*pixels/longest), max(1, height*pixels/longest)
	}
	scaled := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(scaled, scaled.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.BiLinear.Scale(scaled, scaled.Bounds(), source, source.Bounds(), draw.Over, nil)
	return turn(scaled, orientation), nil
}

// turn applies an Exif orientation (1 to 8).
func turn(source *image.RGBA, orientation int) *image.RGBA {
	if orientation < 2 || orientation > 8 {
		return source
	}
	width, height := source.Bounds().Dx(), source.Bounds().Dy()
	size := image.Rect(0, 0, width, height)
	if orientation >= 5 {
		size = image.Rect(0, 0, height, width)
	}
	target := image.NewRGBA(size)
	for y := range height {
		for x := range width {
			right, bottom := width-1-x, height-1-y
			to := [...]image.Point{2: {right, y}, 3: {right, bottom}, 4: {x, bottom},
				5: {y, x}, 6: {bottom, x}, 7: {bottom, right}, 8: {y, right}}[orientation]
			target.SetRGBA(to.X, to.Y, source.RGBAAt(x, y))
		}
	}
	return target
}
