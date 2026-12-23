package main

import (
	"cmp"
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// maxFolderFiles limits the list of files directly in a folder. The largest ones are the interesting ones.
const maxFolderFiles = 200

type folderSize struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Files int    `json:"files"`
}

type sizedFile struct {
	fileRef
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Type     string    `json:"type"`
	Copies   int       `json:"copies"` // identical files elsewhere
}

type folderSpace struct {
	folderSize
	Share   string       `json:"share"`  // empty at the top, where the folders are the shares
	IsGone  bool         `json:"isGone"` // the folder is not on the disk any more
	Folders []folderSize `json:"folders"`
	Largest []sizedFile  `json:"largest"` // directly in the folder
}

// belowFolder is the range of all paths below a folder: "0" comes right after "/".
const belowFolder = "files.path >= ? || '/' AND files.path < ? || '0'"

func (s *store) sizeOf(folder string) (folderSize, error) {
	result := folderSize{Path: folder}
	err := s.QueryRow("SELECT coalesce(sum(size), 0), count(*) FROM files WHERE "+belowFolder, folder, folder).Scan(&result.Size, &result.Files)
	return result, err
}

// space adds up what the last scan found in a folder and in each folder below it.
func (s *store) space(folder string) (folderSpace, error) {
	result := folderSpace{Folders: []folderSize{}, Largest: []sizedFile{}}
	selected := []string{}
	if err := s.setting("folders", &selected); err != nil {
		return result, err
	}
	if folder == "" {
		for _, share := range withoutNested(selected) {
			found, err := s.sizeOf(share)
			if err != nil {
				return result, err
			}
			result.Folders = append(result.Folders, found)
			result.Size += found.Size
			result.Files += found.Files
		}
		sortBySize(result.Folders)
		return result, nil
	}
	share := slices.IndexFunc(selected, func(share string) bool { return isInside(folder, share) })
	if share < 0 {
		return result, badRequest("This folder is not scanned.")
	}
	result.Share = selected[share]
	var err error
	if result.folderSize, err = s.sizeOf(folder); err != nil {
		return result, err
	}
	rows, err := s.Query(`SELECT substr(path, 1, length(?) + instr(substr(path, length(?) + 2), '/')) AS child, sum(size), count(*)
		FROM files WHERE `+belowFolder+` AND instr(substr(path, length(?) + 2), '/') > 0 GROUP BY child`,
		folder, folder, folder, folder, folder)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var child folderSize
		if err := rows.Scan(&child.Path, &child.Size, &child.Files); err != nil {
			return result, err
		}
		result.Folders = append(result.Folders, child)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	sortBySize(result.Folders)
	result.Largest, err = s.sizedFiles("WHERE rtrim(path, replace(path, '/', '')) = ? ORDER BY size DESC, path LIMIT ?", folder+"/", maxFolderFiles)
	return result, err
}

func sortBySize(folders []folderSize) {
	slices.SortFunc(folders, func(a, b folderSize) int { return cmp.Or(cmp.Compare(b.Size, a.Size), cmp.Compare(a.Path, b.Path)) })
}

func (s *store) sizedFiles(condition string, arguments ...any) ([]sizedFile, error) {
	rows, err := s.Query(`SELECT path, size, mtime, CASE WHEN hash = '' THEN 0 ELSE
		(SELECT count(*) - 1 FROM files AS other WHERE other.hash = files.hash) END FROM files `+condition, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []sizedFile{}
	for rows.Next() {
		var file foundFile
		var copies int
		if err := rows.Scan(&file.path, &file.size, &file.mtime, &copies); err != nil {
			return nil, err
		}
		files = append(files, sizedFile{fileRef{file.path, file.version()}, file.size, time.Unix(0, file.mtime), fileType(file.path), copies})
	}
	return files, rows.Err()
}

// largestFiles looks through the files by size until enough of them match.
func (s *store) largestFiles(query groupQuery) ([]sizedFile, error) {
	condition, arguments := "", []any{}
	if query.Folder != "" {
		condition, arguments = " AND "+belowFolder, append(arguments, query.Folder, query.Folder)
	}
	if query.Text != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query.Text)
		condition, arguments = condition+` AND files.path LIKE ? ESCAPE '\'`, append(arguments, "%"+escaped+"%")
	}
	if query.Type != "" {
		known := []string{}
		for extension, kind := range fileTypes {
			if kind == query.Type || query.Type == "other" {
				known = append(known, "files.path LIKE '%"+extension+"'")
			}
		}
		slices.Sort(known)
		not := ""
		if query.Type == "other" {
			not = "NOT "
		}
		if len(known) == 0 {
			return []sizedFile{}, nil
		}
		condition += " AND " + not + "(" + strings.Join(known, " OR ") + ")"
	}
	return s.sizedFiles("WHERE true"+condition+" ORDER BY size DESC, path LIMIT ? OFFSET ?", append(arguments, query.Limit, query.Offset)...)
}

func (a *app) showSpace(r *http.Request) (any, error) {
	folder := r.URL.Query().Get("folder")
	if folder == "" {
		return a.store.space(folder)
	}
	folder = filepath.Clean(folder)
	result, err := a.store.space(folder)
	if err != nil {
		return result, err
	}
	// A scan or a cleanup changes the index itself, and the folder is brought up to date the next time.
	// A shared folder that is gone may only be on a volume that isn't there at the moment.
	if folder == result.Share || a.scanner.current().IsRunning || a.cleaner.isBusy() {
		return result, nil
	}
	isGone, hasChanged, err := a.store.refreshFolder(folder)
	if err != nil || !hasChanged {
		return result, err
	}
	a.filesChanged()
	result, err = a.store.space(folder)
	result.IsGone = isGone
	return result, err
}

func (a *app) listLargest(r *http.Request) (any, error) { return a.store.largestFiles(a.groupQuery(r)) }

// cleanFolder removes all files of a folder, as long as it still holds what the user saw.
// The folders themselves stay, because they carry permissions that could not be restored.
func (c *cleaner) cleanFolder(ctx context.Context, request folderSize, result *cleanupResult) {
	folder := filepath.Clean(request.Path)
	_, err := c.shareOf(folder)
	if err != nil {
		result.fail(folder, userError{message: "A whole shared folder can't be removed."})
		return
	}
	found, err := c.store.sizeOf(folder)
	if err == nil && (found.Size != request.Size || found.Files != request.Files) {
		err = userError{message: "The folder has changed. Look at it again."}
	}
	var files []indexedFile
	if err == nil {
		files, err = c.store.queryIndexed("SELECT path, size, mtime, hash FROM files WHERE "+belowFolder+" ORDER BY path", folder, folder)
	}
	if err != nil {
		result.fail(folder, err)
		return
	}
	for _, file := range files {
		if err := c.moveToQuarantine(ctx, file, result.Batch, ""); err != nil {
			result.fail(file.path, err)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		result.Done++
	}
}
