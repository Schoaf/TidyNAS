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

func (s *store) queryIndexed(query string, arguments ...any) ([]indexedFile, error) {
	rows, err := s.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []indexedFile{}
	for rows.Next() {
		var file indexedFile
		if err := rows.Scan(&file.path, &file.size, &file.mtime, &file.hash); err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

func (s *store) filesWithHash(hash string) (map[string]indexedFile, error) {
	files, err := s.queryIndexed("SELECT path, size, mtime, hash FROM files WHERE hash = ? AND hash <> ''", hash)
	result := map[string]indexedFile{}
	for _, file := range files {
		result[file.path] = file
	}
	return result, err
}

// filesInFolder returns the files directly in a folder, without those that only serve the system.
func (s *store) filesInFolder(folder string) ([]indexedFile, error) {
	files, err := s.queryIndexed(`SELECT path, size, mtime, hash FROM files
		WHERE rtrim(path, replace(path, '/', '')) = ? ORDER BY path`, folder+"/")
	return slices.DeleteFunc(files, func(file indexedFile) bool { return isSystemFile(filepath.Base(file.path)) }), err
}

// contentCount counts the files in a folder and below it that make it full, as of the last scan.
func (s *store) contentCount(folder string) (int, error) {
	rows, err := s.Query("SELECT path FROM files WHERE "+belowFolder, folder, folder)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return 0, err
		}
		if !isLeftover(filepath.Base(path), false) {
			count++
		}
	}
	return count, rows.Err()
}

type photo struct {
	fileRef
	Size    int64  `json:"size"`
	Problem string `json:"problem,omitempty"` // why TidyNAS could not read it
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
			visit(photo{fileRef: fileRef{file.path, file.version()}, Size: file.size})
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
