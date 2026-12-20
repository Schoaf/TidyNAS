package main

import (
	"cmp"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	copyName = regexp.MustCompile(`(?i)(\(\d+\)|\bcopy\b|\bkopie\b)[^/]*$`)
	// Folders where files land before somebody sorts them, or where old copies pile up.
	// Words like "old" only count alone, because "Old Town" is a good name for photos.
	unsortedFolder = regexp.MustCompile(`(?i)^(.*\b(unsorted|unsortiert\w*|inbox|imports?|uploads?|downloads?|incoming|dcim|camera roll|` +
		`mobilebackup|\w*backups?|sicherung(en)?|duplicates?|duplikate)\b.*|` +
		`camera|eingang|old|alt|neu|new|temp|tmp|copy|copies|kopien?|misc|diverses|new folder|neuer ordner|1\d\d(apple|canon|nikon|_?pana|media|olymp|msdcf))$`)
	// Folders that only say what kind of files they hold.
	generalFolder = regexp.MustCompile(`(?i)^(homes?|photos?|fotos?|photolibrary|bilder|pictures|images|videos?|filme|movies|music|musik|documents|dokumente|data|daten|shared?|public|volume\d+)$`)
)

// folderRank says how much speaks for keeping the files of a folder. Better ones compare as smaller.
type folderRank struct {
	isUnsorted  bool
	descriptive int // folders with a name that somebody chose
	letters     int // in these names
	depth       int
}

func rankFolders(folders []string) folderRank {
	rank := folderRank{depth: len(folders)}
	for _, folder := range folders {
		letters := 0
		for _, character := range folder {
			if unicode.IsLetter(character) {
				letters++
			}
		}
		switch {
		case unsortedFolder.MatchString(folder):
			rank.isUnsorted = true
		case letters >= 3 && !generalFolder.MatchString(folder): // "2024" or "05" says little
			rank.descriptive++
			rank.letters += letters
		}
	}
	return rank
}

// rankPaths ranks folders by the parts in which they differ.
func rankPaths(paths []string) map[string]folderRank {
	folders := make([][]string, len(paths))
	for index, path := range paths {
		folders[index] = strings.Split(path, "/")
	}
	common := 0
	for common < len(folders[0]) && !slices.ContainsFunc(folders, func(other []string) bool {
		return common >= len(other) || other[common] != folders[0][common]
	}) {
		common++
	}
	ranks := map[string]folderRank{}
	for index, path := range paths {
		ranks[path] = rankFolders(folders[index][common:])
	}
	return ranks
}

func (r folderRank) compare(other folderRank) int {
	return cmp.Or(compareBool(r.isUnsorted, other.isUnsorted), cmp.Compare(other.descriptive, r.descriptive),
		cmp.Compare(other.letters, r.letters), cmp.Compare(other.depth, r.depth))
}

// reason tells why this folder is better than another one, or "" when it isn't.
func (r folderRank) reason(other folderRank) string {
	switch {
	case r == other:
		return ""
	case r.isUnsorted != other.isUnsorted:
		return "already sorted into a folder"
	}
	return "most specific folder"
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// sortByKeep puts the file to keep first and tells why. A file that was sorted into a folder of its
// own beats one that still lies in a general or temporary place.
func sortByKeep(files []groupFile) string {
	paths := make([]string, len(files))
	for index, file := range files {
		paths[index] = filepath.Dir(file.Path)
	}
	ranks := rankPaths(paths)
	rank := func(file groupFile) folderRank { return ranks[filepath.Dir(file.Path)] }
	isCopy := func(file groupFile) bool { return copyName.MatchString(filepath.Base(file.Path)) }

	slices.SortFunc(files, func(a, b groupFile) int {
		return cmp.Or(rank(a).compare(rank(b)), compareBool(isCopy(a), isCopy(b)), a.Modified.Compare(b.Modified), cmp.Compare(a.Path, b.Path))
	})
	first, second := files[0], files[1]
	if reason := rank(first).reason(rank(second)); reason != "" {
		return reason
	}
	switch {
	case isCopy(first) != isCopy(second):
		return "not named like a copy"
	case !first.Modified.Equal(second.Modified):
		return "oldest file"
	}
	return "first by name"
}
