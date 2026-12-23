package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// details is what TidyNAS reads from the content of a file to compare it with similar ones.
type details struct {
	Width        int       `json:"width,omitempty"`
	Height       int       `json:"height,omitempty"`
	Taken        time.Time `json:"taken,omitzero"`
	Camera       string    `json:"camera,omitempty"`
	HasLocation  bool      `json:"hasLocation,omitempty"`
	Sharpness    float64   `json:"sharpness,omitempty"`
	Duration     float64   `json:"duration,omitempty"` // in seconds
	Artist       string    `json:"artist,omitempty"`
	Title        string    `json:"title,omitempty"`
	Album        string    `json:"album,omitempty"`
	IsLossless   bool      `json:"isLossless,omitempty"`
	IsScreenshot bool      `json:"isScreenshot,omitempty"`
	Look         *look     `json:"look,omitempty"`
	Pages        int       `json:"pages,omitempty"`
	Words        int       `json:"words,omitempty"`
}

type analysisState struct {
	IsRunning bool      `json:"isRunning"`
	Kind      string    `json:"kind"`
	Done      int       `json:"done"`
	Total     int       `json:"total"`
	Result    string    `json:"result"` // done, stopped, failed
	Started   time.Time `json:"started"`
}

// analyzer looks into the files after a scan. That can take hours, so files can be cleaned up meanwhile.
type analyzer struct {
	store  *store
	onDone func(analysisState)

	mutex  sync.Mutex
	state  analysisState
	cancel context.CancelFunc
	done   chan struct{}
}

// analysisStep reads the details of one type of file, then finds similar ones.
type analysisStep struct {
	kind  string
	maker string                                              // changes when the details have to be read again
	files func(s *store, maker string) ([]indexedFile, error) // nil: all that were not read yet
	read  func(context.Context, *os.File, foundFile) (details, []byte, error)
	group func(context.Context, *store) error
}

func analysisSteps() []analysisStep {
	return []analysisStep{
		{kindPhoto, "2", nil, readPhoto, groupPhotos},
		{kindVideo, "1", nil, readVideo, groupVideos},
		{kindVideo, "1 " + ffmpeg(), (*store).videosForFrames, readFrames, groupVideos},
		{kindMusic, "1", nil, readMusic, groupMusic},
		{kindDocument, "1", nil, readDocument, groupDocuments},
	}
}

// regroupAfter is how often the groups are updated while files are still being read.
const regroupAfter = 30 * time.Minute

func (a *analyzer) current() analysisState {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	return a.state
}

func (a *analyzer) update(change func(*analysisState)) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	change(&a.state)
}

func (a *analyzer) start() {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if a.state.IsRunning {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel, a.done = cancel, make(chan struct{})
	a.state = analysisState{IsRunning: true, Started: time.Now()}
	go func() {
		defer close(a.done)
		defer cancel()
		// As in a scan, the thread ends with this goroutine.
		runtime.LockOSThread()
		lowerPriority()
		err := a.run(ctx)
		a.update(func(state *analysisState) {
			state.IsRunning, state.Result = false, "done"
			if ctx.Err() != nil {
				state.Result = "stopped"
			} else if err != nil {
				log.Printf("analysis: %v", err)
				state.Result = "failed"
			}
		})
		if a.onDone != nil {
			a.onDone(a.current())
		}
	}()
}

// stop waits until the current file is finished. What was read so far is kept.
func (a *analyzer) stop() {
	a.mutex.Lock()
	cancel, done := a.cancel, a.done
	a.mutex.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (a *analyzer) run(ctx context.Context) error {
	if _, err := a.store.Exec("DELETE FROM details WHERE path NOT IN (SELECT path FROM files)"); err != nil {
		return err
	}
	for _, step := range analysisSteps() {
		var files []indexedFile
		var err error
		if step.files == nil {
			files, err = a.store.withoutDetails(step)
		} else {
			files, err = step.files(a.store, step.maker)
		}
		if err != nil {
			return err
		}
		a.update(func(state *analysisState) { state.Kind, state.Done, state.Total = step.kind, 0, len(files) })
		grouped := time.Now()
		for _, file := range files {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := a.analyze(ctx, step, file); err != nil {
				return err
			}
			a.update(func(state *analysisState) { state.Done++ })
			if time.Since(grouped) > regroupAfter { // show something before everything is done
				if err := step.group(ctx, a.store); err != nil {
					return err
				}
				grouped = time.Now()
			}
		}
		if err := step.group(ctx, a.store); err != nil {
			return err
		}
	}
	return nil
}

// withoutDetails returns the files that were not read yet, or whose picture was not available.
// A damaged file is read again only when it changes.
func (s *store) withoutDetails(step analysisStep) ([]indexedFile, error) {
	files, err := s.queryIndexed(`SELECT files.path, files.size, files.mtime, files.hash FROM files
		LEFT JOIN details ON details.path = files.path AND details.version = files.size || '-' || files.mtime
			AND (details.maker = ? OR details.maker LIKE ? || ' %') AND (length(details.prints) > 0 OR details.problem <> '')
		WHERE details.path IS NULL ORDER BY files.path`, step.maker, step.maker)
	return slices.DeleteFunc(files, func(file indexedFile) bool {
		return fileType(file.path) != step.kind || isSystemFile(filepath.Base(file.path))
	}), err
}

func (a *analyzer) analyze(ctx context.Context, step analysisStep, file indexedFile) error {
	var data, problem string
	var prints []byte
	// An identical file was read already.
	err := a.store.QueryRow(`SELECT data, prints FROM files JOIN details ON details.path = files.path
		AND details.version = files.size || '-' || files.mtime AND details.maker = ? AND length(details.prints) > 0
		WHERE files.hash = ? AND files.hash <> '' LIMIT 1`, step.maker, file.hash).Scan(&data, &prints)
	if errors.Is(err, sql.ErrNoRows) {
		var found details
		found, prints, err = readDetails(ctx, step, file.foundFile)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Unknown formats, too large pictures and files that are gone are no damage.
		if err != nil && !errors.Is(err, image.ErrFormat) && !errors.Is(err, errNoHeader) && !errors.Is(err, os.ErrNotExist) {
			log.Printf("look into %s: %v", file.path, err)
			problem = err.Error()
		}
		var encoded []byte
		encoded, err = json.Marshal(found)
		data = string(encoded)
	}
	if err != nil {
		return err
	}
	if prints == nil {
		prints = []byte{}
	}
	_, err = a.store.Exec(`INSERT INTO details (path, version, maker, data, prints, problem) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET version = excluded.version, maker = excluded.maker, data = excluded.data,
			prints = excluded.prints, problem = excluded.problem`,
		file.path, file.version(), step.maker, data, prints, problem)
	return err
}

func readDetails(ctx context.Context, step analysisStep, file foundFile) (found details, prints []byte, err error) {
	// A damaged file must not end the whole package.
	defer func() {
		if problem := recover(); problem != nil {
			found, prints, err = details{}, nil, fmt.Errorf("%v", problem)
		}
	}()
	_, err = hashUnchanged(file, func(open *os.File) (string, error) {
		var err error
		found, prints, err = step.read(ctx, open, file)
		return "", err
	})
	return found, prints, err
}

// readPhoto uses the thumbnail of DSM if there is one, because decoding a whole photo is slow.
func readPhoto(_ context.Context, open *os.File, file foundFile) (details, []byte, error) {
	start := readStart(open)
	metadata := readExif(start)
	found := details{Taken: metadata.taken, Camera: metadata.camera, HasLocation: metadata.hasLocation, IsScreenshot: isScreenshotFile(start)}
	if _, err := open.Seek(0, io.SeekStart); err != nil {
		return found, nil, err
	}
	if isRaw(file.path) {
		// The size in the header of a raw file is often the one of its preview.
	} else if config, _, err := image.DecodeConfig(open); err == nil {
		found.Width, found.Height = config.Width, config.Height
	} else {
		found.Width, found.Height = heifSize(start)
	}

	const pixels = 320
	var picture *image.RGBA
	var err error
	if data := synologyThumbnail(file, thumbnailSizes["small"]); data != nil {
		picture, err = decodeScaled(bytes.NewReader(data), pixels)
	}
	if picture == nil {
		picture, err = decodeScaled(open, pixels)
	}
	if err != nil {
		return found, nil, err
	}
	found.Sharpness = sharpness(picture)
	seen := newLook(picture)
	found.Look = &seen
	return found, newPrint(picture), nil
}

func isRaw(path string) bool {
	return slices.Contains(strings.Fields(".dng .cr2 .cr3 .nef .arw .orf .rw2 .raf .pef .srw"), strings.ToLower(filepath.Ext(path)))
}
