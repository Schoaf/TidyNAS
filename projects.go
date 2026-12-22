package main

import (
	"path/filepath"
	"slices"
	"strings"
)

// Software projects often have the same libraries and files. Their duplicates are no clutter,
// so a folder with one of these files or folders counts as a project, and what is only in projects is not listed.
var (
	projectFiles = []string{
		"package.json", "go.mod", "pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "Cargo.toml",
		"pyproject.toml", "setup.py", "requirements.txt", "composer.json", "Gemfile", "CMakeLists.txt", "pubspec.yaml",
		"Package.swift", "Podfile", "mix.exs", "deno.json", "angular.json", "tsconfig.json",
	}
	projectFileEndings   = []string{".sln", ".csproj", ".vcxproj"}
	projectFolders       = []string{".git", ".svn", ".hg"}
	projectFolderEndings = []string{".xcodeproj", ".xcworkspace"}
)

// isProjectMark tells whether a file or folder shows that the folder it is in is a software project.
func isProjectMark(name string, isFolder bool) bool {
	names, endings := projectFiles, projectFileEndings
	if isFolder {
		names, endings = projectFolders, projectFolderEndings
	}
	return slices.Contains(names, name) || slices.ContainsFunc(endings, func(ending string) bool { return strings.HasSuffix(name, ending) })
}

// libraryFolders are the usual names of folders with libraries, tools and builds of software projects.
var libraryFolders = []string{
	"node_modules", "bower_components", "vendor", "Pods", "Carthage", ".venv", "venv", "__pycache__", ".tox",
	".gradle", ".idea", ".vscode", ".dart_tool", ".pub-cache", ".next", ".nuxt", "build", "dist", "target", "obj",
}

// projects are the folders of software projects, as of the last scan.
type projects map[string]bool

// projects returns the projects whose duplicates are not listed. It is empty when they are listed.
func (s *store) projects() (projects, error) {
	settings, err := s.skipped()
	if err != nil || settings.AreProjectsShown {
		return projects{}, err
	}
	rows, err := s.Query("SELECT path FROM folders WHERE project = 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := projects{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		result[path] = true
	}
	return result, rows.Err()
}

func (p projects) contains(path string) bool {
	for folder := filepath.Dir(path); ; {
		if p[folder] {
			return true
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return false
		}
		folder = parent
	}
}

// containsAll tells whether all files are inside projects, so that they are not listed.
func (p projects) containsAll(paths []string) bool {
	return len(p) > 0 && len(paths) > 0 && !slices.ContainsFunc(paths, func(path string) bool { return !p.contains(path) })
}
