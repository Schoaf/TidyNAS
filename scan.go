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
	BytesExpected  int64    `json:"bytesExpected"`
	UnknownFolders []string `json:"unknownFolders"`
	FilesToSample  int      `json:"filesToSample"`
	FilesSampled   int      `json:"filesSampled"`
	BytesToRead    int64    `json:"bytesToRead"`
	BytesRead      int64    `json:"bytesRead"`
	// IsFinding is true while a step looks in the index for the files it has to read.
	IsFinding  bool   `json:"isFinding"`
	Unreadable int    `json:"unreadable"`
	Result     string `json:"result"` // done, paused, failed; stopped in older versions
	// The folders of this scan. A paused one continues only with the same folders.
	Folders  []string  `json:"folders"`
	Started  time.Time `json:"started"` // this part, after a pause
	Finished time.Time `json:"finished"`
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

// canContinue tells whether a paused scan of these folders can go on where it was.
// A scan paused while finding files starts over, because the list of files is not complete.
func (s *scanner) canContinue(folders []string) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.canContinueLocked(withoutNested(folders))
}

func (s *scanner) canContinueLocked(folders []string) bool {
	state := s.state
	return !state.IsRunning && (state.Result == "paused" || state.Result == "stopped") &&
		(state.Phase == "samples" || state.Phase == "hashes") && slices.Equal(state.Folders, folders)
}

// start continues a paused scan, or starts a new one when there is none or isFresh is set.
func (s *scanner) start(folders []string, isFresh bool) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state.IsRunning {
		return badRequest("A scan is already running.")
	}
	if len(folders) == 0 {
		return badRequest("Choose at least one folder first.")
	}
	folders = withoutNested(folders)
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.done = cancel, make(chan struct{})
	wasComplete := s.state.Result == "done"
	isContinued := !isFresh && s.canContinueLocked(folders)
	if isContinued {
		s.state.IsRunning, s.state.Result = true, ""
	} else {
		s.state = scanState{IsRunning: true, Phase: "files", UnknownFolders: []string{}, Folders: folders}
	}
	s.state.Started = time.Now()
	go func() {
		defer close(s.done)
		defer cancel()
		// The thread stays locked and ends with this goroutine, so only the scan gets the low priority.
		runtime.LockOSThread()
		lowerPriority()
		var err error
		if isContinued {
			err = s.hashCandidates(ctx)
		} else if err = s.expect(folders, wasComplete); err == nil {
			err = s.scan(ctx, folders)
		}
		s.update(func(state *scanState) {
			state.IsRunning, state.Result, state.Finished = false, "done", time.Now()
			if errors.Is(err, context.Canceled) {
				state.Result = "paused"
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

// remember saves the state as paused, so that the scan can go on after the package was ended without a pause.
func (s *scanner) remember() {
	state := s.current()
	state.IsRunning, state.Result, state.Finished = false, "paused", time.Now()
	if err := s.store.setSetting("last_scan", state); err != nil {
		log.Printf("save scan state: %v", err)
	}
}

// stop pauses a running scan and waits for it. What was found so far is kept.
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
	if _, err := s.store.Exec("DELETE FROM folders WHERE scan <> ?", scan); err != nil {
		return err
	}
	return s.hashCandidates(ctx)
}

// collect stores all files of the folders. Known hashes stay valid while size and time are the same.
func (s *scanner) collect(ctx context.Context, folders []string, scan int64) error {
	batch := make([]foundFile, 0, 500)
	folderBatch, projectBatch := []string{}, []string{}
	flush := func() error {
		err := s.store.transaction(func(tx *sql.Tx) error {
			for _, folder := range folderBatch {
				if _, err := tx.Exec(`INSERT INTO folders (path, scan) VALUES (?, ?)
					ON CONFLICT (path) DO UPDATE SET scan = excluded.scan, project = 0`, folder, scan); err != nil {
					return err
				}
			}
			// A project is always found after its folder, so it is marked after the folder is stored.
			for _, folder := range projectBatch {
				if _, err := tx.Exec(`INSERT INTO folders (path, scan, project) VALUES (?, ?, 1)
					ON CONFLICT (path) DO UPDATE SET scan = excluded.scan, project = 1`, folder, scan); err != nil {
					return err
				}
			}
			// Most files are unchanged. Only their mark of this scan changes, which is in no index,
			// so that a scan writes little more than the rows themselves.
			seen, err := tx.Prepare("UPDATE files SET scan = ? WHERE path = ? AND size = ? AND mtime = ?")
			if err != nil {
				return err
			}
			defer seen.Close()
			changed, err := tx.Prepare(`INSERT INTO files (path, size, mtime, scan) VALUES (?, ?, ?, ?)
				ON CONFLICT (path) DO UPDATE SET sample = '', hash = '', size = excluded.size, mtime = excluded.mtime, scan = excluded.scan`)
			if err != nil {
				return err
			}
			defer changed.Close()
			for _, file := range batch {
				result, err := seen.Exec(scan, file.path, file.size, file.mtime)
				if err != nil {
					return err
				}
				if count, err := result.RowsAffected(); err != nil || count > 0 {
					if err != nil {
						return err
					}
					continue
				}
				if _, err := changed.Exec(file.path, file.size, file.mtime, scan); err != nil {
					return err
				}
			}
			return nil
		})
		batch, folderBatch, projectBatch = batch[:0], folderBatch[:0], projectBatch[:0]
		return err
	}

	skip, err := s.store.skipped()
	if err != nil {
		return err
	}
	walkCtx, stopWalk := context.WithCancel(ctx)
	defer stopWalk()
	found := s.walk(walkCtx, folders, skip)
	var flushErr error
	for item := range found {
		if flushErr != nil {
			continue // let the readers end
		}
		if item.isFolder {
			folderBatch = append(folderBatch, item.file.path)
			continue
		}
		if item.isProject {
			projectBatch = append(projectBatch, item.file.path)
			continue
		}
		if item.isUnreadable {
			s.update(func(state *scanState) { state.Unreadable++ })
			continue
		}
		s.update(func(state *scanState) { state.Files++; state.Bytes += item.file.size })
		batch = append(batch, item.file)
		if len(batch) == cap(batch) {
			if flushErr = flush(); flushErr != nil {
				stopWalk()
			}
		}
	}
	if flushErr != nil {
		return flushErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return flush()
}

// walkers read that many folders at the same time. A disk then always has requests waiting
// and can serve them in a good order, and mirrored disks can both read.
const walkers = 4

type walkItem struct {
	file         foundFile
	isFolder     bool // file.path is a folder below a chosen one
	isProject    bool // file.path is a folder of a software project
	isUnreadable bool
}

// walk finds the files of the folders, several folders at a time. Inside a folder they come in the order of their names.
// The channel closes when all are read or ctx ends.
func (s *scanner) walk(ctx context.Context, folders []string, skip skipped) <-chan walkItem {
	found := make(chan walkItem, 1000)
	var mutex sync.Mutex
	wake := sync.NewCond(&mutex)
	queue := slices.Clone(folders)
	busy := 0
	// A file with several hard links takes up space only once, so only its first name counts.
	type inode struct{ device, number uint64 }
	linked := map[inode]bool{}

	next := func() (string, bool) {
		mutex.Lock()
		defer mutex.Unlock()
		for len(queue) == 0 && busy > 0 && ctx.Err() == nil {
			wake.Wait()
		}
		if len(queue) == 0 || ctx.Err() != nil {
			return "", false
		}
		// The last one first, so that the queue stays short.
		folder := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		busy++
		return folder, true
	}
	finish := func(subfolders []string) {
		mutex.Lock()
		defer mutex.Unlock()
		queue = append(queue, subfolders...)
		busy--
		wake.Broadcast()
	}
	isFirstLink := func(info fs.FileInfo) bool {
		stat, isUnix := info.Sys().(*syscall.Stat_t)
		if !isUnix || stat.Nlink <= 1 {
			return true
		}
		key := inode{uint64(stat.Dev), stat.Ino}
		mutex.Lock()
		defer mutex.Unlock()
		if linked[key] {
			return false
		}
		linked[key] = true
		return true
	}
	send := func(item walkItem) bool {
		select {
		case found <- item:
			return true
		case <-ctx.Done():
			return false
		}
	}
	read := func(folder string) []string {
		entries, err := os.ReadDir(folder)
		if err != nil {
			send(walkItem{isUnreadable: true})
		}
		subfolders := []string{}
		isProject := false
		for _, entry := range entries {
			if ctx.Err() != nil {
				return nil
			}
			isProject = isProject || isProjectMark(entry.Name(), entry.IsDir())
			path := filepath.Join(folder, entry.Name())
			if entry.IsDir() {
				if !isSkippedFolder(entry.Name()) && !skip.matches(path) {
					// The folders are noted to find the empty ones.
					if !send(walkItem{file: foundFile{path: path}, isFolder: true}) {
						return nil
					}
					subfolders = append(subfolders, path)
				}
				continue
			}
			if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), partPrefix) || skip.matchesFile(path) {
				continue
			}
			info, err := entry.Info()
			if err != nil || info.Size() == 0 || !isFirstLink(info) {
				continue
			}
			if !send(walkItem{file: foundFile{path, info.Size(), info.ModTime().UnixNano()}}) {
				return nil
			}
		}
		if isProject && !send(walkItem{file: foundFile{path: folder}, isProject: true}) {
			return nil
		}
		// Reversed, so that the first one is read first.
		slices.Reverse(subfolders)
		return subfolders
	}

	var group sync.WaitGroup
	for range walkers {
		group.Go(func() {
			// Each reader has its own thread with a low priority.
			runtime.LockOSThread()
			lowerPriority()
			for {
				folder, isOpen := next()
				if !isOpen {
					return
				}
				finish(read(folder))
			}
		})
	}
	// Readers that wait for work must notice the end too.
	stopWaiting := context.AfterFunc(ctx, func() {
		mutex.Lock()
		defer mutex.Unlock()
		wake.Broadcast()
	})
	go func() {
		group.Wait()
		stopWaiting()
		close(found)
	}()
	return found
}

// hashCandidates narrows files of the same size down by a small sample, then reads them completely.
// A paused scan goes on with the step where it was. Files that are done are not read again.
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
				var read int64
				hash, err := hashAll(ctx, file, func(count int) {
					read += int64(count)
					s.update(func(state *scanState) { state.BytesRead += int64(count) })
				})
				if ctx.Err() != nil { // the file is read again from the start
					s.update(func(state *scanState) { state.BytesRead -= read })
				}
				return hash, err
			},
		},
	}
	first := 0
	if s.current().Phase == "hashes" {
		first = 1
	}
	for index, step := range steps[first:] {
		index += first
		isSample := index == 0
		// Finding the files takes a while in a large index, and is part of the step.
		phase := "hashes"
		if isSample {
			phase = "samples"
		}
		s.update(func(state *scanState) { state.Phase, state.IsFinding = phase, true })
		files, err := s.queryFiles(step.query)
		s.update(func(state *scanState) { state.IsFinding = false })
		if err != nil {
			return err
		}
		var total int64
		for _, file := range files {
			total += file.size
		}
		// What was done before a pause counts too.
		s.update(func(state *scanState) {
			if isSample {
				state.Phase, state.FilesToSample = "samples", state.FilesSampled+len(files)
			} else {
				state.Phase, state.BytesToRead = "hashes", state.BytesRead+total
			}
		})
		s.remember()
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
