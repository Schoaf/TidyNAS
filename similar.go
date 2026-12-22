package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The kinds of similar files. Except for a series, they are also the types of files.
const (
	kindPhoto  = "photo"  // the same picture in another size, quality or format
	kindSeries = "series" // photos taken right after each other
)

// analyzedFile is a file with what was read from its content.
type analyzedFile struct {
	indexedFile
	details
	maker  string
	prints []byte
}

func (f analyzedFile) picture() picturePrint { return f.prints }

// analyzed returns all files of a type that have details.
func (s *store) analyzed(kind string) ([]analyzedFile, error) {
	rows, err := s.Query(`SELECT files.path, files.size, files.mtime, files.hash, data, maker, prints FROM files
		JOIN details ON details.path = files.path AND details.version = files.size || '-' || files.mtime ORDER BY files.path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []analyzedFile{}
	for rows.Next() {
		var file analyzedFile
		var data, prints sql.RawBytes
		if err := rows.Scan(&file.path, &file.size, &file.mtime, &file.hash, &data, &file.maker, &prints); err != nil {
			return nil, err
		}
		if fileType(file.path) != kind {
			continue
		}
		if err := json.Unmarshal(data, &file.details); err != nil {
			return nil, err
		}
		file.prints = slices.Clone([]byte(prints))
		files = append(files, file)
	}
	return files, rows.Err()
}

func (s *store) saveSimilar(kind string, groups [][]analyzedFile) error {
	defer s.forgetSimilarGroups()
	return s.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM similar WHERE kind = ?", kind); err != nil {
			return err
		}
		for number, group := range groups {
			for _, file := range group {
				if _, err := tx.Exec("INSERT INTO similar (kind, number, path) VALUES (?, ?, ?)", kind, number, file.path); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

const (
	minContrast      = 3
	maxKeyDistance   = 24
	minLikeness      = 0.975
	maxColorDistance = 12

	maxSeriesPause    = 5 * time.Second
	minSeriesLikeness = 0.8
)

func groupPhotos(ctx context.Context, s *store) error {
	photos, err := s.analyzed(kindPhoto)
	if err != nil {
		return err
	}
	if err := findClutter(ctx, s, photos); err != nil {
		return err
	}
	photos = slices.DeleteFunc(photos, func(file analyzedFile) bool {
		return len(file.prints) != printBytes || file.picture().contrast() < minContrast
	})
	same, rest, err := samePictures(ctx, photos)
	if err != nil {
		return err
	}
	if err := s.saveSimilar(kindPhoto, same); err != nil {
		return err
	}
	return s.saveSimilar(kindSeries, photoSeries(rest))
}

// samePictures puts each photo into the group of the best photo that shows the same. All members
// resemble that one, so a chain of small differences can't join pictures that are not alike.
// It also returns the best photo of each group and the photos without a group.
func samePictures(ctx context.Context, photos []analyzedFile) (groups [][]analyzedFile, rest []analyzedFile, err error) {
	slices.SortStableFunc(photos, criteria[kindPhoto].compare)
	keys := make([]key, len(photos))
	for index, photo := range photos {
		keys[index] = photo.picture().key()
	}
	index := newKeyIndex(keys)
	isGrouped := make([]bool, len(photos))
	checkedFor := make([]int32, len(photos)) // the last photo that each one was compared with
	for position, best := range photos {
		if isGrouped[position] {
			continue
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		isGrouped[position] = true
		group := []analyzedFile{best}
		index.near(keys[position], func(other int32) {
			if isGrouped[other] || checkedFor[other] == int32(position+1) {
				return
			}
			checkedFor[other] = int32(position + 1)
			if keys[position].distance(keys[other]) <= maxKeyDistance && isSamePicture(best, photos[other]) {
				isGrouped[other] = true
				group = append(group, photos[other])
			}
		})
		rest = append(rest, best)
		if len(group) > 1 {
			groups = append(groups, group)
		}
	}
	return groups, rest, nil
}

func isSamePicture(a, b analyzedFile) bool {
	return a.picture().likeness(b.picture()) >= minLikeness && a.picture().colorDifference(b.picture()) <= maxColorDistance && !isRawPair(a, b) &&
		!isOtherMoment(a, b)
}

// isRawPair tells whether a camera saved one photo in two formats, which is there on purpose.
func isRawPair(a, b analyzedFile) bool {
	stem := func(file analyzedFile) string { return strings.TrimSuffix(file.path, filepath.Ext(file.path)) }
	return isRaw(a.path) != isRaw(b.path) && strings.EqualFold(stem(a), stem(b))
}

// isOtherMoment tells whether two photos were taken one after the other, so they are a series at most.
func isOtherMoment(a, b analyzedFile) bool {
	if a.Taken.IsZero() || b.Taken.IsZero() {
		return false
	}
	if a.Taken.Nanosecond() == 0 || b.Taken.Nanosecond() == 0 { // not every program keeps the fraction
		return !a.Taken.Truncate(time.Second).Equal(b.Taken.Truncate(time.Second))
	}
	return !a.Taken.Equal(b.Taken)
}

// photoSeries finds photos that the same camera took right after each other and that look alike.
func photoSeries(photos []analyzedFile) [][]analyzedFile {
	photos = slices.DeleteFunc(slices.Clone(photos), func(file analyzedFile) bool { return file.Taken.IsZero() })
	slices.SortStableFunc(photos, func(a, b analyzedFile) int {
		return cmp.Or(cmp.Compare(a.Camera, b.Camera), a.Taken.Compare(b.Taken), cmp.Compare(a.path, b.path))
	})
	groups := [][]analyzedFile{}
	for start := 0; start < len(photos); {
		end := start + 1
		for end < len(photos) && photos[end].Camera == photos[start].Camera &&
			photos[end].Taken.Sub(photos[end-1].Taken) <= maxSeriesPause &&
			photos[end].picture().likeness(photos[end-1].picture()) >= minSeriesLikeness && !isRawPair(photos[end], photos[end-1]) {
			end++
		}
		if end-start > 1 {
			groups = append(groups, photos[start:end])
		}
		start = end
	}
	return groups
}

// criterion is one thing that can make a file better than a similar one.
type criterion struct {
	reason string
	better func(a, b analyzedFile) int // negative when a is better
}

type ranking []criterion

func (r ranking) compare(a, b analyzedFile) int {
	for _, criterion := range r {
		if result := criterion.better(a, b); result != 0 {
			return result
		}
	}
	return 0
}

func more[T cmp.Ordered](value func(analyzedFile) T) func(a, b analyzedFile) int {
	return func(a, b analyzedFile) int { return cmp.Compare(value(b), value(a)) }
}

func yes(value func(analyzedFile) bool) func(a, b analyzedFile) int {
	return func(a, b analyzedFile) int { return compareBool(value(b), value(a)) }
}

var (
	mostPixels  = criterion{"highest resolution", more(func(file analyzedFile) int { return file.Width * file.Height })}
	mostDetails = criterion{"most metadata", more(func(file analyzedFile) int {
		count := 0
		for _, has := range []bool{!file.Taken.IsZero(), file.Camera != "", file.HasLocation} {
			if has {
				count++
			}
		}
		return count
	})}
	largestFile = criterion{"largest file", more(func(file analyzedFile) int64 { return file.size })}

	criteria = map[string]ranking{
		kindPhoto: {{"raw photo", yes(func(file analyzedFile) bool { return isRaw(file.path) })}, mostPixels, mostDetails, largestFile},
		kindVideo: {mostPixels, largestFile},
		kindMusic: {
			{"lossless", yes(func(file analyzedFile) bool { return file.IsLossless })},
			{"highest bitrate", more(func(file analyzedFile) float64 { return math.Round(float64(file.size) / max(1, file.Duration) / 1000) })},
			{"has an album", yes(func(file analyzedFile) bool { return file.Album != "" })},
			largestFile,
		},
		// Another version is usually the newer one, so that one is suggested.
		kindDocument: {
			{"newest", more(func(file analyzedFile) int64 { return file.mtime / int64(time.Minute) })}, // copies differ by moments
			{"most text", more(func(file analyzedFile) int { return file.Words })},
			largestFile,
		},
		kindSeries: {{"sharpest photo", more(func(file analyzedFile) float64 { return file.Sharpness })}, mostPixels, largestFile},
	}
)

type similarFile struct {
	fileRef
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Copies   int       `json:"copies"` // identical files elsewhere
	Details  details   `json:"details"`
	// How much of the text is the same as in the first file, in percent. Only for documents with text.
	SameText *int `json:"sameText,omitempty"`
}

// similarGroup is a set of files that resemble each other. The first file is the suggested one to keep.
type similarGroup struct {
	Kind        string        `json:"kind"`
	KeepReason  string        `json:"keepReason"`
	Reclaimable int64         `json:"reclaimable"`
	Files       []similarFile `json:"files"`
}

type similarPage struct {
	Groups      []similarGroup `json:"groups"`
	Total       int            `json:"total"`
	Reclaimable int64          `json:"reclaimable"`
}

// cachedSimilar is a group as it is shown, with the paths of all its files, also of hidden copies.
type cachedSimilar struct {
	group similarGroup
	paths []string
}

func (s *store) forgetSimilarGroups() {
	s.similarMutex.Lock()
	defer s.similarMutex.Unlock()
	s.similarCache = nil
}

// similarGroups builds the groups of a kind once until something changes, largest first. Callers must not change them.
func (s *store) similarGroups(kind string) ([]cachedSimilar, error) {
	s.similarMutex.Lock()
	defer s.similarMutex.Unlock()
	if cached, isKnown := s.similarCache[kind]; isKnown {
		return cached, nil
	}
	inProjects, err := s.projects()
	if err != nil {
		return nil, err
	}
	rows, err := s.Query(`SELECT number, files.path, files.size, files.mtime, files.hash, data, prints FROM similar
		JOIN files ON files.path = similar.path
		JOIN details ON details.path = files.path AND details.version = files.size || '-' || files.mtime
		WHERE kind = ? ORDER BY number, files.path`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []cachedSimilar{}
	finish := func(files []analyzedFile) {
		paths := make([]string, len(files))
		for index, file := range files {
			paths[index] = file.path
		}
		if inProjects.containsAll(paths) {
			return
		}
		if group := newSimilarGroup(kind, files); len(group.Files) > 1 {
			all = append(all, cachedSimilar{group, paths})
		}
	}
	files, current := []analyzedFile{}, -1
	for rows.Next() {
		var file analyzedFile
		var number int
		var data, prints sql.RawBytes
		if err := rows.Scan(&number, &file.path, &file.size, &file.mtime, &file.hash, &data, &prints); err != nil {
			return nil, err
		}
		file.prints = slices.Clone([]byte(prints))
		if err := json.Unmarshal(data, &file.details); err != nil {
			return nil, err
		}
		if number != current {
			finish(files)
			files, current = files[:0], number
		}
		files = append(files, file)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	finish(files)
	slices.SortStableFunc(all, func(a, b cachedSimilar) int { return cmp.Compare(b.group.Reclaimable, a.group.Reclaimable) })
	if s.similarCache == nil {
		s.similarCache = map[string][]cachedSimilar{}
	}
	s.similarCache[kind] = all
	return all, nil
}

// similar returns the groups of a kind that still exist and were not decided yet, largest first.
func (s *store) similar(kind string, query groupQuery, pending map[string]bool) (similarPage, error) {
	page := similarPage{Groups: []similarGroup{}}
	kept, err := s.keptSimilar()
	if err != nil {
		return page, err
	}
	keptSets := map[string][]int{} // the decisions that contain a version
	for index, decision := range kept {
		for _, version := range decision.versions {
			keptSets[version] = append(keptSets[version], index)
		}
	}
	cached, err := s.similarGroups(kind)
	if err != nil {
		return page, err
	}
	text := strings.ToLower(query.Text)
	all := []similarGroup{}
	for _, candidate := range cached {
		if !slices.ContainsFunc(candidate.paths, func(path string) bool {
			return (query.Folder == "" || isInside(path, query.Folder)) && strings.Contains(strings.ToLower(path), text)
		}) || slices.ContainsFunc(candidate.paths, func(path string) bool { return pending[path] }) ||
			isKeptSimilar(candidate.group, keptSets) {
			continue
		}
		all = append(all, candidate.group)
		page.Reclaimable += candidate.group.Reclaimable
	}
	page.Total = len(all)
	start := min(query.Offset, len(all))
	page.Groups = all[start:min(start+query.Limit, len(all))]
	return page, nil
}

// newSimilarGroup shows identical files only once, because they belong to the duplicates.
func newSimilarGroup(kind string, files []analyzedFile) similarGroup {
	group := similarGroup{Kind: kind}
	if len(files) < 2 {
		return group
	}
	paths := make([]string, len(files))
	for index, file := range files {
		paths[index] = filepath.Dir(file.path)
	}
	ranks := rankPaths(paths)
	byFolder := criterion{"", func(a, b analyzedFile) int {
		return ranks[filepath.Dir(a.path)].compare(ranks[filepath.Dir(b.path)])
	}}
	order := append(slices.Clone(criteria[kind]), byFolder)
	files = slices.Clone(files)
	slices.SortStableFunc(files, order.compare)

	unique := []analyzedFile{}
	for _, file := range files {
		same := slices.IndexFunc(unique, func(other analyzedFile) bool { return file.hash != "" && other.hash == file.hash })
		if same >= 0 {
			group.Files[same].Copies++
			continue
		}
		unique = append(unique, file)
		group.Files = append(group.Files, similarFile{
			fileRef: fileRef{file.path, file.version()}, Size: file.size, Modified: time.Unix(0, file.mtime), Details: file.details,
		})
		if kind == kindDocument && len(unique) > 1 && hasText(file) && hasText(unique[0]) {
			same := int(math.Round(100 * textLikeness(unique[0].prints, file.prints)))
			group.Files[len(group.Files)-1].SameText = &same
		}
		if len(unique) > 1 {
			group.Reclaimable += file.size
		}
	}
	if len(unique) > 1 {
		group.KeepReason = "first by name"
		// The first file is the best one in the first criterion that tells any of them apart.
		for _, criterion := range order {
			other := slices.IndexFunc(unique, func(other analyzedFile) bool { return criterion.better(unique[0], other) != 0 })
			if other >= 0 {
				group.KeepReason = cmp.Or(criterion.reason, ranks[filepath.Dir(unique[0].path)].reason(ranks[filepath.Dir(unique[other].path)]))
				break
			}
		}
	}
	return group
}

// keptSimilarGroup is a set of similar files that is there on purpose. It knows them by size and date,
// so it survives renaming and moving. Any other similar file brings the group back.
type keptSimilarGroup struct {
	ID       int64     `json:"id"`
	Paths    []string  `json:"paths"`
	Created  time.Time `json:"created"`
	versions []string
}

func (s *store) keptSimilar() ([]keptSimilarGroup, error) {
	rows, err := s.Query("SELECT id, versions, paths, created FROM similar_kept ORDER BY created DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []keptSimilarGroup{}
	for rows.Next() {
		var kept keptSimilarGroup
		var versions, paths string
		var created int64
		if err := rows.Scan(&kept.ID, &versions, &paths, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(versions), &kept.versions); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(paths), &kept.Paths); err != nil {
			return nil, err
		}
		kept.Created = time.Unix(created, 0)
		result = append(result, kept)
	}
	return result, rows.Err()
}

func isKeptSimilar(group similarGroup, keptSets map[string][]int) bool {
	return slices.ContainsFunc(keptSets[group.Files[0].Version], func(set int) bool {
		return !slices.ContainsFunc(group.Files, func(file similarFile) bool { return !slices.Contains(keptSets[file.Version], set) })
	})
}

func (s *store) keepSimilar(files []fileRef, batch string) (int64, error) {
	versions, paths := []string{}, []string{}
	for _, file := range files {
		versions, paths = append(versions, file.Version), append(paths, file.Path)
	}
	versionData, err := json.Marshal(versions)
	if err != nil {
		return 0, err
	}
	pathData, err := json.Marshal(paths)
	if err != nil {
		return 0, err
	}
	row, err := s.Exec("INSERT INTO similar_kept (versions, paths, created, batch) VALUES (?, ?, ?, ?)",
		string(versionData), string(pathData), time.Now().Unix(), batch)
	if err != nil {
		return 0, err
	}
	return row.LastInsertId()
}

type similarCleanup struct {
	Keep   []fileRef `json:"keep"`
	Remove []fileRef `json:"remove"`
}

// cleanSimilar removes files only while one that the user wants to keep is still there.
func (c *cleaner) cleanSimilar(ctx context.Context, request similarCleanup, result *cleanupResult) {
	kept := slices.IndexFunc(request.Keep, func(ref fileRef) bool {
		file, err := c.store.file(ref)
		return err == nil && expectUnchanged(file.foundFile) == nil &&
			!slices.ContainsFunc(request.Remove, func(removed fileRef) bool { return removed.Path == ref.Path })
	})
	hasKept := kept >= 0
	failedBefore := len(result.Failed)
	for _, ref := range request.Remove {
		err := error(userError{message: "Not removed, because the file to keep was not found."})
		if hasKept {
			var file indexedFile
			if file, err = c.store.file(ref); err == nil {
				err = c.moveToQuarantine(ctx, file, result.Batch, request.Keep[kept].Path)
			}
		}
		if err != nil {
			result.fail(ref.Path, err)
			continue
		}
		result.Done++
	}
	if len(request.Keep) > 1 && len(result.Failed) == failedBefore {
		// These files were all chosen to stay, so don't ask about them again.
		if _, err := c.store.keepSimilar(request.Keep, result.Batch); err != nil {
			result.fail(request.Keep[0].Path, err)
		}
	}
}

func (a *app) startAnalysis() error {
	a.starting.Lock()
	defer a.starting.Unlock()
	if a.scanner.current().IsRunning {
		return badRequest("Wait until the scan has finished.")
	}
	a.analyzer.start()
	return nil
}

func (a *app) listSimilar(r *http.Request) (any, error) {
	kind := r.URL.Query().Get("kind")
	if _, isKnown := criteria[kind]; !isKnown {
		return nil, badRequest("Unknown kind of files.")
	}
	_, paths := a.cleaner.pending()
	return a.store.similar(kind, a.groupQuery(r), paths)
}

func (a *app) keepSimilar(r *http.Request) (any, error) {
	var files []fileRef
	if err := readJSON(r, &files); err != nil {
		return nil, err
	}
	if len(files) < 2 {
		return nil, badRequest("Choose at least two files.")
	}
	id, err := a.store.keepSimilar(files, "")
	return map[string]int64{"id": id}, err
}

func (a *app) forgetSimilar(r *http.Request) (any, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, badRequest("Unknown decision.")
	}
	_, err = a.store.Exec("DELETE FROM similar_kept WHERE id = ?", id)
	return nil, err
}
