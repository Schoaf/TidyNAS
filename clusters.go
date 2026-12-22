package main

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// More files than this that are missing elsewhere mean that a folder is something else, not a copy.
const maxOnlyHere = 300

// onlyHere is a file whose content is missing in at least one other folder of the cluster.
type onlyHere struct {
	fileRef
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Type     string    `json:"type"`
	Hash     string    `json:"hash"`
	In       []string  `json:"in"` // folders of the cluster that have this content
}

type clusterFolder struct {
	Path          string     `json:"path"`
	FileCount     int        `json:"fileCount"`
	OnlyHereCount int        `json:"onlyHereCount"`
	OnlyHere      []onlyHere `json:"onlyHere"` // empty when there are too many
	// Contents counts the files in it and in the folders below it, without leftovers. The folder can go only when all of them go.
	Contents int `json:"contents"`
}

// cluster holds all groups whose copies are in the same folders. The first folder is the suggested one to keep.
type cluster struct {
	Folders     []clusterFolder `json:"folders"`
	Groups      []group         `json:"groups"`
	KeepReason  string          `json:"keepReason"`
	Reclaimable int64           `json:"reclaimable"`
}

type clusterPage struct {
	Clusters    []cluster `json:"clusters"`
	Total       int       `json:"total"`
	Groups      int       `json:"groups"`
	Reclaimable int64     `json:"reclaimable"`
}

func (g *groupIndex) clusters(query groupQuery) (clusterPage, error) {
	page := clusterPage{Clusters: []cluster{}}
	groups, err := g.matching(query)
	if err != nil {
		return page, err
	}
	positions := map[string]int{}
	all := []cluster{}
	for _, current := range groups {
		folders := []string{}
		for _, file := range current.Files {
			if folder := filepath.Dir(file.Path); !slices.Contains(folders, folder) {
				folders = append(folders, folder)
			}
		}
		slices.Sort(folders)
		key := strings.Join(folders, "\x00")
		position, isKnown := positions[key]
		if !isKnown {
			position = len(all)
			positions[key] = position
			found := cluster{}
			for _, folder := range folders {
				found.Folders = append(found.Folders, clusterFolder{Path: folder, OnlyHere: []onlyHere{}})
			}
			all = append(all, found)
		}
		all[position].Groups = append(all[position].Groups, current)
		all[position].Reclaimable += current.Reclaimable
		page.Reclaimable += current.Reclaimable
	}
	slices.SortStableFunc(all, func(a, b cluster) int { return cmp.Compare(b.Reclaimable, a.Reclaimable) })
	page.Total, page.Groups = len(all), len(groups)

	start := min(query.Offset, len(all))
	for _, found := range all[start:min(start+query.Limit, len(all))] {
		if len(found.Groups) > 1 { // a single group is shown file by file
			if err := g.store.describeFolders(&found); err != nil {
				return page, err
			}
		}
		page.Clusters = append(page.Clusters, found)
	}
	return page, nil
}

func isSystemFile(name string) bool {
	return strings.HasPrefix(name, ".") || strings.EqualFold(name, "Thumbs.db") || strings.EqualFold(name, "desktop.ini")
}

// describeFolders counts the files of each folder, finds those that the others miss, and suggests a folder to keep.
func (s *store) describeFolders(found *cluster) error {
	files := make([][]indexedFile, len(found.Folders))
	folders := map[string][]string{} // where each content is
	for index := range found.Folders {
		folder := &found.Folders[index]
		var err error
		if files[index], err = s.filesInFolder(folder.Path); err != nil {
			return err
		}
		folder.FileCount = len(files[index])
		if folder.Contents, err = s.contentCount(folder.Path); err != nil {
			return err
		}
		for _, file := range files[index] {
			if file.hash != "" && !slices.Contains(folders[file.hash], folder.Path) {
				folders[file.hash] = append(folders[file.hash], folder.Path)
			}
		}
	}
	for index := range found.Folders {
		folder := &found.Folders[index]
		for _, file := range files[index] {
			// Without a hash, the scan has found no other file like it.
			in := folders[file.hash]
			if file.hash == "" {
				in = []string{folder.Path}
			}
			if len(in) == len(found.Folders) {
				continue
			}
			folder.OnlyHereCount++
			if folder.OnlyHereCount <= maxOnlyHere {
				folder.OnlyHere = append(folder.OnlyHere, onlyHere{
					fileRef{file.path, file.version()}, file.size, time.Unix(0, file.mtime), fileType(file.path), file.hash, in,
				})
			}
		}
		if folder.OnlyHereCount > maxOnlyHere {
			folder.OnlyHere = []onlyHere{}
		}
	}
	found.KeepReason = sortFoldersByKeep(found.Folders)
	return nil
}

func sortFoldersByKeep(folders []clusterFolder) string {
	if len(folders) < 2 {
		return ""
	}
	paths := make([]string, len(folders))
	for index, folder := range folders {
		paths[index] = folder.Path
	}
	ranks := rankPaths(paths)
	slices.SortStableFunc(folders, func(a, b clusterFolder) int {
		return cmp.Or(ranks[a.Path].compare(ranks[b.Path]), cmp.Compare(b.FileCount, a.FileCount), cmp.Compare(a.Path, b.Path))
	})
	if reason := ranks[folders[0].Path].reason(ranks[folders[1].Path]); reason != "" {
		return reason
	}
	if folders[0].FileCount != folders[1].FileCount {
		return "has more files"
	}
	return "first by name"
}
