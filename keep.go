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

// keepRank says how much speaks for keeping a file. Better ones compare as smaller.
type keepRank struct {
	isUnsorted  bool
	descriptive int // folders with a name that somebody chose
	letters     int // in these names
	depth       int
	isCopy      bool
}

// rankFolders looks only at the folders in which the copies differ.
func rankFolders(file groupFile, folders []string) keepRank {
	rank := keepRank{depth: len(folders), isCopy: copyName.MatchString(filepath.Base(file.Path))}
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
	folders := make([][]string, len(files))
	for index, file := range files {
		folders[index] = strings.Split(filepath.Dir(file.Path), "/")
	}
	common := 0
	for common < len(folders[0]) && !slices.ContainsFunc(folders, func(other []string) bool {
		return common >= len(other) || other[common] != folders[0][common]
	}) {
		common++
	}
	ranks := map[string]keepRank{}
	for index, file := range files {
		ranks[file.Path] = rankFolders(file, folders[index][common:])
	}

	slices.SortFunc(files, func(a, b groupFile) int {
		first, second := ranks[a.Path], ranks[b.Path]
		return cmp.Or(compareBool(first.isUnsorted, second.isUnsorted), cmp.Compare(second.descriptive, first.descriptive),
			cmp.Compare(second.letters, first.letters), cmp.Compare(second.depth, first.depth), compareBool(first.isCopy, second.isCopy),
			a.Modified.Compare(b.Modified), cmp.Compare(a.Path, b.Path))
	})
	first, second := ranks[files[0].Path], ranks[files[1].Path]
	switch {
	case first.isUnsorted != second.isUnsorted:
		return "already sorted into a folder"
	case first.descriptive != second.descriptive, first.letters != second.letters, first.depth != second.depth:
		return "most specific folder"
	case first.isCopy != second.isCopy:
		return "not named like a copy"
	case !files[0].Modified.Equal(files[1].Modified):
		return "oldest file"
	}
	return "first by name"
}
