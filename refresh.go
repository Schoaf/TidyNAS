package main

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// directlyIn is the condition for the paths right in a folder, given with a slash at the end.
const directlyIn = "rtrim(path, replace(path, '/', '')) = ?"

// refreshFolder brings what the index knows right in a folder up to date with the disk, without looking deeper.
// Files that are gone leave the index, changed ones lose their hashes, new ones come in without hashes,
// and subfolders that are gone leave with all below them. New subfolders wait for the next scan, because their size needs one.
// It tells whether the folder is gone and whether the index changed.
func (s *store) refreshFolder(folder string) (isGone, hasChanged bool, err error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		// Without its parent, the folder may only be on a volume that isn't there at the moment.
		if _, err := os.Stat(filepath.Dir(folder)); err != nil {
			return false, false, nil
		}
		return true, true, s.forgetFolder(folder)
	}
	if err != nil {
		// What can't be read is shown as the scan found it.
		return false, false, nil
	}
	skip, err := s.skipped()
	if err != nil {
		return false, false, err
	}
	onDisk := map[string]foundFile{}
	isOnDisk := map[string]bool{} // files that count, also those with more names, which only a scan can tell apart
	folders := map[string]bool{}
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		if entry.IsDir() {
			if !isSkippedFolder(entry.Name()) && !skip.matches(path) {
				folders[path] = true
			}
			continue
		}
		if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), partPrefix) || skip.matchesFile(path) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		isOnDisk[path] = true
		if stat, isUnix := info.Sys().(*syscall.Stat_t); !isUnix || stat.Nlink <= 1 {
			onDisk[path] = foundFile{path, info.Size(), info.ModTime().UnixNano()}
		}
	}

	indexed, err := s.queryIndexed("SELECT path, size, mtime, hash FROM files WHERE "+directlyIn, folder+"/")
	if err != nil {
		return false, false, err
	}
	known, err := s.knownSubfolders(folder)
	if err != nil {
		return false, false, err
	}
	err = s.transaction(func(tx *sql.Tx) error {
		for _, file := range indexed {
			found, isFound := onDisk[file.path]
			switch {
			case !isOnDisk[file.path]:
				hasChanged = true
				if _, err := tx.Exec("DELETE FROM files WHERE path = ?", file.path); err != nil {
					return err
				}
			case isFound && (found.size != file.size || found.mtime != file.mtime):
				hasChanged = true
				if _, err := tx.Exec("UPDATE files SET size = ?, mtime = ?, sample = '', hash = '' WHERE path = ?", found.size, found.mtime, file.path); err != nil {
					return err
				}
			}
			delete(onDisk, file.path)
		}
		for _, file := range onDisk {
			hasChanged = true
			if _, err := tx.Exec("INSERT INTO files (path, size, mtime, scan) VALUES (?, ?, ?, (SELECT coalesce(max(scan), 0) FROM files)) ON CONFLICT (path) DO NOTHING",
				file.path, file.size, file.mtime); err != nil {
				return err
			}
		}
		for _, path := range known {
			if !folders[path] {
				hasChanged = true
				if err := forgetFolder(tx, path); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return false, hasChanged, err
}

// knownSubfolders lists the folders right in a folder that the index knows, with files or without.
func (s *store) knownSubfolders(folder string) ([]string, error) {
	rows, err := s.Query(`SELECT substr(path, 1, length(?) + instr(substr(path, length(?) + 2), '/')) FROM files
		WHERE `+belowFolder+` AND instr(substr(path, length(?) + 2), '/') > 0
		UNION SELECT path FROM folders WHERE `+directlyIn,
		folder, folder, folder, folder, folder, folder+"/")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths, rows.Err()
}

func (s *store) forgetFolder(folder string) error {
	return s.transaction(func(tx *sql.Tx) error { return forgetFolder(tx, folder) })
}

// forgetFolder takes a folder and all below it out of the index.
func forgetFolder(tx *sql.Tx, folder string) error {
	if _, err := tx.Exec("DELETE FROM files WHERE "+belowFolder, folder, folder); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM folders WHERE path = ? OR (path >= ? || '/' AND path < ? || '0')", folder, folder, folder)
	return err
}
