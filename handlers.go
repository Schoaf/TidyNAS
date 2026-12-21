package main

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

type selectableShare struct {
	share
	IsSelected bool `json:"isSelected"`
}

func (a *app) sharesWithSelection() ([]selectableShare, error) {
	shares, err := listShares(a.volumes)
	if err != nil {
		return nil, err
	}
	selected := []string{}
	if err := a.store.setting("folders", &selected); err != nil {
		return nil, err
	}
	result := make([]selectableShare, 0, len(shares))
	for _, share := range shares {
		result = append(result, selectableShare{share, slices.Contains(selected, share.Path)})
	}
	return result, nil
}

func (a *app) saveFolders(r *http.Request) (any, error) {
	var folders []string
	if err := readJSON(r, &folders); err != nil {
		return nil, err
	}
	shares, err := listShares(a.volumes)
	if err != nil {
		return nil, err
	}
	for _, folder := range folders {
		if !slices.ContainsFunc(shares, func(share share) bool { return share.Path == folder }) {
			return nil, badRequest("Unknown folder: " + folder)
		}
	}
	return nil, a.store.setSetting("folders", folders)
}

// scanFolders returns the chosen folders that TidyNAS can read.
func (a *app) scanFolders() ([]string, error) {
	shares, err := a.sharesWithSelection()
	if err != nil {
		return nil, err
	}
	folders := []string{}
	for _, share := range shares {
		if share.IsSelected && share.IsReadable {
			folders = append(folders, share.Path)
		}
	}
	return folders, nil
}

func (a *app) scanState(*http.Request) (any, error) {
	folders, err := a.scanFolders()
	if err != nil {
		return nil, err
	}
	return struct {
		scanState
		CanContinue bool `json:"canContinue"`
	}{a.scanner.current(), a.scanner.canContinue(folders)}, nil
}

// startScan continues a paused scan, unless the request asks to start over.
func (a *app) startScan(isFresh bool) error {
	a.starting.Lock()
	defer a.starting.Unlock()
	folders, err := a.scanFolders()
	if err != nil {
		return err
	}
	// Only finding files can't go along with a cleanup, see whileNotScanning.
	if (isFresh || !a.scanner.canContinue(folders)) && a.cleaner.status().Pending > 0 {
		return badRequest("Files are being cleaned up. Try again in a moment.")
	}
	a.analyzer.stop() // it starts again after the scan
	return a.scanner.start(folders, isFresh)
}

func (a *app) groupQuery(r *http.Request) groupQuery {
	query := r.URL.Query()
	offset, limit := paging(query)
	hashes, _ := a.cleaner.pending()
	return groupQuery{
		Type: query.Get("type"), Folder: query.Get("folder"), Text: query.Get("text"),
		Offset: offset, Limit: limit, Pending: hashes,
	}
}

func (a *app) listGroups(r *http.Request) (any, error) { return a.groups.find(a.groupQuery(r)) }

func (a *app) listClusters(r *http.Request) (any, error) { return a.groups.clusters(a.groupQuery(r)) }

// openGroups tells which of the groups on a page still wait for a decision, after a new one.
func (a *app) openGroups(r *http.Request) (any, error) {
	var hashes []string
	if err := readJSON(r, &hashes); err != nil {
		return nil, err
	}
	pending, _ := a.cleaner.pending()
	return a.groups.open(hashes, pending)
}

func paging(query url.Values) (offset, limit int) {
	offset, _ = strconv.Atoi(query.Get("offset"))
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil {
		limit = 50
	}
	return max(0, offset), min(max(1, limit), 200)
}

func (a *app) listPhotos(r *http.Request) (any, error) {
	query := r.URL.Query()
	offset, limit := paging(query)
	_, paths := a.cleaner.pending()
	return a.store.photoPage(query.Get("folder"), paths, offset, limit)
}

// whileNotScanning starts a job that changes files and returns its batch. While a scan finds files,
// a moved file could be missed or counted twice. Later steps check each file before they read it.
func (a *app) whileNotScanning(start func() string) (any, error) {
	a.starting.Lock()
	defer a.starting.Unlock()
	if state := a.scanner.current(); state.IsRunning && state.Phase == "files" {
		return nil, badRequest("Wait until step 1 of the scan has finished, or pause the scan.")
	}
	return map[string]string{"batch": start()}, nil
}

func (a *app) cleanUp(r *http.Request) (any, error) {
	var request cleanupRequest
	if err := readJSON(r, &request); err != nil {
		return nil, err
	}
	return a.whileNotScanning(func() string { return a.cleaner.clean(request) })
}

func (a *app) restore(r *http.Request) (any, error) {
	var input struct {
		quarantineFilter
		IsUndo bool
	}
	if err := readJSON(r, &input); err != nil {
		return nil, err
	}
	if input.ID == 0 && input.Batch == "" {
		return nil, badRequest("Choose what to restore.")
	}
	return a.whileNotScanning(func() string { return a.cleaner.restore(input.quarantineFilter, input.IsUndo) })
}

func (a *app) deleteForever(r *http.Request) (any, error) {
	var input struct {
		quarantineFilter
		IsAll bool
	}
	if err := readJSON(r, &input); err != nil {
		return nil, err
	}
	if !input.IsAll && input.ID == 0 && input.Batch == "" {
		return nil, badRequest("Choose what to delete.")
	}
	return a.whileNotScanning(func() string { return a.cleaner.deleteForever(input.quarantineFilter) })
}
