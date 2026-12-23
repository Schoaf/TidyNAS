package main

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// maxEmptyFolders limits the list. Each one is looked at on the disk before it is shown.
const maxEmptyFolders = 500

var leftoverNames = []string{".DS_Store", "Thumbs.db", "desktop.ini", ".localized"}

// isLeftover tells whether a file only belongs to the system or to other files, and is no content of its own:
// thumbnails of DSM, notes of macOS and Windows about a folder, and the resource parts of Mac files.
func isLeftover(name string, isFolder bool) bool {
	if isFolder {
		return name == "@eaDir"
	}
	return slices.Contains(leftoverNames, name) || strings.HasPrefix(name, "._")
}

type emptyFolder struct {
	Path string `json:"path"`
	emptyContents
}

// emptyContents is what an empty folder still holds.
type emptyContents struct {
	// Leftovers are files such as thumbnails, which go together with the folder, counted by their kind:
	// the name, or @eaDir and ._* for the thumbnails of DSM and the resource parts of Mac files.
	Leftovers map[string]int `json:"leftovers"`
	// Folders are the empty folders below it.
	Folders int `json:"folders"`
}

// leftoverKind names the kind of leftover a file is.
func leftoverKind(name string) string {
	if strings.HasPrefix(name, "._") {
		return "._*"
	}
	return name
}

// emptyContent tells what is in a folder and the folders below it. It fails when anything else than leftovers is there.
// Even an empty file counts as content, because its name can be what matters.
func emptyContent(folder string) (emptyContents, error) {
	contents := emptyContents{Leftovers: map[string]int{}}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case path == folder:
		case isLeftover(entry.Name(), entry.IsDir()):
			contents.Leftovers[leftoverKind(entry.Name())]++
			if entry.IsDir() {
				return fs.SkipDir
			}
		case entry.IsDir() && !isSkippedFolder(entry.Name()):
			contents.Folders++
		default:
			return errNotEmpty
		}
		return nil
	})
	return contents, err
}

var errNotEmpty = userError{message: "The folder is not empty any more."}

// emptyFolders returns the empty folders below a folder, or in all scanned folders, as of now.
// Inside an empty folder, only the outermost one is listed.
func (s *store) emptyFolders(below string) ([]emptyFolder, error) {
	// Leftovers are in the index too, but they don't make a folder full.
	query := `SELECT path FROM folders WHERE NOT EXISTS (SELECT 1 FROM files
		WHERE files.path >= folders.path || '/' AND files.path < folders.path || '0' AND files.path NOT LIKE '%/.\_%' ESCAPE '\'`
	arguments := []any{}
	for _, name := range leftoverNames {
		query += " AND files.path NOT LIKE ?"
		arguments = append(arguments, "%/"+name)
	}
	query += ")"
	if below != "" {
		query += " AND path >= ? || '/' AND path < ? || '0'"
		arguments = append(arguments, below, below)
	}
	rows, err := s.Query(query+" ORDER BY path", arguments...)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return nil, err
		}
		paths = append(paths, path)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := []emptyFolder{}
	for _, path := range paths {
		if len(result) >= maxEmptyFolders {
			break
		}
		if len(result) > 0 && isInside(path, result[len(result)-1].Path) {
			continue
		}
		// New files may have come since the scan.
		if contents, err := emptyContent(path); err == nil {
			result = append(result, emptyFolder{path, contents})
		}
	}
	return result, nil
}

// removeEmptyFolder deletes an empty folder with its leftovers. Folders can be made again, but the leftovers are gone.
func (c *cleaner) removeEmptyFolder(folder, batch string) error {
	folder = filepath.Clean(folder)
	if _, err := c.shareOf(folder); err != nil {
		return userError{message: "A shared folder itself can't be removed."}
	}
	if _, err := emptyContent(folder); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return userError{message: "The folder does not exist any more."}
		}
		return err
	}
	var folders []string
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && isLeftover(entry.Name(), true) {
			return fs.SkipDir
		}
		if entry.IsDir() {
			folders = append(folders, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range folders {
		if _, err := c.store.Exec("INSERT INTO removed_folders (batch, path) VALUES (?, ?)", batch, path); err != nil {
			return err
		}
	}
	// The deepest folders first.
	for _, path := range slices.Backward(folders) {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if isLeftover(entry.Name(), entry.IsDir()) {
				if err := os.RemoveAll(filepath.Join(path, entry.Name())); err != nil {
					return err
				}
			}
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	// The leftovers were in the index too.
	return c.store.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM folders WHERE path = ? OR (path >= ? || '/' AND path < ? || '0')", folder, folder, folder); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM files WHERE "+belowFolder, folder, folder)
		return err
	})
}

// restoreEmptyFolders makes the folders of a removal again.
func (c *cleaner) restoreEmptyFolders(batch string) (int, error) {
	rows, err := c.store.Query("SELECT path FROM removed_folders WHERE batch = ? ORDER BY path", batch)
	if err != nil {
		return 0, err
	}
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return 0, err
		}
		paths = append(paths, path)
	}
	rows.Close()
	restored := 0
	for _, path := range paths {
		if err := os.MkdirAll(path, 0o777); err != nil {
			return restored, err
		}
		// Known again, so that they are listed until the next scan.
		if _, err := c.store.Exec("INSERT INTO folders (path, scan) VALUES (?, (SELECT coalesce(max(scan), 0) FROM folders)) ON CONFLICT (path) DO NOTHING", path); err != nil {
			return restored, err
		}
		restored++
	}
	_, err = c.store.Exec("DELETE FROM removed_folders WHERE batch = ?", batch)
	return restored, err
}

func (a *app) listEmptyFolders(r *http.Request) (any, error) {
	return a.store.emptyFolders(r.URL.Query().Get("folder"))
}

func (a *app) removeEmptyFolders(r *http.Request) (any, error) {
	var folders []string
	if err := readJSON(r, &folders); err != nil {
		return nil, err
	}
	a.starting.Lock()
	defer a.starting.Unlock()
	if state := a.scanner.current(); state.IsRunning && state.Phase == "files" {
		return nil, badRequest("Wait until step 1 of the scan has finished, or pause the scan.")
	}
	result := cleanupResult{Batch: "folders-" + time.Now().Format("2006-01-02_15-04-05.000"), Failed: []cleanupFailure{}}
	for _, folder := range folders {
		if err := a.cleaner.removeEmptyFolder(folder, result.Batch); err != nil {
			result.fail(folder, err)
			continue
		}
		result.Done++
	}
	return result, nil
}

func (a *app) restoreEmptyFolders(r *http.Request) (any, error) {
	restored, err := a.cleaner.restoreEmptyFolders(r.PathValue("batch"))
	return map[string]int{"restored": restored}, err
}
