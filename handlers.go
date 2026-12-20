package main

import (
	"net/http"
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

func (a *app) startScan() error {
	shares, err := a.sharesWithSelection()
	if err != nil {
		return err
	}
	folders := []string{}
	for _, share := range shares {
		if share.IsSelected && share.IsReadable {
			folders = append(folders, share.Path)
		}
	}
	return a.scanner.start(folders)
}

func (a *app) listGroups(r *http.Request) (any, error) {
	query := r.URL.Query()
	offset, _ := strconv.Atoi(query.Get("offset"))
	return a.groups.find(groupQuery{
		Type: query.Get("type"), Folder: query.Get("folder"), Text: query.Get("text"),
		Offset: max(0, offset), Limit: 50,
	})
}
