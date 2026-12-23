package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestEmptyFolders(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/full/a.jpg", "content")
	nas.write("photo/full/empty/.DS_Store", "x")
	nas.write("photo/old/2019/Thumbs.db", "x")
	nas.write("photo/old/2019/@eaDir/a.jpg/SYNOPHOTO_THUMB_S.jpg", "x")
	nas.write("photo/old/2020/._a.jpg", "x")
	nas.write("photo/named/empty.txt", "")
	for _, folder := range []string{"photo/bare", "photo/old/2021/deep"} {
		if err := os.MkdirAll(nas.path(folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	nas.scan()
	names := func(below string) string {
		t.Helper()
		folders, err := nas.store.emptyFolders(below)
		if err != nil {
			t.Fatal(err)
		}
		list := []string{}
		for _, folder := range folders {
			list = append(list, strings.TrimPrefix(folder.Path, nas.path("photo")+"/"))
		}
		return strings.Join(list, " ")
	}
	// What is left in them is told by kind.
	folders, err := nas.store.emptyFolders(nas.path("photo/old"))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(folders[0].Leftovers, folders[1].Leftovers, folders[2].Leftovers, folders[2].Folders); got != "map[@eaDir:1 Thumbs.db:1] map[._*:1] map[] 1" {
		t.Errorf("contents = %s", got)
	}
	// The empty file has a name that may matter, so its folder is not empty.
	if got := names(""); got != "bare full/empty old" {
		t.Errorf("empty folders = %q", got)
	}
	if got := names(nas.path("photo/old")); got != "old/2019 old/2020 old/2021" {
		t.Errorf("below old = %q", got)
	}

	// Moving the last file away makes a folder empty without a new scan.
	nas.expectResult(nas.cleaner.clean(cleanupRequest{Photos: []fileRef{nas.ref("photo/full/a.jpg")}}), 1, 0)
	if got := names(""); got != "bare full old" {
		t.Errorf("after the cleanup = %q", got)
	}

	// A new file since the scan keeps the folder.
	nas.write("photo/bare/new.jpg", "new")
	if got := names(""); got != "full old" {
		t.Errorf("with a new file = %q", got)
	}

	paths, _ := json.Marshal([]string{nas.path("photo/old"), nas.path("photo/bare"), nas.path("photo")})
	handler := nas.handler()
	response := send(t, handler, "POST", "/api/empty-folders/remove", string(paths))
	expectStatus(t, response, 200)
	var result cleanupResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Done != 1 || len(result.Failed) != 2 {
		t.Errorf("result = %+v", result)
	}
	if _, err := os.Stat(nas.path("photo/old")); !os.IsNotExist(err) {
		t.Errorf("old is still there: %v", err)
	}
	if got := names(""); got != "full" {
		t.Errorf("after removing = %q", got)
	}
	var leftovers int
	if err := nas.store.QueryRow("SELECT count(*) FROM files WHERE path LIKE '%Thumbs.db'").Scan(&leftovers); err != nil || leftovers != 0 {
		t.Errorf("leftovers in the index: %d, %v", leftovers, err)
	}
	expectStatus(t, send(t, handler, "POST", "/api/empty-folders/"+result.Batch+"/restore", ""), 200)
	if info, err := os.Stat(nas.path("photo/old/2021/deep")); err != nil || !info.IsDir() {
		t.Errorf("old was not made again: %v", err)
	}
	if got := names(""); got != "full old" {
		t.Errorf("after undo = %q", got)
	}
}
