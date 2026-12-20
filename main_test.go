package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// send makes a request of a confirmed administrator.
func send(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set(sessionHeader, "test")
	request.Header.Set(userHeader, "anna")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func expectStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Errorf("status = %d, want %d: %s", response.Code, want, response.Body)
	}
}

func TestListShares(t *testing.T) {
	root := t.TempDir()
	for _, folder := range []string{"volume1/photo", "volume1/empty", "volume1/@appstore", "volume1/#snapshot", "volume2/video"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	shares, err := listShares(filepath.Join(root, "volume[0-9]*"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, share := range shares {
		names = append(names, share.Name)
		if !share.IsReadable || !share.IsWritable {
			t.Errorf("%s should be readable and writable", share.Name)
		}
	}
	if got := strings.Join(names, " "); got != "empty photo video" {
		t.Errorf("shares = %q", got)
	}
}
