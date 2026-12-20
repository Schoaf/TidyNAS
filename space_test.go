package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func (n *testNAS) writeSpace() {
	n.t.Helper()
	n.write("photo/2024/Wien/a.jpg", strings.Repeat("a", 100))
	n.write("photo/2024/Wien/sub/b.jpg", strings.Repeat("b", 50))
	n.write("photo/2024/c_1.mp4", strings.Repeat("c", 30))
	n.write("photo/2024 old/d.jpg", strings.Repeat("a", 100))
	n.write("photo/2024/ä/e.xyz", strings.Repeat("e", 10))
	n.write("video/f.mkv", strings.Repeat("f", 500))
	n.scan()
}

func (n *testNAS) spaceOf(name string) folderSpace {
	n.t.Helper()
	path := ""
	if name != "" {
		path = n.path(name)
	}
	space, err := n.store.space(path)
	if err != nil {
		n.t.Fatal(err)
	}
	return space
}

func TestSpace(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeSpace()
	top := nas.spaceOf("")
	if top.Size != 790 || top.Files != 6 || len(top.Folders) != 2 || top.Folders[0].Path != nas.path("video") {
		t.Errorf("top = %+v", top)
	}
	year := nas.spaceOf("photo/2024")
	if year.Size != 190 || year.Files != 4 || len(year.Folders) != 2 || len(year.Largest) != 1 || year.Share != nas.path("photo") {
		t.Fatalf("2024 = %+v", year)
	}
	if want := (folderSize{nas.path("photo/2024/Wien"), 150, 2}); year.Folders[0] != want {
		t.Errorf("Wien = %+v", year.Folders[0])
	}
	if want := (folderSize{nas.path("photo/2024/ä"), 10, 1}); year.Folders[1] != want {
		t.Errorf("ä = %+v", year.Folders[1])
	}
	if largest := nas.spaceOf("photo/2024/Wien").Largest; len(largest) != 1 || largest[0].Copies != 1 {
		t.Errorf("files in Wien = %+v", largest)
	}
	if _, err := nas.store.space("/etc"); err == nil {
		t.Error("a folder outside should be refused")
	}
}

func TestLargestFiles(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeSpace()
	tests := []struct {
		query groupQuery
		want  string
	}{
		{groupQuery{}, "f.mkv d.jpg a.jpg b.jpg c_1.mp4 e.xyz"},
		{groupQuery{Type: "photo"}, "d.jpg a.jpg b.jpg"},
		{groupQuery{Type: "other"}, "e.xyz"},
		{groupQuery{Text: "C_1"}, "c_1.mp4"},
		{groupQuery{Text: "C%"}, ""},
		{groupQuery{Folder: nas.path("photo/2024"), Type: "video"}, "c_1.mp4"},
	}
	for _, test := range tests {
		test.query.Limit = 10
		files, err := nas.store.largestFiles(test.query)
		names := []string{}
		for _, file := range files {
			names = append(names, file.Path[strings.LastIndex(file.Path, "/")+1:])
		}
		if got := strings.Join(names, " "); err != nil || got != test.want {
			t.Errorf("%+v: %q, want %q (%v)", test.query, got, test.want, err)
		}
	}
	handler := nas.handler()
	expectStatus(t, send(t, handler, http.MethodGet, "/api/space?folder="+url.QueryEscape(nas.path("photo/2024")), ""), http.StatusOK)
	expectStatus(t, send(t, handler, http.MethodGet, "/api/space/files?type=photo", ""), http.StatusOK)
}

func TestCleanFolder(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeSpace()
	clean := func(folder folderSize) string {
		return nas.cleaner.clean(cleanupRequest{Folders: []folderSize{folder}})
	}
	nas.expectResult(clean(folderSize{nas.path("photo/2024"), 1, 1}), 0, 1) // not what the user saw
	nas.expectResult(clean(nas.spaceOf("video").folderSize), 0, 1)          // a whole share
	batch := clean(nas.spaceOf("photo/2024/Wien").folderSize)
	nas.expectResult(batch, 2, 0)
	nas.expectFiles(map[string]bool{
		"photo/2024/Wien/a.jpg": false, "photo/2024/Wien/sub/b.jpg": false, "photo/2024/Wien": true,
		"photo/2024/c_1.mp4": true, "photo/2024 old/d.jpg": true,
	})
	if size := nas.spaceOf("photo/2024").Size; size != 40 {
		t.Errorf("size = %d", size)
	}
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 2, 0)
	nas.expectFiles(map[string]bool{"photo/2024/Wien/a.jpg": true, "photo/2024/Wien/sub/b.jpg": true})
}
