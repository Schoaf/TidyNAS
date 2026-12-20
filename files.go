package main

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// indexedFile is a file as the last scan found it.
type indexedFile struct {
	foundFile
	hash string
}

// version changes whenever the file does. It is text, because JavaScript would round the number.
func (f foundFile) version() string { return fmt.Sprintf("%d-%d", f.size, f.mtime) }

// file returns the indexed file, if it is still the version that the user saw.
func (s *store) file(ref fileRef) (indexedFile, error) {
	file := indexedFile{foundFile: foundFile{path: ref.Path}}
	err := s.QueryRow("SELECT size, mtime, hash FROM files WHERE path = ?", ref.Path).Scan(&file.size, &file.mtime, &file.hash)
	if errors.Is(err, sql.ErrNoRows) || err == nil && file.version() != ref.Version {
		return file, errFileChanged
	}
	return file, err
}

func (s *store) filesWithHash(hash string) (map[string]indexedFile, error) {
	rows, err := s.Query("SELECT path, size, mtime, hash FROM files WHERE hash = ? AND hash <> ''", hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := map[string]indexedFile{}
	for rows.Next() {
		var file indexedFile
		if err := rows.Scan(&file.path, &file.size, &file.mtime, &file.hash); err != nil {
			return nil, err
		}
		files[file.path] = file
	}
	return files, rows.Err()
}

type photo struct {
	fileRef
	Size int64 `json:"size"`
}

type photoPage struct {
	Photos []photo `json:"photos"`
	Total  int     `json:"total"`
}

// unreviewedPhotos calls visit for every photo in a folder that was not looked at yet, by path.
func (s *store) unreviewedPhotos(folder string, visit func(photo)) error {
	// "0" comes right after "/", so this is the range of all paths below the folder.
	rows, err := s.Query(`SELECT files.path, size, mtime, coalesce(reviewed.version, '') FROM files
		LEFT JOIN reviewed ON reviewed.path = files.path
		WHERE files.path >= ? || '/' AND files.path < ? || '0' ORDER BY files.path`, folder, folder)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var file foundFile
		var reviewed string
		if err := rows.Scan(&file.path, &file.size, &file.mtime, &reviewed); err != nil {
			return err
		}
		if fileType(file.path) == "photo" && file.version() != reviewed {
			visit(photo{fileRef{file.path, file.version()}, file.size})
		}
	}
	return rows.Err()
}

func (s *store) photoPage(folder string, pending map[string]bool, offset, limit int) (photoPage, error) {
	page := photoPage{Photos: []photo{}}
	err := s.unreviewedPhotos(strings.TrimSuffix(folder, "/"), func(found photo) {
		if pending[found.Path] {
			return
		}
		if page.Total >= offset && len(page.Photos) < limit {
			page.Photos = append(page.Photos, found)
		}
		page.Total++
	})
	return page, err
}

// photoFolders lists all folders with photos to look at, and the folders above them.
func (s *store) photoFolders() ([]string, error) {
	selected := []string{}
	if err := s.setting("folders", &selected); err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, share := range withoutNested(selected) {
		err := s.unreviewedPhotos(share, func(photo photo) {
			for folder := filepath.Dir(photo.Path); isInside(folder, share) && !found[folder]; folder = filepath.Dir(folder) {
				found[folder] = true
			}
		})
		if err != nil {
			return nil, err
		}
	}
	folders := make([]string, 0, len(found))
	for folder := range found {
		folders = append(folders, folder)
	}
	slices.Sort(folders)
	return folders, nil
}
