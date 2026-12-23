package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLog(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, logFileName)
	if got, err := readLogTail(path); err != nil || len(got.Lines) != 0 || got.IsCut {
		t.Errorf("without a log = %+v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte("first\n\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readLogTail(path); err != nil || strings.Join(got.Lines, " ") != "second first" || got.IsCut {
		t.Errorf("log = %+v, %v", got, err)
	}
	// Only the end of a long log is shown, from the start of a line.
	long := strings.Repeat("x", maxLogBytes) + "\nold\nnew\n"
	if err := os.WriteFile(path, []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readLogTail(path); err != nil || strings.Join(got.Lines, " ") != "new old" || !got.IsCut {
		t.Errorf("long log = %d lines, cut %v, %v", len(got.Lines), got.IsCut, err)
	}
}

func TestLogRoute(t *testing.T) {
	nas := newTestNAS(t)
	if err := os.WriteFile(filepath.Join(nas.dataFolder, logFileName), []byte("started\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := send(t, nas.handler(), "GET", "/api/log", "")
	expectStatus(t, response, 200)
	var got logTail
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || len(got.Lines) != 1 {
		t.Errorf("log = %+v, %v", got, err)
	}
}
