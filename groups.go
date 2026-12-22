package main

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type groupFile struct {
	fileRef
	Modified time.Time `json:"modified"`
	IsNew    bool      `json:"isNew"` // came up after the group was marked as kept
}

// group is a set of files with the same content. The first file is the suggested one to keep.
type group struct {
	Hash        string      `json:"hash"`
	Size        int64       `json:"size"`
	Type        string      `json:"type"`
	Reclaimable int64       `json:"reclaimable"`
	KeepReason  string      `json:"keepReason"`
	Files       []groupFile `json:"files"`
	IsKept      bool        `json:"-"`
}

// groupIndex keeps the groups in memory until something changes.
type groupIndex struct {
	store *store

	mutex  sync.Mutex
	found  []group // as read from the index, before the decisions; nil when outdated
	groups []group // with the decisions; nil when outdated
}

func (g *groupIndex) invalidate() {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.found, g.groups = nil, nil
}

// decisionsChanged only applies the decisions again, which is much faster than reading the index.
func (g *groupIndex) decisionsChanged() {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.groups = nil
}

// all returns the groups, largest reclaimable space first. Callers must not change them.
func (g *groupIndex) all() ([]group, error) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	if g.groups != nil {
		return g.groups, nil
	}
	if g.found == nil {
		found, err := g.read()
		if err != nil {
			return nil, err
		}
		g.found = found
	}
	kept, err := g.store.keptGroups()
	if err != nil {
		return nil, err
	}
	rules, err := g.store.folderRules()
	if err != nil {
		return nil, err
	}
	inProjects, err := g.store.projects()
	if err != nil {
		return nil, err
	}
	groups := slices.DeleteFunc(slices.Clone(g.found), func(candidate group) bool {
		paths := make([]string, len(candidate.Files))
		for index, file := range candidate.Files {
			paths[index] = file.Path
		}
		return inProjects.containsAll(paths)
	})
	applyDecisions(groups, kept, rules)
	g.groups = groups
	return groups, nil
}

// read finds the groups in the index, largest reclaimable space first.
func (g *groupIndex) read() ([]group, error) {
	rows, err := g.store.Query(`SELECT path, size, mtime, hash FROM files WHERE hash <> '' AND (size, hash) IN
		(SELECT size, hash FROM files WHERE hash <> '' GROUP BY size, hash HAVING count(*) > 1) ORDER BY size, hash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []group{}
	for rows.Next() {
		var file groupFile
		var size, mtime int64
		var hash string
		if err := rows.Scan(&file.Path, &size, &mtime, &hash); err != nil {
			return nil, err
		}
		file.Modified = time.Unix(0, mtime)
		file.Version = foundFile{size: size, mtime: mtime}.version()
		if len(groups) == 0 || groups[len(groups)-1].Hash != hash {
			groups = append(groups, group{Hash: hash, Size: size})
		}
		last := &groups[len(groups)-1]
		last.Files = append(last.Files, file)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index := range groups {
		current := &groups[index]
		current.KeepReason = sortByKeep(current.Files)
		current.Type = fileType(current.Files[0].Path)
		current.Reclaimable = current.Size * int64(len(current.Files)-1)
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(cmp.Compare(b.Reclaimable, a.Reclaimable), cmp.Compare(a.Hash, b.Hash))
	})
	return groups, nil
}

// open returns which of the groups still wait for a decision.
func (g *groupIndex) open(hashes []string, pending map[string]bool) ([]string, error) {
	groups, err := g.all()
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, hash := range hashes {
		wanted[hash] = true
	}
	result := []string{}
	for _, candidate := range groups {
		if wanted[candidate.Hash] && !candidate.IsKept && !pending[candidate.Hash] {
			result = append(result, candidate.Hash)
		}
	}
	return result, nil
}

var fileTypes = map[string]string{}

func init() {
	for kind, extensions := range map[string]string{
		"photo":    "jpg jpeg png gif webp bmp tif tiff heic heif avif dng cr2 cr3 nef arw orf rw2 raf pef srw psd",
		"video":    "mp4 m4v mov mkv avi wmv mpg mpeg ts m2ts mts webm flv 3gp vob iso",
		"music":    "mp3 flac m4a aac ogg opus wav wma aiff aif ape alac dsf",
		"document": "pdf doc docx odt rtf txt md xls xlsx ods csv ppt pptx odp epub mobi pages numbers key",
	} {
		for extension := range strings.FieldsSeq(extensions) {
			fileTypes["."+extension] = kind
		}
	}
}

func fileType(path string) string {
	extension := strings.ToLower(filepath.Ext(path))
	if extension == ".ts" && !isTransportStream(path) {
		return "other" // TypeScript
	}
	return cmp.Or(fileTypes[extension], "other")
}

// tsKinds remembers what each .ts file is, so that it is read only once.
var tsKinds sync.Map

// isTransportStream tells a video recording from a TypeScript file, which has the same extension.
// A transport stream is made of packets of 188 bytes, each starting with 0x47. TypeScript is text.
func isTransportStream(path string) bool {
	if strings.HasSuffix(strings.ToLower(path), ".d.ts") {
		return false
	}
	if known, isKnown := tsKinds.Load(path); isKnown {
		return known.(bool)
	}
	file, err := os.Open(path)
	if err != nil {
		return true // as before, by the extension
	}
	defer file.Close()
	start := make([]byte, 189)
	count, _ := io.ReadFull(file, start)
	isStream := count > 0 && start[0] == 0x47 && (count < len(start) || start[188] == 0x47)
	tsKinds.Store(path, isStream)
	return isStream
}

type groupQuery struct {
	Type, Folder, Text string
	Offset, Limit      int
	Pending            map[string]bool // hashes that are being cleaned up
}

type groupPage struct {
	Groups      []group `json:"groups"`
	Total       int     `json:"total"`
	Reclaimable int64   `json:"reclaimable"`
}

// matching returns the groups for a query, largest reclaimable space first.
func (g *groupIndex) matching(query groupQuery) ([]group, error) {
	groups, err := g.all()
	if err != nil {
		return nil, err
	}
	text := strings.ToLower(query.Text)
	result := []group{}
	for _, candidate := range groups {
		if candidate.IsKept || query.Pending[candidate.Hash] {
			continue
		}
		if query.Type != "" && candidate.Type != query.Type {
			continue
		}
		if slices.ContainsFunc(candidate.Files, func(file groupFile) bool {
			return (query.Folder == "" || isInside(file.Path, query.Folder)) &&
				(text == "" || strings.Contains(strings.ToLower(file.Path), text))
		}) {
			result = append(result, candidate)
		}
	}
	return result, nil
}

func (g *groupIndex) find(query groupQuery) (groupPage, error) {
	groups, err := g.matching(query)
	if err != nil {
		return groupPage{}, err
	}
	page := groupPage{Total: len(groups)}
	for _, found := range groups {
		page.Reclaimable += found.Reclaimable
	}
	start := min(query.Offset, len(groups))
	page.Groups = groups[start:min(start+query.Limit, len(groups))]
	return page, nil
}
