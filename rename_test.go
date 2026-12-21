package main

import (
	"os"
	"testing"
)

func TestRenameFolder(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/old/b.jpg", "same")
	nas.write("photo/old/sub/c.jpg", "other")
	nas.write("photo/taken/x.txt", "x")
	nas.scan()
	if _, err := nas.store.Exec("INSERT INTO kept_groups (hash, size, paths, created) VALUES ('h', 1, ?, 0)",
		`["`+nas.path("photo/old/b.jpg")+`","`+nas.path("photo/a.jpg")+`"]`); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"", "a/b", "..", "@eaDir", "#recycle", " x", "taken"} {
		if _, err := nas.renameFolder(nas.path("photo/old"), name); err == nil {
			t.Errorf("name %q was accepted", name)
		}
	}
	if _, err := nas.renameFolder(nas.path("photo"), "fotos"); err == nil {
		t.Error("a share was renamed")
	}

	path, err := nas.renameFolder(nas.path("photo/old"), "Urlaub 2019")
	if err != nil || path != nas.path("photo/Urlaub 2019") {
		t.Fatalf("rename = %q, %v", path, err)
	}
	nas.expectFiles(map[string]bool{"photo/old": false, "photo/Urlaub 2019/b.jpg": true, "photo/Urlaub 2019/sub/c.jpg": true})
	nas.expectGroups("photo/Urlaub 2019/b.jpg photo/a.jpg")
	var paths string
	if err := nas.store.QueryRow("SELECT paths FROM kept_groups").Scan(&paths); err != nil || paths != `["`+nas.path("photo/Urlaub 2019/b.jpg")+`","`+nas.path("photo/a.jpg")+`"]` {
		t.Errorf("kept paths = %s, %v", paths, err)
	}
	var count int
	if err := nas.store.QueryRow("SELECT count(*) FROM files WHERE path LIKE '%/old/%'").Scan(&count); err != nil || count != 0 {
		t.Errorf("%d old paths left, %v", count, err)
	}
	// Nothing changes for the scan.
	nas.scan()
	nas.expectGroups("photo/Urlaub 2019/b.jpg photo/a.jpg")
	if _, err := os.Stat(nas.path("photo/taken/x.txt")); err != nil {
		t.Error(err)
	}
}
