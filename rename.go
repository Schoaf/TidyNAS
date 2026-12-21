package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// pathColumns hold paths that move with a renamed folder. Columns that must be unique come first in their table.
var pathColumns = []struct {
	table, column string
	isUnique      bool
}{
	{"files", "path", true},
	{"details", "path", true},
	{"similar", "path", false},
	{"clutter", "path", true},
	{"folders", "path", true},
	{"reviewed", "path", true},
	{"removed_folders", "path", false},
	{"quarantine", "original", false},
	{"moves", "source", false},
	{"moves", "target", false},
	{"folder_rules", "first", false},
	{"folder_rules", "second", false},
}

// checkFolderName refuses names that would hide the folder from the scan or are no plain name.
func checkFolderName(name string) error {
	switch {
	case name == "" || strings.TrimSpace(name) != name:
		return badRequest("Enter a name without spaces at the start or the end.")
	case name == "." || name == ".." || strings.ContainsAny(name, "/\x00"):
		return badRequest("A name can't contain a slash.")
	case !utf8.ValidString(name) || len(name) > 255:
		return badRequest("The name is too long.")
	case isSkippedFolder(name) || strings.HasPrefix(name, "#"):
		return badRequest("Names that start with @ or # are kept for DSM. TidyNAS would not scan that folder any more.")
	}
	return nil
}

// renameFolder gives a folder a new name and moves everything TidyNAS knows about it along.
// It never replaces another folder or file.
func (a *app) renameFolder(folder, name string) (string, error) {
	folder = filepath.Clean(folder)
	if err := checkFolderName(name); err != nil {
		return "", err
	}
	a.starting.Lock()
	defer a.starting.Unlock()
	if state := a.scanner.current(); state.IsRunning && state.Phase == "files" {
		return "", badRequest("Wait until step 1 of the scan has finished, or pause the scan.")
	}
	if a.cleaner.isBusy() {
		return "", badRequest("Wait until the cleanup has finished.")
	}
	if strings.Contains(folder+"/", "/"+quarantineFolder+"/") {
		return "", badRequest("The quarantine can't be renamed.")
	}
	if _, err := a.cleaner.shareOf(folder); err != nil {
		return "", badRequest("A shared folder itself can't be renamed here. Use DSM for that.")
	}
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		if errors.Is(err, fs.ErrNotExist) || err == nil {
			return "", badRequest("The folder does not exist any more.")
		}
		return "", err
	}
	target := filepath.Join(filepath.Dir(folder), name)
	if target == folder {
		return target, nil
	}
	if err := renameToNew(folder, target); err != nil {
		var userErr userError
		if errors.As(err, &userErr) {
			return "", badRequest("Another folder or file already has this name.")
		}
		return "", err
	}
	if err := a.store.movePaths(folder, target); err != nil {
		// Without the index the next scan would see the files as new. Put the folder back.
		return "", errors.Join(err, os.Rename(target, folder))
	}
	a.filesChanged()
	return target, nil
}

// movePaths changes all paths in and below a folder to a new folder.
func (s *store) movePaths(from, to string) error {
	return s.transaction(func(tx *sql.Tx) error {
		for _, place := range pathColumns {
			below := place.column + " = ? OR (" + place.column + " >= ? || '/' AND " + place.column + " < ? || '0')"
			if place.isUnique {
				// Entries left over from an earlier folder of that name would be in the way.
				if _, err := tx.Exec("DELETE FROM "+place.table+" WHERE "+below, to, to, to); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("UPDATE OR IGNORE "+place.table+" SET "+place.column+" = ? || substr("+place.column+", ?) WHERE "+below,
				to, len(from)+1, from, from, from); err != nil {
				return err
			}
		}
		// Paths in the decisions are only shown, but they tell which copies are new.
		for _, table := range []string{"kept_groups", "similar_kept"} {
			if err := movePathLists(tx, table, from, to); err != nil {
				return err
			}
		}
		return nil
	})
}

func movePathLists(tx *sql.Tx, table, from, to string) error {
	rows, err := tx.Query("SELECT rowid, paths FROM "+table+" WHERE instr(paths, ?) > 0", from)
	if err != nil {
		return err
	}
	changed := map[int64]string{}
	for rows.Next() {
		var id int64
		var data string
		if err := rows.Scan(&id, &data); err != nil {
			rows.Close()
			return err
		}
		var paths []string
		if err := json.Unmarshal([]byte(data), &paths); err != nil {
			continue
		}
		isChanged := false
		for index, path := range paths {
			if isInside(path, from) {
				paths[index], isChanged = to+path[len(from):], true
			}
		}
		if isChanged {
			moved, err := json.Marshal(paths)
			if err != nil {
				rows.Close()
				return err
			}
			changed[id] = string(moved)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, data := range changed {
		if _, err := tx.Exec("UPDATE "+table+" SET paths = ? WHERE rowid = ?", data, id); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) renameFolderHandler(r *http.Request) (any, error) {
	var input struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := readJSON(r, &input); err != nil {
		return nil, err
	}
	path, err := a.renameFolder(input.Path, input.Name)
	return map[string]string{"path": path}, err
}
