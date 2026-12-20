package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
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
}

func newThumbnailer(store *store, dataFolder string) *thumbnailer {
	return &thumbnailer{store, filepath.Join(dataFolder, "thumbnails"), make(chan struct{}, 2)}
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
		if !errors.Is(err, image.ErrFormat) && r.Context().Err() == nil {
			log.Printf("thumbnail of %s: %v", file.path, err)
		}
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	_, _ = w.Write(data)
}

func (t *thumbnailer) thumbnail(r *http.Request, file foundFile, size thumbnailSize) ([]byte, error) {
	for _, name := range size.synology {
		path := filepath.Join(filepath.Dir(file.path), "@eaDir", filepath.Base(file.path), name)
		// An older thumbnail may show what the file was before.
		if info, err := os.Stat(path); err == nil && info.ModTime().UnixNano() >= file.mtime {
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				return data, nil
			}
		}
	}

	key := sha256.Sum256([]byte(size.name + "\x00" + file.version() + "\x00" + file.path))
	name := hex.EncodeToString(key[:])
	cached := filepath.Join(t.folder, name[:2], name+".jpg")
	if data, err := os.ReadFile(cached); err == nil {
		return data, nil
	}

	select {
	case t.slots <- struct{}{}:
		defer func() { <-t.slots }()
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	var data []byte
	_, err := hashUnchanged(file, func(open *os.File) (string, error) {
		var err error
		data, err = makeThumbnail(open, size.pixels)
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
		start := make([]byte, 128<<10)
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		count, _ := io.ReadFull(file, start)
		orientation = jpegOrientation(start[:count])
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

	var buffer bytes.Buffer
	err = jpeg.Encode(&buffer, turn(scaled, orientation), &jpeg.Options{Quality: 80})
	return buffer.Bytes(), err
}

// turn applies an Exif orientation (1 to 8).
func turn(source *image.RGBA, orientation int) image.Image {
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

// jpegOrientation reads the Exif orientation from the start of a JPEG file, or returns 1.
func jpegOrientation(data []byte) int {
	for position := 2; position+4 <= len(data) && data[position] == 0xFF; {
		marker := data[position+1]
		length := int(binary.BigEndian.Uint16(data[position+2:]))
		if marker == 0xDA || length < 2 || position+2+length > len(data) {
			break
		}
		if segment := data[position+4 : position+2+length]; marker == 0xE1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return tiffOrientation(segment[6:])
		}
		position += 2 + length
	}
	return 1
}

func tiffOrientation(data []byte) int {
	if len(data) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.LittleEndian
	if data[0] == 'M' {
		order = binary.BigEndian
	}
	start := int64(order.Uint32(data[4:]))
	if start+2 > int64(len(data)) {
		return 1
	}
	entries := data[start+2:]
	for range order.Uint16(data[start:]) {
		if len(entries) < 12 {
			break
		}
		if order.Uint16(entries) == 0x0112 {
			return int(order.Uint16(entries[8:]))
		}
		entries = entries[12:]
	}
	return 1
}
