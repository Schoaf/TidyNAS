package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newTestApp(t *testing.T, root string) *app {
	t.Helper()
	a, err := newApp(filepath.Join(root, "volume[0-9]*"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

// testNAS is a folder tree with one volume and an app that scans all its shares.
type testNAS struct {
	*app
	t    *testing.T
	root string
}

func newTestNAS(t *testing.T) *testNAS {
	root := t.TempDir()
	return &testNAS{newTestApp(t, root), t, root}
}

func (n *testNAS) path(name string) string { return filepath.Join(n.root, "volume1", name) }

func (n *testNAS) write(name, content string) {
	n.t.Helper()
	path := n.path(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		n.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		n.t.Fatal(err)
	}
}

func (n *testNAS) scan() {
	n.t.Helper()
	shares, err := listShares(n.volumes)
	if err != nil {
		n.t.Fatal(err)
	}
	folders := []string{}
	for _, share := range shares {
		folders = append(folders, share.Path)
	}
	if err := n.store.setSetting("folders", folders); err != nil {
		n.t.Fatal(err)
	}
	if err := n.startScan(); err != nil {
		n.t.Fatal(err)
	}
	<-n.scanner.done
	if state := n.scanner.current(); state.Result != "done" {
		n.t.Fatalf("scan result = %+v", state)
	}
}

// groupNames lists the groups as "share/file share/file", in the order of the app.
func (n *testNAS) groupNames() []string {
	n.t.Helper()
	page, err := n.groups.find(groupQuery{Limit: 100})
	if err != nil {
		n.t.Fatal(err)
	}
	names := []string{}
	for _, group := range page.Groups {
		files := []string{}
		for _, file := range group.Files {
			files = append(files, strings.TrimPrefix(file.Path, n.path("")+"/"))
		}
		names = append(names, strings.Join(files, " "))
	}
	return names
}

func (n *testNAS) expectGroups(want ...string) {
	n.t.Helper()
	if got := n.groupNames(); strings.Join(got, "|") != strings.Join(want, "|") {
		n.t.Errorf("groups = %q, want %q", got, want)
	}
}

func TestScanFindsDuplicates(t *testing.T) {
	nas := newTestNAS(t)
	big := strings.Repeat("x", 3*sampleSize)
	// Same size, same start and end, different middle.
	almost := big[:sampleSize+10] + "y" + big[sampleSize+11:]
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b (1).jpg", "same")
	nas.write("photo/c.jpg", "diff")
	nas.write("photo/@eaDir/a.jpg/thumb.jpg", "same")
	nas.write("photo/#recycle/a.jpg", "same")
	nas.write("photo/empty1", "")
	nas.write("photo/empty2", "")
	nas.write("video/one.mkv", big)
	nas.write("video/two.mkv", big)
	nas.write("video/almost.mkv", almost)
	if err := os.Symlink(nas.path("photo/a.jpg"), nas.path("photo/link.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(nas.path("photo/c.jpg"), nas.path("photo/hardlink.jpg")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(nas.path("video/two.mkv"), old, old); err != nil {
		t.Fatal(err)
	}
	nas.scan()
	nas.expectGroups("video/two.mkv video/one.mkv", "photo/a.jpg photo/b (1).jpg")

	// Changed, removed and new files are noticed, and unchanged ones are not read again.
	nas.write("photo/b (1).jpg", "sam3")
	nas.write("photo/new.jpg", "diff")
	if err := os.Remove(nas.path("photo/hardlink.jpg")); err != nil {
		t.Fatal(err)
	}
	nas.scan()
	nas.expectGroups("video/two.mkv video/one.mkv", "photo/c.jpg photo/new.jpg")
	if state := nas.scanner.current(); state.BytesToRead != 8 {
		t.Errorf("second scan read %d bytes, want 8", state.BytesToRead)
	}
}

func TestScanProgress(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	nas.scan()
	state := nas.scanner.current()
	if state.BytesExpected != 0 || !slices.Equal(state.UnknownFolders, []string{nas.path("photo")}) || state.FilesToSample != 2 || state.FilesSampled != 2 {
		t.Errorf("first scan = %+v", state)
	}
	nas.write("video/c.mkv", "new")
	nas.scan()
	state = nas.scanner.current()
	if state.BytesExpected != 8 || !slices.Equal(state.UnknownFolders, []string{nas.path("video")}) || state.BytesRead != state.BytesToRead {
		t.Errorf("second scan = %+v", state)
	}
}

func TestGroupFilters(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "photo")
	nas.write("backup/a.jpg", "photo")
	nas.write("photo2/a.mp4", "a video")
	nas.write("photo2/b.mp4", "a video")
	nas.scan()
	tests := []struct {
		query groupQuery
		want  int
	}{
		{groupQuery{}, 2},
		{groupQuery{Type: "video"}, 1},
		{groupQuery{Folder: nas.path("photo")}, 1},
		{groupQuery{Text: "B.MP4"}, 1},
		{groupQuery{Text: "nothing"}, 0},
	}
	for _, test := range tests {
		test.query.Limit = 10
		page, err := nas.groups.find(test.query)
		if err != nil || page.Total != test.want || len(page.Groups) != test.want {
			t.Errorf("%+v: total = %d, want %d (%v)", test.query, page.Total, test.want, err)
		}
	}
}

func TestStopScan(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	if err := nas.scanner.start([]string{nas.path("photo")}); err != nil {
		t.Fatal(err)
	}
	nas.scanner.stop()
	if nas.scanner.current().IsRunning {
		t.Error("still running")
	}
	if err := nas.scanner.start(nil); err == nil {
		t.Error("a scan without folders should be refused")
	}
}

func TestSaveFolders(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	handler := nas.handler()
	expectStatus(t, send(t, handler, "PUT", "/api/folders", `["/etc"]`), 400)
	folders, _ := json.Marshal([]string{nas.path("photo")})
	expectStatus(t, send(t, handler, "PUT", "/api/folders", string(folders)), 200)
	response := send(t, handler, "GET", "/api/shares", "")
	if !bytes.Contains(response.Body.Bytes(), []byte(`"isSelected":true`)) {
		t.Errorf("folder is not selected: %s", response.Body)
	}
	expectStatus(t, send(t, handler, "POST", "/api/scan", ""), 200)
	<-nas.scanner.done
	expectStatus(t, send(t, handler, "GET", "/api/groups?type=photo", ""), 200)
}
