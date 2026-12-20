package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const sampleSize = 64 << 10

type scanState struct {
	IsRunning bool   `json:"isRunning"`
	Phase     string `json:"phase"` // files, samples, hashes
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	// How much the last scan found in the same folders, and the folders where that is not known.
	BytesExpected  int64     `json:"bytesExpected"`
	UnknownFolders []string  `json:"unknownFolders"`
	FilesToSample  int       `json:"filesToSample"`
	FilesSampled   int       `json:"filesSampled"`
	BytesToRead    int64     `json:"bytesToRead"`
	BytesRead      int64     `json:"bytesRead"`
	Unreadable     int       `json:"unreadable"`
	Result         string    `json:"result"` // done, stopped, failed
	Finished       time.Time `json:"finished"`
}

type scanner struct {
	store  *store
	onDone func()

	mutex  sync.Mutex
	state  scanState
	cancel context.CancelFunc
	done   chan struct{}
}

func newScanner(store *store, onDone func()) (*scanner, error) {
	s := &scanner{store: store, onDone: onDone}
	return s, store.setting("last_scan", &s.state)
}

func (s *scanner) current() scanState {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.state
}

func (s *scanner) update(change func(*scanState)) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	change(&s.state)
}

func (s *scanner) start(folders []string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state.IsRunning {
		return badRequest("A scan is already running.")
	}
	if len(folders) == 0 {
		return badRequest("Choose at least one folder first.")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.done = cancel, make(chan struct{})
	wasComplete := s.state.Result == "done"
	s.state = scanState{IsRunning: true, Phase: "files", UnknownFolders: []string{}}
	go func() {
		defer close(s.done)
		defer cancel()
		// The thread stays locked and ends with this goroutine, so only the scan gets the low priority.
		runtime.LockOSThread()
		lowerPriority()
		folders := withoutNested(folders)
		err := s.expect(folders, wasComplete)
		if err == nil {
			err = s.scan(ctx, folders)
		}
		s.update(func(state *scanState) {
			state.IsRunning, state.Result, state.Finished = false, "done", time.Now()
			if errors.Is(err, context.Canceled) {
				state.Result = "stopped"
			} else if err != nil {
				log.Printf("scan: %v", err)
				state.Result = "failed"
			}
		})
		if err := s.store.setSetting("last_scan", s.current()); err != nil {
			log.Printf("save scan result: %v", err)
		}
		s.onDone()
	}()
	return nil
}

// stop ends a running scan and waits for it. What was found so far is kept.
func (s *scanner) stop() {
	s.mutex.Lock()
	cancel, done := s.cancel, s.done
	s.mutex.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func withoutNested(folders []string) []string {
	result := []string{}
	for _, folder := range folders {
		isNested := slices.ContainsFunc(folders, func(other string) bool { return other != folder && isInside(folder, other) })
		if !isNested && !slices.Contains(result, folder) {
			result = append(result, folder)
		}
	}
	return result
}

// isInside tells whether path is the folder itself or somewhere below it.
func isInside(path, folder string) bool {
	return path == folder || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

func isSkippedFolder(name string) bool {
	// @eaDir holds thumbnails, #recycle and #snapshot hold deleted and old files.
	return strings.HasPrefix(name, "@") || name == "#recycle" || name == "#snapshot" || name == quarantineFolder
}

type foundFile struct {
	path  string
	size  int64
	mtime int64
}

// expect finds out how much there is to scan, so that the progress can be shown.
func (s *scanner) expect(folders []string, wasComplete bool) error {
	for _, folder := range folders {
		known := folderSize{}
		if wasComplete {
			var err error
			if known, err = s.store.sizeOf(folder); err != nil {
				return err
			}
		}
		s.update(func(state *scanState) {
			if known.Files == 0 {
				state.UnknownFolders = append(state.UnknownFolders, folder)
			}
			state.BytesExpected += known.Size
		})
	}
	return nil
}

func (s *scanner) scan(ctx context.Context, folders []string) error {
	scan := time.Now().UnixNano()
	if err := s.collect(ctx, folders, scan); err != nil {
		return err
	}
	if _, err := s.store.Exec("DELETE FROM files WHERE scan <> ?", scan); err != nil {
		return err
	}
	return s.hashCandidates(ctx)
}

// collect stores all files of the folders. Known hashes stay valid while size and time are the same.
func (s *scanner) collect(ctx context.Context, folders []string, scan int64) error {
	batch := make([]foundFile, 0, 500)
	flush := func() error {
		err := s.store.transaction(func(tx *sql.Tx) error {
			statement, err := tx.Prepare(`INSERT INTO files (path, size, mtime, scan) VALUES (?, ?, ?, ?)
				ON CONFLICT (path) DO UPDATE SET
					sample = CASE WHEN size = excluded.size AND mtime = excluded.mtime THEN sample ELSE '' END,
					hash = CASE WHEN size = excluded.size AND mtime = excluded.mtime THEN hash ELSE '' END,
					size = excluded.size, mtime = excluded.mtime, scan = excluded.scan`)
			if err != nil {
				return err
			}
			defer statement.Close()
			for _, file := range batch {
				if _, err := statement.Exec(file.path, file.size, file.mtime, scan); err != nil {
					return err
				}
			}
			return nil
		})
		batch = batch[:0]
		return err
	}

	// A file with several hard links takes up space only once, so only its first name counts.
	type inode struct{ device, number uint64 }
	linked := map[inode]bool{}
	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				s.update(func(state *scanState) { state.Unreadable++ })
				return nil
			}
			if entry.IsDir() {
				if path != folder && isSkippedFolder(entry.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), partPrefix) {
				return nil
			}
			info, err := entry.Info()
			if err != nil || info.Size() == 0 {
				return nil
			}
			if stat, isUnix := info.Sys().(*syscall.Stat_t); isUnix && stat.Nlink > 1 {
				key := inode{uint64(stat.Dev), stat.Ino}
				if linked[key] {
					return nil
				}
				linked[key] = true
			}
			s.update(func(state *scanState) { state.Files++; state.Bytes += info.Size() })
			batch = append(batch, foundFile{path, info.Size(), info.ModTime().UnixNano()})
			if len(batch) == cap(batch) {
				return flush()
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return flush()
}

// hashCandidates narrows files of the same size down by a small sample, then reads them completely.
func (s *scanner) hashCandidates(ctx context.Context) error {
	steps := []struct {
		query, update string
		hash          func(context.Context, *os.File, int64) (string, error)
	}{
		{
			`SELECT path, size, mtime FROM files WHERE sample = '' AND size IN
				(SELECT size FROM files GROUP BY size HAVING count(*) > 1) ORDER BY path`,
			"UPDATE files SET sample = ? WHERE path = ? AND size = ? AND mtime = ?",
			func(_ context.Context, file *os.File, size int64) (string, error) { return hashSample(file, size) },
		},
		{
			`SELECT path, size, mtime FROM files WHERE hash = '' AND sample <> '' AND (size, sample) IN
				(SELECT size, sample FROM files WHERE sample <> '' GROUP BY size, sample HAVING count(*) > 1) ORDER BY size DESC`,
			"UPDATE files SET hash = ? WHERE path = ? AND size = ? AND mtime = ?",
			func(ctx context.Context, file *os.File, _ int64) (string, error) {
				return hashAll(ctx, file, func(count int) {
					s.update(func(state *scanState) { state.BytesRead += int64(count) })
				})
			},
		},
	}
	for index, step := range steps {
		files, err := s.queryFiles(step.query)
		if err != nil {
			return err
		}
		isSample := index == 0
		var total int64
		for _, file := range files {
			total += file.size
		}
		s.update(func(state *scanState) {
			if isSample {
				state.Phase, state.FilesToSample = "samples", len(files)
			} else {
				state.Phase, state.BytesToRead = "hashes", total
			}
		})
		for _, file := range files {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			hash, err := hashUnchanged(file, func(open *os.File) (string, error) { return step.hash(ctx, open, file.size) })
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if isSample {
				s.update(func(state *scanState) { state.FilesSampled++ })
			}
			// A file can be moved or changed meanwhile, for example by a cleanup. The next scan finds it again.
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, errFileChanged) {
				continue
			}
			if err != nil {
				s.update(func(state *scanState) { state.Unreadable++ })
				continue
			}
			if _, err := s.store.Exec(step.update, hash, file.path, file.size, file.mtime); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *scanner) queryFiles(query string) ([]foundFile, error) {
	rows, err := s.store.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []foundFile{}
	for rows.Next() {
		var file foundFile
		if err := rows.Scan(&file.path, &file.size, &file.mtime); err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

var errFileChanged = errors.New("file has changed")

// hashUnchanged hashes a file and fails when it is not, or no longer, the file that was found.
func hashUnchanged(expected foundFile, hash func(*os.File) (string, error)) (string, error) {
	file, err := openRegular(expected.path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	isSame := func() bool {
		info, err := file.Stat()
		return err == nil && info.Mode().IsRegular() && info.Size() == expected.size && info.ModTime().UnixNano() == expected.mtime
	}
	if !isSame() {
		return "", errFileChanged
	}
	result, err := hash(file)
	if err == nil && !isSame() {
		err = errFileChanged
	}
	return result, err
}

// openRegular does not follow a link in the last part of the path, nor wait for a pipe.
func openRegular(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// hashSample hashes the start and the end of a file.
func hashSample(file *os.File, size int64) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(file, 0, sampleSize)); err != nil {
		return "", err
	}
	if size > sampleSize {
		if _, err := io.Copy(hash, io.NewSectionReader(file, max(sampleSize, size-sampleSize), sampleSize)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashAll(ctx context.Context, file *os.File, onRead func(int)) (string, error) {
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		count, err := file.Read(buffer)
		hash.Write(buffer[:count])
		onRead(count)
		if err == io.EOF {
			return hex.EncodeToString(hash.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}
