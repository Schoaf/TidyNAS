package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	upload  = "photo/Upload"
	holiday = "photo/Urlaub Kroatien"
)

// writeHoliday creates three photos in two folders, and two that are only in the upload folder.
func (n *testNAS) writeHoliday() {
	n.t.Helper()
	for _, name := range []string{"1.jpg", "2.jpg", "3.jpg"} {
		n.write(upload+"/"+name, "content of "+name)
		n.write(holiday+"/"+name, "content of "+name)
	}
	n.write(upload+"/4.jpg", "four")
	n.write(upload+"/5.jpg", "five5")
	n.write(upload+"/.DS_Store", "system")
	n.scan()
}

func (n *testNAS) clusters() clusterPage {
	n.t.Helper()
	page, err := n.groups.clusters(groupQuery{Limit: 50})
	if err != nil {
		n.t.Fatal(err)
	}
	return page
}

func TestClusters(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeHoliday()
	nas.write(upload+"/sub/extra.jpg", "only in the subfolder")
	nas.write("photo/one.mov", "a single big duplicate, larger than all the others together")
	nas.write("photo/other/one.mov", "a single big duplicate, larger than all the others together")
	nas.scan()
	page := nas.clusters()
	if page.Total != 2 || page.Groups != 4 || len(page.Clusters) != 2 {
		t.Fatalf("page = %+v", page)
	}
	found := page.Clusters[1]
	if len(found.Groups) != 3 || len(found.Folders) != 2 || found.KeepReason != "already sorted into a folder" {
		t.Fatalf("cluster = %+v", found)
	}
	keep, other := found.Folders[0], found.Folders[1]
	if keep.Path != nas.path(holiday) || keep.FileCount != 3 || keep.Contents != 3 || keep.OnlyHereCount != 0 {
		t.Errorf("folder to keep = %+v", keep)
	}
	if other.FileCount != 5 || other.Contents != 6 || other.OnlyHereCount != 2 || len(other.OnlyHere) != 2 || other.OnlyHere[0].Path != nas.path(upload+"/4.jpg") {
		t.Errorf("other folder = %+v", other)
	}
	expectStatus(t, send(t, nas.handler(), http.MethodGet, "/api/clusters?type=photo", ""), http.StatusOK)
}

func TestMoveMissingFilesAndUndo(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeHoliday()
	nas.write(holiday+"/5.jpg", "another photo with this name")
	nas.scan()
	found := nas.clusters().Clusters[0]
	request := cleanupRequest{}
	for _, group := range found.Groups {
		request.Groups = append(request.Groups, groupCleanup{Hash: group.Hash, Remove: []string{group.Files[1].Path}})
	}
	for _, name := range []string{"/4.jpg", "/5.jpg"} {
		request.Moves = append(request.Moves, moveRequest{nas.ref(upload + name), nas.path(holiday)})
	}
	batch := nas.cleaner.clean(request)
	nas.expectResult(batch, 3, 0)
	if moved := nas.result(batch).Moved; moved != 2 {
		t.Errorf("moved = %d", moved)
	}
	nas.expectFiles(map[string]bool{
		holiday + "/1.jpg": true, holiday + "/4.jpg": true, holiday + "/5.jpg": true, holiday + "/5-2.jpg": true,
		upload + "/1.jpg": false, upload + "/4.jpg": false, upload + "/5.jpg": false,
	})
	nas.expectGroups()

	undo := nas.cleaner.restore(quarantineFilter{Batch: batch}, true)
	nas.expectResult(undo, 3, 0)
	if moved := nas.result(undo).Moved; moved != 2 {
		t.Errorf("moved back = %d", moved)
	}
	nas.expectFiles(map[string]bool{
		holiday + "/4.jpg": false, holiday + "/5.jpg": true, holiday + "/5-2.jpg": false,
		upload + "/1.jpg": true, upload + "/4.jpg": true, upload + "/5.jpg": true,
	})
	if content, _ := os.ReadFile(nas.path(upload + "/5.jpg")); string(content) != "five5" {
		t.Errorf("content = %q", content)
	}
}

func TestUndoOnlyMoves(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeHoliday()
	batch := nas.cleaner.clean(cleanupRequest{Moves: []moveRequest{{nas.ref(upload + "/4.jpg"), nas.path(holiday)}}})
	nas.expectResult(batch, 0, 0)
	nas.expectFiles(map[string]bool{holiday + "/4.jpg": true})
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 0, 0)
	nas.expectFiles(map[string]bool{holiday + "/4.jpg": false, upload + "/4.jpg": true})
}

func TestRefusedMoves(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeHoliday()
	outside := t.TempDir()
	if err := os.Symlink(outside, nas.path("photo/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nas.path("photo/@eaDir"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := nas.ref(upload + "/4.jpg")
	for _, folder := range []string{outside, nas.path("photo/missing"), nas.path("photo/link"), nas.path("photo/@eaDir"), nas.path("photo/../.."), nas.path(upload + "/5.jpg")} {
		nas.expectResult(nas.cleaner.clean(cleanupRequest{Moves: []moveRequest{{file, folder}}}), 0, 1)
	}
	nas.write(upload+"/4.jpg", "changed since the scan")
	nas.expectResult(nas.cleaner.clean(cleanupRequest{Moves: []moveRequest{{file, nas.path(holiday)}}}), 0, 1)
	nas.expectFiles(map[string]bool{upload + "/4.jpg": true, holiday + "/4.jpg": false})
}

// Between shared folders a rename is not possible, so the file is copied.
func TestCopyAndRemove(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeHoliday()
	ref := nas.ref(upload + "/4.jpg")
	file, err := nas.store.file(ref)
	if err != nil {
		t.Fatal(err)
	}
	target, part := nas.path(holiday+"/4.jpg"), nas.path(holiday+"/"+partPrefix+"x")

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if copyAndRemove(cancelled, file.foundFile, target, part) == nil {
		t.Error("a cancelled copy should fail")
	}
	taken := nas.path(holiday + "/1.jpg")
	if copyAndRemove(context.Background(), file.foundFile, taken, part) == nil {
		t.Error("an existing file should not be replaced")
	}
	nas.expectFiles(map[string]bool{upload + "/4.jpg": true, holiday + "/4.jpg": false, holiday + "/" + partPrefix + "x": false})

	if err := copyAndRemove(context.Background(), file.foundFile, target, part); err != nil {
		t.Fatal(err)
	}
	nas.expectFiles(map[string]bool{upload + "/4.jpg": false, holiday + "/4.jpg": true, holiday + "/" + partPrefix + "x": false})
	if copied := nas.ref(holiday + "/4.jpg"); copied.Version != ref.Version {
		t.Errorf("size or date changed: %s, want %s", copied.Version, ref.Version)
	}
	if content, _ := os.ReadFile(taken); !strings.HasSuffix(string(content), "1.jpg") {
		t.Errorf("content = %q", content)
	}
}

func TestRecoverMoves(t *testing.T) {
	nas := newTestNAS(t)
	nas.writeHoliday()
	part := holiday + "/" + partPrefix + "x"
	nas.write(part, "half a fi")
	if _, err := nas.store.Exec(`INSERT INTO moves (batch, source, target, part, size, mtime, hash, is_settled) VALUES ('x', ?, ?, ?, 4, 0, '', 0)`,
		nas.path(upload+"/4.jpg"), nas.path(holiday+"/4.jpg"), nas.path(part)); err != nil {
		t.Fatal(err)
	}
	if err := nas.cleaner.recover(); err != nil {
		t.Fatal(err)
	}
	nas.expectFiles(map[string]bool{part: false, upload + "/4.jpg": true, filepath.Join(holiday, "4.jpg"): false})
	if items, err := nas.store.moved("1"); err != nil || len(items) != 0 {
		t.Errorf("moves = %v, %v", items, err)
	}
}
