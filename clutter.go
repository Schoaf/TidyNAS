package main

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The kinds of photos that often pile up without being meant to stay.
const (
	clutterScreenshot = "screenshot"
	clutterDocument   = "document" // notes, receipts, letters and whiteboards
	clutterFailed     = "failed"   // blurred or nearly black
	clutterBroken     = "broken"   // damaged, so that TidyNAS could not read them
)

var clutterKinds = []string{clutterScreenshot, clutterDocument, clutterFailed, clutterBroken}

var (
	screenshotName = regexp.MustCompile(`(?i)(screen[\s_-]?shot|screen[\s_-]?capture|bildschirm(foto|aufnahme|kopie)|capture d.écran|schermata|captura de pantalla)`)
	// The widths of phone screens. A picture with one of them, a tall shape and no camera is hardly a photo.
	phoneWidths = []int{640, 720, 750, 828, 1080, 1125, 1170, 1179, 1206, 1242, 1260, 1284, 1290, 1320, 1440}
)

// isScreenshotFile looks for the note that phones and computers write into a screenshot.
func isScreenshotFile(start []byte) bool { return bytes.Contains(start, []byte("Screenshot")) }

func (f analyzedFile) isScreenshot() bool {
	if f.Camera != "" {
		return false
	}
	if f.IsScreenshot || screenshotName.MatchString(filepath.Base(f.path)) || screenshotName.MatchString(filepath.Base(filepath.Dir(f.path))) {
		return true
	}
	short, long := min(f.Width, f.Height), max(f.Width, f.Height)
	return strings.EqualFold(filepath.Ext(f.path), ".png") && slices.Contains(phoneWidths, short) && long*10 >= short*16 && long*10 <= short*24
}

// The weights and limits come from a comparison of about 150 notes, receipts, letters and whiteboards
// with 480 other photos. They find about 60 % of the first and 2 % of the second.
const (
	minDocumentScore = 0.5
	maxFailedFocus   = 150
	maxDarkLight     = 40
)

func (l look) documentScore() float64 { return 9.5*l.Text + 5.3*l.Plain - 0.9*l.Color - 5.2 }

// clutter returns what kind of clutter a photo probably is, or "". A higher score is more certain.
func (f analyzedFile) clutter() (kind string, score float64) {
	if f.isScreenshot() {
		return clutterScreenshot, 0
	}
	if f.Look == nil {
		return "", 0
	}
	if f.Look.Light < maxDarkLight {
		return clutterFailed, maxFailedFocus + maxDarkLight - f.Look.Light
	}
	if f.Look.Focus < maxFailedFocus {
		return clutterFailed, maxFailedFocus - f.Look.Focus
	}
	if score := f.Look.documentScore(); score >= minDocumentScore {
		return clutterDocument, score
	}
	return "", 0
}

func findClutter(ctx context.Context, s *store, photos []analyzedFile) error {
	return s.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM clutter"); err != nil {
			return err
		}
		for _, photo := range photos {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if kind, score := photo.clutter(); kind != "" {
				if _, err := tx.Exec("INSERT INTO clutter (path, kind, score) VALUES (?, ?, ?)", photo.path, kind, score); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// clutterPage returns the photos of a kind that were not looked at yet, the most certain ones first.
func (s *store) clutterPage(kind string, pending map[string]bool, offset, limit int) (photoPage, error) {
	page := photoPage{Photos: []photo{}}
	query := `SELECT files.path, size, mtime, problem FROM clutter
		JOIN files ON files.path = clutter.path
		JOIN details ON details.path = files.path AND details.version = size || '-' || mtime
		LEFT JOIN reviewed ON reviewed.path = files.path AND reviewed.version = size || '-' || mtime
		WHERE kind = ? AND reviewed.path IS NULL ORDER BY score DESC, files.path`
	arguments := []any{kind}
	if kind == clutterBroken {
		query = `SELECT files.path, size, mtime, problem FROM details
			JOIN files ON files.path = details.path AND details.version = size || '-' || mtime
			LEFT JOIN reviewed ON reviewed.path = files.path AND reviewed.version = size || '-' || mtime
			WHERE problem <> '' AND reviewed.path IS NULL ORDER BY files.path`
		arguments = nil
	}
	rows, err := s.Query(query, arguments...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var file foundFile
		var problem string
		if err := rows.Scan(&file.path, &file.size, &file.mtime, &problem); err != nil {
			return page, err
		}
		if pending[file.path] || (kind == clutterBroken && fileType(file.path) != "photo") {
			continue
		}
		if page.Total >= offset && len(page.Photos) < limit {
			page.Photos = append(page.Photos, photo{fileRef{file.path, file.version()}, file.size, problem})
		}
		page.Total++
	}
	return page, rows.Err()
}

func (a *app) listClutter(r *http.Request) (any, error) {
	query := r.URL.Query()
	kind := query.Get("kind")
	if !slices.Contains(clutterKinds, kind) {
		return nil, badRequest("Unknown kind of photos.")
	}
	offset, limit := paging(query)
	_, paths := a.cleaner.pending()
	return a.store.clutterPage(kind, paths, offset, limit)
}
