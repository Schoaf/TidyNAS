package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"sync"
)

//go:embed web
var webFiles embed.FS

type app struct {
	auth    *auth
	volumes string
	store   *store
	groups  *groupIndex
	scanner *scanner
	cleaner *cleaner
	thumbs  *thumbnailer

	// Scanning and cleaning up at the same time would mix up the index.
	starting sync.Mutex
}

func newApp(checker loginChecker, volumes, dataFolder string) (*app, error) {
	store, err := openStore(dataFolder)
	if err != nil {
		return nil, err
	}
	a := &app{auth: newAuth(checker), volumes: volumes, store: store, groups: &groupIndex{store: store}}
	a.scanner, err = newScanner(store, a.groups.invalidate)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	a.cleaner, err = newCleaner(store, volumes, a.groups.invalidate)
	if err != nil {
		return nil, errors.Join(err, store.Close())
	}
	a.thumbs = newThumbnailer(store, dataFolder)
	go a.thumbs.trim(maxThumbnailCache)
	return a, nil
}

func (a *app) close() error {
	a.scanner.stop()
	a.cleaner.stop()
	return a.store.Close()
}

// userError is an error whose text is meant for the person using the app.
type userError struct {
	status  int
	message string
}

func (e userError) Error() string { return e.message }

func badRequest(message string) error { return userError{http.StatusBadRequest, message} }

func (a *app) handler() http.Handler {
	static, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("POST /api/login", a.auth.handleLogin)
	mux.HandleFunc("POST /api/logout", a.auth.handleLogout)

	private := func(pattern string, handle func(*http.Request) (any, error)) {
		mux.Handle(pattern, a.auth.require(jsonHandler(handle)))
	}
	private("GET /api/session", func(r *http.Request) (any, error) {
		return map[string]string{"user": a.auth.user(r), "version": version}, nil
	})
	private("GET /api/shares", func(*http.Request) (any, error) { return a.sharesWithSelection() })
	private("PUT /api/folders", a.saveFolders)
	private("GET /api/scan", func(*http.Request) (any, error) { return a.scanner.current(), nil })
	private("POST /api/scan", func(*http.Request) (any, error) { return nil, a.startScan() })
	private("DELETE /api/scan", func(*http.Request) (any, error) { a.scanner.stop(); return nil, nil })
	private("GET /api/groups", a.listGroups)
	private("PUT /api/groups/{hash}/keep", a.keepGroup)
	private("DELETE /api/groups/{hash}/keep", a.forgetGroup)
	private("GET /api/photos", a.listPhotos)
	private("GET /api/photos/folders", func(*http.Request) (any, error) { return a.store.photoFolders() })
	mux.Handle("GET /api/thumbnail", a.auth.require(a.thumbs))
	private("GET /api/cleanup", func(*http.Request) (any, error) { return a.cleaner.status(), nil })
	private("POST /api/cleanup", a.cleanUp)
	private("GET /api/quarantine", func(*http.Request) (any, error) { return a.store.quarantined(quarantineFilter{}) })
	private("POST /api/quarantine/restore", a.restore)
	private("POST /api/quarantine/delete", a.deleteForever)
	private("GET /api/decisions", a.listDecisions)
	private("POST /api/rules", a.addRule)
	private("DELETE /api/rules/{id}", a.removeRule)

	// The session cookie is also sent by pages on other ports of the NAS, so refuse their requests.
	return securityHeaders(http.NewCrossOriginProtection().Handler(mux))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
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
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write response: %v", err)
	}
}

func readJSON(r *http.Request, target any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20)).Decode(target); err != nil {
		return badRequest("The request could not be read.")
	}
	return nil
}
