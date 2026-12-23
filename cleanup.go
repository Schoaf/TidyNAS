package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Removed files are moved here, inside their own shared folder. That needs no extra space.
const quarantineFolder = ".tidynas-quarantine"

// fileRef names a file exactly as it was shown to the user.
type fileRef struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

type groupCleanup struct {
	Hash      string   `json:"hash"`
	Remove    []string `json:"remove"`
	AllowNone bool     `json:"allowNone"` // confirmed by the user: don't keep any copy
}

type cleanupRequest struct {
	Groups  []groupCleanup   `json:"groups"`
	Photos  []fileRef        `json:"photos"` // to remove, without the need for another copy
	Keep    []fileRef        `json:"keep"`   // looked at and kept, so don't show them again
	Moves   []moveRequest    `json:"moves"`
	Similar []similarCleanup `json:"similar"`
	Folders []folderSize     `json:"folders"` // to remove with everything in them
	// EmptyFolders are removed after the files, but only if nothing but leftovers is left in them. Otherwise they stay.
	EmptyFolders []string `json:"emptyFolders"`
}

type cleanupFailure struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

type cleanupResult struct {
	Batch  string           `json:"batch"`
	Done   int              `json:"done"`  // moved to the quarantine, restored or deleted
	Moved  int              `json:"moved"` // moved to another folder, or back
	Failed []cleanupFailure `json:"failed"`
}

type cleanupJob struct {
	batch  string
	hashes []string
	paths  []string
	run    func(context.Context, *cleanupResult)
}

// cleaner changes files, one job after the other.
type cleaner struct {
	store    *store
	volumes  string
	onChange func()

	ctx    context.Context
	cancel context.CancelFunc
	worker sync.WaitGroup

	mutex     sync.Mutex
	hasWork   *sync.Cond
	jobs      []cleanupJob // the first one is running
	results   []cleanupResult
	lastBatch time.Time
}

func newCleaner(store *store, volumes string, onChange func()) (*cleaner, error) {
	c := &cleaner{store: store, volumes: volumes, onChange: onChange}
	c.hasWork = sync.NewCond(&c.mutex)
	c.ctx, c.cancel = context.WithCancel(context.Background())
	if err := c.recover(); err != nil {
		return nil, err
	}
	// Before any job, so that no folder is removed that a file is about to move into.
	if err := c.tidyQuarantines(); err != nil {
		log.Printf("tidy the quarantine: %v", err)
	}
	c.worker.Go(c.work)
	return c, nil
}

// stop finishes the current file. Jobs that did not start are dropped, so their files stay where they are.
func (c *cleaner) stop() {
	c.mutex.Lock()
	c.cancel()
	c.hasWork.Broadcast()
	c.mutex.Unlock()
	c.worker.Wait()
}

func (c *cleaner) work() {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for {
		for len(c.jobs) == 0 && c.ctx.Err() == nil {
			c.hasWork.Wait()
		}
		if c.ctx.Err() != nil {
			return
		}
		job := c.jobs[0]
		c.mutex.Unlock()
		result := cleanupResult{Batch: job.batch, Failed: []cleanupFailure{}}
		job.run(c.ctx, &result)
		c.onChange()
		c.mutex.Lock()
		c.jobs = c.jobs[1:]
		c.results = append(c.results, result)
		if len(c.results) > 50 {
			c.results = c.results[1:]
		}
	}
}

func (c *cleaner) enqueue(job cleanupJob) string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	// The name of a batch is also its folder, so it has to be unique.
	now := time.Now().Truncate(time.Millisecond)
	if !now.After(c.lastBatch) {
		now = c.lastBatch.Add(time.Millisecond)
	}
	c.lastBatch = now
	job.batch = now.Format("2006-01-02_15-04-05.000")
	c.jobs = append(c.jobs, job)
	c.hasWork.Broadcast()
	return job.batch
}

// pending returns the content hashes and paths that are waiting for a job.
// isBusy tells whether a cleanup is waiting or running.
func (c *cleaner) isBusy() bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return len(c.jobs) > 0
}

func (c *cleaner) pending() (hashes, paths map[string]bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	hashes, paths = map[string]bool{}, map[string]bool{}
	for _, job := range c.jobs {
		for _, hash := range job.hashes {
			hashes[hash] = true
		}
		for _, path := range job.paths {
			paths[path] = true
		}
	}
	return hashes, paths
}

type cleanupStatus struct {
	Pending int             `json:"pending"`
	Results []cleanupResult `json:"results"`
}

func (c *cleaner) status() cleanupStatus {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return cleanupStatus{len(c.jobs), append([]cleanupResult{}, c.results...)}
}

func (r *cleanupResult) fail(path string, err error) {
	var forUser userError
	message := "It could not be moved. The log of the package has the details."
	switch {
	case errors.As(err, &forUser):
		message = forUser.message
	case errors.Is(err, errFileChanged):
		message = "The file has changed since the last scan."
	case errors.Is(err, fs.ErrNotExist):
		message = "The file no longer exists."
	case errors.Is(err, fs.ErrPermission):
		message = "TidyNAS needs Read/Write access to this shared folder."
	case errors.Is(err, context.Canceled):
		message = "The package was stopped."
	default:
		log.Printf("clean up %s: %v", path, err)
	}
	r.Failed = append(r.Failed, cleanupFailure{path, message})
}

func (c *cleaner) clean(request cleanupRequest) string {
	job := cleanupJob{}
	for _, group := range request.Groups {
		job.hashes = append(job.hashes, group.Hash)
	}
	for _, photo := range slices.Concat(request.Photos, request.Keep) {
		job.paths = append(job.paths, photo.Path)
	}
	for _, move := range request.Moves {
		job.paths = append(job.paths, move.Path)
	}
	for _, group := range request.Similar {
		for _, file := range group.Remove {
			job.paths = append(job.paths, file.Path)
		}
	}
	// The batch is only known once the job is queued, so it is read from the result.
	job.run = func(ctx context.Context, result *cleanupResult) {
		for _, move := range request.Moves {
			if err := c.moveToFolder(ctx, move, result.Batch); err != nil {
				result.fail(move.Path, err)
				continue
			}
			result.Moved++
		}
		for _, group := range request.Groups {
			c.cleanGroup(ctx, group, result)
		}
		for _, group := range request.Similar {
			c.cleanSimilar(ctx, group, result)
		}
		for _, folder := range request.Folders {
			c.cleanFolder(ctx, folder, result)
		}
		for _, photo := range request.Photos {
			file, err := c.store.file(photo)
			if err == nil {
				err = c.moveToQuarantine(ctx, file, result.Batch, "")
			}
			if err != nil {
				result.fail(photo.Path, err)
				continue
			}
			result.Done++
		}
		for _, folder := range request.EmptyFolders {
			// A file that came after the scan, or one that failed, keeps the folder. That is no error.
			if err := c.removeEmptyFolder(folder, result.Batch); err != nil && !errors.Is(err, errNotEmpty) {
				result.fail(folder, err)
			}
		}
		for _, photo := range request.Keep {
			if _, err := c.store.Exec(`INSERT INTO reviewed (path, version, batch) VALUES (?, ?, ?)
				ON CONFLICT (path) DO UPDATE SET version = excluded.version, batch = excluded.batch`,
				photo.Path, photo.Version, result.Batch); err != nil {
				result.fail(photo.Path, err)
			}
		}
	}
	return c.enqueue(job)
}

var errNoOtherCopy = userError{message: "Not removed, because no other intact copy was found."}

// cleanGroup removes copies. Right before that it reads a copy that stays and every copy that goes.
func (c *cleaner) cleanGroup(ctx context.Context, request groupCleanup, result *cleanupResult) {
	failAll := func(err error) {
		for _, path := range request.Remove {
			result.fail(path, err)
		}
	}
	files, err := c.store.filesWithHash(request.Hash)
	if err != nil {
		failAll(err)
		return
	}
	keep := maps.Clone(files)
	for _, path := range request.Remove {
		delete(keep, path)
	}

	var kept os.FileInfo
	keptPath := ""
	for _, path := range slices.Sorted(maps.Keys(keep)) {
		if c.verify(ctx, keep[path]) == nil {
			if kept, err = os.Lstat(path); err == nil {
				keptPath = path
				break
			}
			kept = nil
		}
	}
	if kept == nil && !(request.AllowNone && len(keep) == 0) {
		failAll(errNoOtherCopy)
		return
	}

	failedBefore := len(result.Failed)
	for _, path := range request.Remove {
		file, isKnown := files[path]
		err := error(errFileChanged)
		if isKnown {
			err = c.verify(ctx, file)
		}
		if err == nil && kept != nil {
			// The same file can be reachable under two paths.
			if info, statError := os.Lstat(path); statError != nil || os.SameFile(info, kept) {
				err = errNoOtherCopy
			}
		}
		if err == nil {
			err = c.moveToQuarantine(ctx, file, result.Batch, keptPath)
		}
		if err != nil {
			result.fail(path, err)
			continue
		}
		result.Done++
	}
	if len(keep) > 1 && len(result.Failed) == failedBefore {
		// These copies were all chosen to stay, so don't ask about them again.
		err := c.store.transaction(func(tx *sql.Tx) error {
			return saveKeptGroup(tx, request.Hash, kept.Size(), slices.Sorted(maps.Keys(keep)))
		})
		if err != nil {
			log.Printf("remember kept copies: %v", err)
		}
	}
}

func (c *cleaner) verify(ctx context.Context, file indexedFile) error {
	hash, err := hashUnchanged(file.foundFile, func(open *os.File) (string, error) {
		return hashAll(ctx, open, func(int) {})
	})
	if err == nil && hash != file.hash {
		return errFileChanged
	}
	return err
}

// moveToQuarantine moves a file away. kept is the file that stays in its place, if there is one.
func (c *cleaner) moveToQuarantine(ctx context.Context, file indexedFile, batch, kept string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	info, err := os.Lstat(file.path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != file.size || info.ModTime().UnixNano() != file.mtime {
		return errFileChanged
	}
	share, err := c.shareOf(file.path)
	if err != nil {
		return err
	}
	stored := filepath.Join(share, quarantineFolder, batch, strings.TrimPrefix(file.path, share+"/"))
	// Only TidyNAS gets in here. Otherwise files from private folders could become visible to others.
	if err := os.MkdirAll(filepath.Dir(stored), 0o700); err != nil {
		return err
	}
	// The record comes first, so a crash can't leave a moved file without one.
	row, err := c.store.Exec(`INSERT INTO quarantine (batch, original, stored, size, mtime, hash, moved, is_settled, kept)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`, batch, file.path, stored, file.size, file.mtime, file.hash, time.Now().Unix(), kept)
	if err != nil {
		return err
	}
	id, err := row.LastInsertId()
	if err != nil {
		return err
	}
	if err := renameToNew(file.path, stored); err != nil {
		_, deleteError := c.store.Exec("DELETE FROM quarantine WHERE id = ?", id)
		removeEmptyFolders(filepath.Dir(stored))
		return errors.Join(err, deleteError)
	}
	return c.store.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE quarantine SET is_settled = 1 WHERE id = ?", id); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM files WHERE path = ?", file.path)
		return err
	})
}

func (c *cleaner) shareOf(path string) (string, error) {
	shares, err := listShares(c.volumes)
	if err != nil {
		return "", err
	}
	for _, share := range shares {
		if isInside(path, share.Path) && path != share.Path {
			return share.Path, nil
		}
	}
	return "", fmt.Errorf("%s is in no shared folder", path)
}

// renameToNew refuses to replace an existing file.
func renameToNew(from, to string) error {
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return userError{message: "Another file with this name exists there now."}
	}
	return os.Rename(from, to)
}

// removeEmptyFolders removes a folder of the quarantine and its parents, as long as they are empty.
// Thumbnails that DSM made of the files in there go with them, as in removeEmptyFolder.
func removeEmptyFolders(folder string) {
	for strings.Contains(folder, "/"+quarantineFolder) {
		if _, err := emptyContent(folder); err != nil || os.RemoveAll(folder) != nil {
			return
		}
		folder = filepath.Dir(folder)
	}
}

// tidyQuarantines removes the empty folders that are left in the quarantines, also by earlier versions.
// A folder that can't be removed doesn't stop the others.
func (c *cleaner) tidyQuarantines() error {
	shares, err := listShares(c.volumes)
	if err != nil {
		return err
	}
	var errs []error
	for _, share := range shares {
		// Only where TidyNAS was given access can it have moved files to.
		if !share.IsReadable {
			continue
		}
		quarantine := filepath.Join(share.Path, quarantineFolder)
		var folders []string
		err := filepath.WalkDir(quarantine, func(path string, entry fs.DirEntry, err error) error {
			switch {
			case path == quarantine && errors.Is(err, fs.ErrNotExist):
				return fs.SkipAll
			case err != nil:
				errs = append(errs, err)
				return nil
			case !entry.IsDir():
			case isLeftover(entry.Name(), true):
				return fs.SkipDir
			default:
				folders = append(folders, path)
			}
			return nil
		})
		if err != nil {
			errs = append(errs, err)
		}
		// The deepest folders first, so that their parents can become empty.
		for _, folder := range slices.Backward(folders) {
			if _, err := emptyContent(folder); err == nil {
				if err := os.RemoveAll(folder); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	return errors.Join(errs...)
}

type quarantined struct {
	ID       int64     `json:"id"`
	Batch    string    `json:"batch"`
	Original string    `json:"original"`
	Size     int64     `json:"size"`
	Moved    time.Time `json:"moved"`
	Type     string    `json:"type"`
	Kept     string    `json:"kept"` // the file that stayed in its place, if any
	stored   string
	hash     string
	mtime    int64
	settled  bool
}

// quarantineFilter selects one file, one batch or, with neither, everything.
type quarantineFilter struct {
	ID    int64  `json:"id"`
	Batch string `json:"batch"`
}

func (s *store) quarantined(filter quarantineFilter) ([]quarantined, error) {
	rows, err := s.Query(`SELECT id, batch, original, stored, size, mtime, hash, moved, is_settled, kept FROM quarantine
		WHERE (? = 0 OR id = ?) AND (? = '' OR batch = ?) ORDER BY batch DESC, original`,
		filter.ID, filter.ID, filter.Batch, filter.Batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []quarantined{}
	for rows.Next() {
		var item quarantined
		var moved int64
		if err := rows.Scan(&item.ID, &item.Batch, &item.Original, &item.stored, &item.Size, &item.mtime, &item.hash, &moved, &item.settled, &item.Kept); err != nil {
			return nil, err
		}
		item.Moved = time.Unix(moved, 0)
		item.Type = fileType(item.Original)
		result = append(result, item)
	}
	return result, rows.Err()
}

func (c *cleaner) forEach(filter quarantineFilter, after func(context.Context, *cleanupResult) error, work func(quarantined) error) string {
	return c.enqueue(cleanupJob{run: func(ctx context.Context, result *cleanupResult) {
		items, err := c.store.quarantined(filter)
		if err != nil {
			result.fail("", err)
			return
		}
		for _, item := range items {
			err := ctx.Err()
			if err == nil {
				err = work(item)
			}
			if err != nil {
				result.fail(item.Original, err)
				continue
			}
			result.Done++
		}
		if err := after(ctx, result); err != nil {
			result.fail("", err)
		}
	}})
}

// restore moves files back. An undo also takes back what was decided together with the removal.
func (c *cleaner) restore(filter quarantineFilter, isUndo bool) string {
	after := func(ctx context.Context, result *cleanupResult) error {
		if !isUndo || filter.Batch == "" {
			return nil
		}
		if err := c.undoMoves(ctx, filter.Batch, result); err != nil {
			return err
		}
		_, err := c.store.Exec("DELETE FROM reviewed WHERE batch = ?", filter.Batch)
		_, keptError := c.store.Exec("DELETE FROM similar_kept WHERE batch = ?", filter.Batch)
		_, folderError := c.restoreEmptyFolders(filter.Batch)
		return errors.Join(err, keptError, folderError)
	}
	return c.forEach(filter, after, func(item quarantined) error {
		if err := os.MkdirAll(filepath.Dir(item.Original), 0o755); err != nil {
			return err
		}
		if err := renameToNew(item.stored, item.Original); err != nil {
			return err
		}
		removeEmptyFolders(filepath.Dir(item.stored))
		return c.store.transaction(func(tx *sql.Tx) error {
			version := foundFile{size: item.Size, mtime: item.mtime}.version()
			statements := []struct {
				query     string
				arguments []any
			}{
				{"DELETE FROM quarantine WHERE id = ?", []any{item.ID}},
				{`INSERT INTO files (path, size, mtime, scan, hash) VALUES (?, ?, ?, 0, ?) ON CONFLICT (path) DO NOTHING`,
					[]any{item.Original, item.Size, item.mtime, item.hash}},
				{"DELETE FROM kept_groups WHERE hash = ?", []any{item.hash}},
			}
			if !isUndo {
				// Taking a file out of the quarantine means keeping it.
				statements = append(statements, struct {
					query     string
					arguments []any
				}{`INSERT INTO reviewed (path, version, batch) VALUES (?, ?, '')
					ON CONFLICT (path) DO UPDATE SET version = excluded.version, batch = ''`, []any{item.Original, version}})
			}
			for _, statement := range statements {
				if _, err := tx.Exec(statement.query, statement.arguments...); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func (c *cleaner) deleteForever(filter quarantineFilter) string {
	return c.forEach(filter, func(context.Context, *cleanupResult) error { return c.tidyQuarantines() }, func(item quarantined) error {
		// A missing file may only be on a volume that isn't there at the moment, so keep its record then.
		if err := os.Remove(item.stored); err != nil {
			return err
		}
		removeEmptyFolders(filepath.Dir(item.stored))
		_, err := c.store.Exec("DELETE FROM quarantine WHERE id = ?", item.ID)
		return err
	})
}

// recover settles files that were on the move when the package ended unexpectedly.
func (c *cleaner) recover() error {
	if err := c.recoverMoves(); err != nil {
		return err
	}
	items, err := c.store.quarantined(quarantineFilter{})
	if err != nil {
		return err
	}
	exists := func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}
	for _, item := range items {
		if item.settled && (exists(item.stored) || !exists(item.Original)) {
			continue
		}
		query := ""
		if exists(item.stored) {
			query = "UPDATE quarantine SET is_settled = 1 WHERE id = ?"
		} else if exists(item.Original) {
			query = "DELETE FROM quarantine WHERE id = ?"
		} else {
			continue
		}
		if _, err := c.store.Exec(query, item.ID); err != nil {
			return err
		}
	}
	return nil
}
