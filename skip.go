package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// skipped are the folders that scans leave out: some by their path, others by their name wherever they are,
// such as the libraries of software projects.
type skipped struct {
	Paths []string `json:"paths"`
	Names []string `json:"names"`
	// AreProjectsShown lists duplicates that are only inside software projects too.
	AreProjectsShown bool `json:"areProjectsShown"`
	Projects         int  `json:"projects"` // found by the last scan, only for showing
}

func (s *store) skipped() (skipped, error) {
	settings := skipped{Paths: []string{}, Names: []string{}}
	return settings, s.setting("skipped", &settings)
}

func (k skipped) matches(path string) bool {
	return slices.Contains(k.Names, filepath.Base(path)) || slices.Contains(k.Paths, path)
}

// check cleans up what was entered and refuses what can't be a folder below a shared folder.
func (k skipped) check(volumes string) (skipped, error) {
	shares, err := listShares(volumes)
	if err != nil {
		return k, err
	}
	result := skipped{Paths: []string{}, Names: []string{}, AreProjectsShown: k.AreProjectsShown}
	for _, name := range k.Names {
		name = strings.TrimSpace(name)
		switch {
		case name == "":
			continue
		case name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || len(name) > 255:
			return k, badRequest(fmt.Sprintf("%q is no folder name. Enter names without a slash, such as node_modules.", name))
		}
		if !slices.Contains(result.Names, name) {
			result.Names = append(result.Names, name)
		}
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
	slices.Sort(result.Names)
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
		for _, name := range settings.Names {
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

func (a *app) showSkipped(*http.Request) (any, error) { return a.store.skippedWithProjects() }

func (s *store) skippedWithProjects() (skipped, error) {
	settings, err := s.skipped()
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
