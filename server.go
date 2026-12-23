package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

type app struct {
	auth       *auth
	volumes    string
	dataFolder string
	store      *store
	groups     *groupIndex
	scanner    *scanner
	cleaner    *cleaner
	thumbs     *thumbnailer
	analyzer   *analyzer

	// Scanning and cleaning up at the same time would mix up the index.
	starting     sync.Mutex
	stopSchedule context.CancelFunc
}

func newApp(volumes, dataFolder string) (*app, error) {
	store, err := openStore(dataFolder)
	if err != nil {
		return nil, err
	}
	a := &app{auth: newAuth(), volumes: volumes, dataFolder: dataFolder, store: store, groups: &groupIndex{store: store}}
	a.analyzer = &analyzer{store: store}
	a.analyzer.onDone = func(state analysisState) {
		if state.Result == "done" {
			a.notify(notifyAnalysisDone, time.Since(state.Started))
		}
		go a.prepareLists()
	}
	a.scanner, err = newScanner(store, a.afterScan)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	a.cleaner, err = newCleaner(store, volumes, a.filesChanged)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	a.thumbs = newThumbnailer(store, dataFolder)
	go a.thumbs.trim(maxThumbnailCache)
	go a.prepareLists()
	// Continue where the package was stopped.
	if a.scanner.current().Result == "done" {
		a.analyzer.start()
	}
	var ctx context.Context
	ctx, a.stopSchedule = context.WithCancel(context.Background())
	go a.runSchedule(ctx)
	return a, nil
}

func (a *app) close() error {
	a.stopSchedule()
	a.scanner.stop()
	a.analyzer.stop()
	a.cleaner.stop()
	return a.store.Close()
}

// filesChanged forgets the lists that show files and prepares them again.
func (a *app) filesChanged() {
	a.groups.invalidate()
	a.store.forgetSimilarGroups()
	go a.prepareLists()
}

// prepareLists builds the duplicates and similar files in the background, so that their pages open faster.
// Errors show up when a page asks for the list.
func (a *app) prepareLists() {
	if _, err := a.groups.all(); err != nil {
		return
	}
	for kind := range criteria {
		if _, err := a.store.similarGroups(kind); err != nil {
			return
		}
	}
}

func (a *app) afterScan() {
	a.filesChanged()
	switch state := a.scanner.current(); state.Result {
	case "done":
		a.notify(notifyScanDone, time.Since(state.Started))
	case "failed":
		a.notify(notifyScanFailed, time.Since(state.Started))
	}
	if a.scanner.current().Result == "done" {
		a.analyzer.start()
	}
}

// userError is an error whose text is meant for the person using the app.
type userError struct {
	status  int
	message string
}

func (e userError) Error() string { return e.message }

func badRequest(message string) error { return userError{http.StatusBadRequest, message} }

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })

	private := func(pattern string, handle func(*http.Request) (any, error)) {
		mux.Handle(pattern, a.auth.require(jsonHandler(handle)))
	}
	private("GET /api/session", func(r *http.Request) (any, error) {
		return map[string]string{"user": a.auth.user(r), "version": version}, nil
	})
	private("GET /api/shares", func(*http.Request) (any, error) { return a.sharesWithSelection() })
	private("PUT /api/folders", a.saveFolders)
	private("GET /api/skipped", a.showSkipped)
	private("PUT /api/skipped", a.saveSkipped)
	private("POST /api/folders/rename", a.renameFolderHandler)
	private("GET /api/scan", a.scanState)
	private("GET /api/automation", a.showAutomation)
	private("GET /api/empty-folders", a.listEmptyFolders)
	private("POST /api/empty-folders/remove", a.removeEmptyFolders)
	private("POST /api/empty-folders/{batch}/restore", a.restoreEmptyFolders)
	private("PUT /api/automation", a.saveAutomation)
	private("POST /api/scan", func(r *http.Request) (any, error) { return nil, a.startScan(r.URL.Query().Get("from") == "start") })
	private("DELETE /api/scan", func(*http.Request) (any, error) { a.scanner.stop(); return nil, nil })
	private("GET /api/groups", a.listGroups)
	private("GET /api/clusters", a.listClusters)
	private("POST /api/groups/open", a.openGroups)
	private("PUT /api/groups/{hash}/keep", a.keepGroup)
	private("DELETE /api/groups/{hash}/keep", a.forgetGroup)
	private("GET /api/analysis", func(*http.Request) (any, error) {
		return struct {
			analysisState
			HasFFmpeg bool `json:"hasFFmpeg"`
		}{a.analyzer.current(), ffmpeg() != ""}, nil
	})
	private("POST /api/analysis", func(*http.Request) (any, error) { return nil, a.startAnalysis() })
	private("DELETE /api/analysis", func(*http.Request) (any, error) { a.analyzer.stop(); return nil, nil })
	private("GET /api/similar", a.listSimilar)
	private("POST /api/similar/keep", a.keepSimilar)
	private("DELETE /api/similar/keep/{id}", a.forgetSimilar)
	private("GET /api/space", a.showSpace)
	private("GET /api/space/files", a.listLargest)
	private("GET /api/space/folder", func(r *http.Request) (any, error) { return a.store.sizeOf(filepath.Clean(r.URL.Query().Get("path"))) })
	private("GET /api/photos", a.listPhotos)
	private("GET /api/clutter", a.listClutter)
	private("GET /api/photos/folders", func(*http.Request) (any, error) { return a.store.photoFolders() })
	mux.Handle("GET /api/thumbnail", a.auth.require(a.thumbs))
	private("GET /api/cleanup", func(*http.Request) (any, error) { return a.cleaner.status(), nil })
	private("POST /api/cleanup", a.cleanUp)
	private("GET /api/quarantine", func(*http.Request) (any, error) { return a.store.quarantined(quarantineFilter{}) })
	private("POST /api/quarantine/restore", a.restore)
	private("POST /api/quarantine/delete", a.deleteForever)
	private("GET /api/decisions", a.listDecisions)
	private("GET /api/log", a.showLog)
	private("POST /api/rules", a.addRule)
	private("PUT /api/rules/{id}", a.changeRule)
	private("DELETE /api/rules/{id}", a.removeRule)

	return mux
}

func jsonHandler(handle func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result, err := handle(r)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func writeError(w http.ResponseWriter, err error) {
	var forUser userError
	if !errors.As(err, &forUser) {
		log.Print(err)
		forUser = userError{http.StatusInternalServerError, "Something went wrong. The log of the package has the details."}
	}
	writeJSON(w, forUser.status, map[string]string{"error": forUser.message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write response: %v", err)
	}
}

func readJSON(r *http.Request, target any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxRequestBody)).Decode(target); err != nil {
		return badRequest("The request could not be read.")
	}
	return nil
}
