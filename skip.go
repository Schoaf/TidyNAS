package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// skipped are the folders that scans leave out: some by their path, others by their name wherever they are,
// such as the libraries of software projects.
type skipped struct {
	Paths []string `json:"paths"`
	Names []string `json:"names"`
	Files []string `json:"files"` // file names, wherever they are
	// AreProjectsShown lists duplicates that are only inside software projects too.
	AreProjectsShown bool `json:"areProjectsShown"`
	Projects         int  `json:"projects"` // found by the last scan, only for showing
	// Libraries are the usual names of library folders, which can be added with one click. Only for showing.
	Libraries []string `json:"libraries,omitempty"`
}

func (s *store) skipped() (skipped, error) {
	settings := skipped{Paths: []string{}, Names: []string{}, Files: []string{}}
	err := s.setting("skipped", &settings)
	if settings.Files == nil { // saved before there were file names
		settings.Files = []string{}
	}
	return settings, err
}

// isPattern tells whether a name has wildcards: * for any characters, ? for one.
func isPattern(name string) bool { return strings.ContainsAny(name, "*?") }

// matchesName tells whether a name is one of the names or fits one of the patterns.
func matchesName(names []string, name string) bool {
	return slices.ContainsFunc(names, func(candidate string) bool {
		if !isPattern(candidate) {
			return candidate == name
		}
		// Only * and ? are wildcards. Brackets and backslashes are part of the name.
		pattern := strings.NewReplacer(`\`, `\\`, "[", `\[`).Replace(candidate)
		isMatch, _ := path.Match(pattern, name)
		return isMatch
	})
}

func (k skipped) matchesFile(path string) bool {
	return matchesName(k.Files, filepath.Base(path))
}

func (k skipped) matches(path string) bool {
	return matchesName(k.Names, filepath.Base(path)) || slices.Contains(k.Paths, path)
}

// isBelowName tells whether a file or folder is inside a folder with one of the names.
func (k skipped) isBelowName(path string) bool {
	parts := strings.Split(filepath.Dir(path), "/")
	return slices.ContainsFunc(parts, func(part string) bool { return part != "" && matchesName(k.Names, part) })
}

// check cleans up what was entered and refuses what can't be a folder below a shared folder.
func (k skipped) check(volumes string) (skipped, error) {
	shares, err := listShares(volumes)
	if err != nil {
		return k, err
	}
	result := skipped{Paths: []string{}, Names: []string{}, Files: []string{}, AreProjectsShown: k.AreProjectsShown}
	names := func(input []string, what, example string) ([]string, error) {
		found := []string{}
		for _, name := range input {
			name = strings.TrimSpace(name)
			switch {
			case name == "":
				continue
			case name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || len(name) > 255:
				return nil, badRequest(fmt.Sprintf("%q is no %s name. Enter names without a slash, such as %s.", name, what, example))
			case strings.Trim(name, "*?.") == "":
				return nil, badRequest(fmt.Sprintf("%q would leave out every %s. Add some letters, such as *.tmp.", name, what))
			}
			if !slices.Contains(found, name) {
				found = append(found, name)
			}
		}
		slices.Sort(found)
		return found, nil
	}
	if result.Names, err = names(k.Names, "folder", "node_modules"); err != nil {
		return k, err
	}
	if result.Files, err = names(k.Files, "file", ".DS_Store"); err != nil {
		return k, err
	}
	for _, path := range k.Paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		if info, err := os.Stat(path); !filepath.IsAbs(path) || err != nil || !info.IsDir() {
			return k, badRequest(fmt.Sprintf("There is no folder %s. Enter the full path, such as /volume1/home/Projects.", path))
		}
		isBelowShare := slices.ContainsFunc(shares, func(share share) bool { return isInside(path, share.Path) && path != share.Path })
		if !isBelowShare {
			return k, badRequest(fmt.Sprintf("%s is no folder inside a shared folder. To leave out a whole shared folder, uncheck it above.", path))
		}
		if !slices.Contains(result.Paths, path) {
			result.Paths = append(result.Paths, path)
		}
	}
	// A folder inside another one that is left out adds nothing.
	result.Paths = slices.DeleteFunc(result.Paths, func(path string) bool {
		return slices.ContainsFunc(result.Paths, func(other string) bool { return other != path && isInside(path, other) })
	})
	slices.Sort(result.Paths)
	return result, nil
}

// forgetSkipped takes the files of left out folders out of the index, so that they leave the lists right away.
func (s *store) forgetSkipped(settings skipped) error {
	return s.transaction(func(tx *sql.Tx) error {
		for _, path := range settings.Paths {
			if _, err := tx.Exec("DELETE FROM files WHERE "+belowFolder, path, path); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM folders WHERE path = ? OR (path >= ? || '/' AND path < ? || '0')", path, path, path); err != nil {
				return err
			}
		}
		if err := forgetPatterns(tx, settings); err != nil {
			return err
		}
		for _, name := range settings.Files {
			if isPattern(name) {
				continue
			}
			ending := "/" + name
			if _, err := tx.Exec("DELETE FROM files WHERE substr(path, -?) = ?", utf8.RuneCountInString(ending), ending); err != nil {
				return err
			}
		}
		for _, name := range settings.Names {
			if isPattern(name) {
				continue
			}
			part := "/" + name + "/"
			if _, err := tx.Exec("DELETE FROM files WHERE instr(path, ?) > 0", part); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM folders WHERE instr(path || '/', ?) > 0", part); err != nil {
				return err
			}
		}
		return nil
	})
}

// forgetPatterns takes out what fits a name with wildcards. SQL can't match a single part of a path, so each one is looked at.
func forgetPatterns(tx *sql.Tx, settings skipped) error {
	patterns := skipped{
		Names: slices.DeleteFunc(slices.Clone(settings.Names), func(name string) bool { return !isPattern(name) }),
		Files: slices.DeleteFunc(slices.Clone(settings.Files), func(name string) bool { return !isPattern(name) }),
	}
	if len(patterns.Names)+len(patterns.Files) == 0 {
		return nil
	}
	forget := func(table string, isForgotten func(string) bool) error {
		rows, err := tx.Query("SELECT path FROM " + table)
		if err != nil {
			return err
		}
		gone := []string{}
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				rows.Close()
				return err
			}
			if isForgotten(path) {
				gone = append(gone, path)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, path := range gone {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE path = ?", path); err != nil {
				return err
			}
		}
		return nil
	}
	if err := forget("files", func(path string) bool { return patterns.matchesFile(path) || patterns.isBelowName(path) }); err != nil {
		return err
	}
	return forget("folders", func(path string) bool { return patterns.matches(path) || patterns.isBelowName(path) })
}

func (a *app) showSkipped(*http.Request) (any, error) { return a.store.skippedWithProjects() }

func (s *store) skippedWithProjects() (skipped, error) {
	settings, err := s.skipped()
	settings.Libraries = libraryFolders
	if err == nil {
		err = s.QueryRow("SELECT count(*) FROM folders WHERE project = 1").Scan(&settings.Projects)
	}
	return settings, err
}

func (a *app) saveSkipped(r *http.Request) (any, error) {
	var input skipped
	if err := readJSON(r, &input); err != nil {
		return nil, err
	}
	settings, err := input.check(a.volumes)
	if err != nil {
		return nil, err
	}
	a.starting.Lock()
	defer a.starting.Unlock()
	// Step 1 would put the files back in.
	if state := a.scanner.current(); state.IsRunning && state.Phase == "files" {
		return nil, badRequest("Wait until step 1 of the scan has finished, or pause the scan.")
	}
	if err := a.store.setSetting("skipped", settings); err != nil {
		return nil, err
	}
	if err := a.store.forgetSkipped(settings); err != nil {
		return nil, err
	}
	a.filesChanged()
	return a.store.skippedWithProjects()
}
