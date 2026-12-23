package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (n *testNAS) exists(name string) bool {
	_, err := os.Lstat(n.path(name))
	return err == nil
}

func (n *testNAS) expectFiles(want map[string]bool) {
	n.t.Helper()
	for name, isExpected := range want {
		if n.exists(name) != isExpected {
			n.t.Errorf("%s: exists = %v, want %v", name, !isExpected, isExpected)
		}
	}
}

func (n *testNAS) result(batch string) cleanupResult {
	n.t.Helper()
	for range 500 {
		for _, result := range n.cleaner.status().Results {
			if result.Batch == batch {
				return result
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	n.t.Fatal("the job did not finish")
	return cleanupResult{}
}

func (n *testNAS) expectResult(batch string, done, failed int) {
	n.t.Helper()
	if result := n.result(batch); result.Done != done || len(result.Failed) != failed {
		n.t.Errorf("result = %+v, want %d done and %d failed", result, done, failed)
	}
}

func (n *testNAS) hashOf(name string) string {
	n.t.Helper()
	var hash string
	if err := n.store.QueryRow("SELECT hash FROM files WHERE path = ?", n.path(name)).Scan(&hash); err != nil || hash == "" {
		n.t.Fatalf("no hash for %s: %v", name, err)
	}
	return hash
}

func (n *testNAS) removeCopies(allowNone bool, names ...string) string {
	n.t.Helper()
	group := groupCleanup{Hash: n.hashOf(names[0]), AllowNone: allowNone}
	for _, name := range names {
		group.Remove = append(group.Remove, n.path(name))
	}
	return n.cleaner.clean(cleanupRequest{Groups: []groupCleanup{group}})
}

func (n *testNAS) ref(name string) fileRef {
	n.t.Helper()
	info, err := os.Stat(n.path(name))
	if err != nil {
		n.t.Fatal(err)
	}
	return fileRef{n.path(name), foundFile{size: info.Size(), mtime: info.ModTime().UnixNano()}.version()}
}

func TestRemoveAndUndo(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/sub/b.jpg", "same")
	nas.scan()
	batch := nas.removeCopies(false, "photo/sub/b.jpg")
	nas.expectResult(batch, 1, 0)
	nas.expectFiles(map[string]bool{"photo/a.jpg": true, "photo/sub/b.jpg": false, "photo/" + quarantineFolder + "/" + batch + "/sub/b.jpg": true})
	nas.expectGroups()
	if items, err := nas.store.quarantined(quarantineFilter{Batch: batch}); err != nil || len(items) != 1 || items[0].Kept != nas.path("photo/a.jpg") {
		t.Errorf("quarantined = %+v, %v, want it kept in favor of a.jpg", items, err)
	}
	nas.scan() // the quarantine itself is not scanned
	nas.expectGroups()

	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 1, 0)
	nas.expectFiles(map[string]bool{"photo/sub/b.jpg": true, "photo/" + quarantineFolder: false})
	nas.expectGroups("photo/sub/b.jpg photo/a.jpg")
}

func TestLastCopyIsProtected(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	nas.scan()
	nas.expectResult(nas.removeCopies(false, "photo/a.jpg", "photo/b.jpg"), 0, 2)

	// The copy that should stay was changed or is gone.
	nas.write("photo/a.jpg", "diff")
	nas.expectResult(nas.removeCopies(false, "photo/b.jpg"), 0, 1)
	if err := os.Remove(nas.path("photo/a.jpg")); err != nil {
		t.Fatal(err)
	}
	nas.expectResult(nas.removeCopies(false, "photo/b.jpg"), 0, 1)
	nas.expectFiles(map[string]bool{"photo/b.jpg": true})
}

func TestChangedContentWithOldTimeIsProtected(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	nas.scan()
	info, err := os.Stat(nas.path("photo/b.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	nas.write("photo/b.jpg", "diff")
	if err := os.Chtimes(nas.path("photo/b.jpg"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	nas.expectResult(nas.removeCopies(false, "photo/b.jpg"), 0, 1)
	nas.expectFiles(map[string]bool{"photo/b.jpg": true})
}

func TestSameFileUnderTwoPathsIsProtected(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	nas.scan()
	if err := os.Remove(nas.path("photo/b.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(nas.path("photo/a.jpg"), nas.path("photo/b.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := nas.store.Exec("UPDATE files SET mtime = (SELECT mtime FROM files WHERE path = ?)", nas.path("photo/a.jpg")); err != nil {
		t.Fatal(err)
	}
	nas.expectResult(nas.removeCopies(false, "photo/b.jpg"), 0, 1)
	nas.expectFiles(map[string]bool{"photo/a.jpg": true, "photo/b.jpg": true})
}

func TestRemoveAllCopiesWhenConfirmed(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("video/b.jpg", "same")
	nas.scan()
	nas.expectResult(nas.removeCopies(true, "photo/a.jpg", "video/b.jpg"), 2, 0)
	nas.expectFiles(map[string]bool{"photo/a.jpg": false, "video/b.jpg": false})
}

func TestSeveralKeptCopiesAreRemembered(t *testing.T) {
	nas := newTestNAS(t)
	for _, name := range []string{"photo/a.jpg", "photo/b.jpg", "photo/c.jpg"} {
		nas.write(name, "same")
	}
	nas.scan()
	batch := nas.removeCopies(false, "photo/c.jpg")
	nas.expectResult(batch, 1, 0)
	nas.expectGroups()
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 1, 0)
	if groups := nas.groupNames(); len(groups) != 1 {
		t.Errorf("groups after undo = %q", groups)
	}
}

func TestRestoreNeverReplacesFiles(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	nas.scan()
	batch := nas.removeCopies(false, "photo/b.jpg")
	nas.expectResult(batch, 1, 0)
	nas.write("photo/b.jpg", "new file")
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, false), 0, 1)
	if data, _ := os.ReadFile(nas.path("photo/b.jpg")); string(data) != "new file" {
		t.Errorf("the new file was replaced by %q", data)
	}
	if items, _ := nas.store.quarantined(quarantineFilter{}); len(items) != 1 {
		t.Errorf("quarantine = %+v", items)
	}
}

func TestReviewFolder(t *testing.T) {
	nas := newTestNAS(t)
	for _, name := range []string{"photo/a/1.jpg", "photo/a/2.jpg", "photo/a/3.jpg", "photo/ab/4.jpg", "photo/a/text.txt"} {
		nas.write(name, name)
	}
	nas.scan()
	expectPhotos := func(want string) {
		t.Helper()
		page, err := nas.store.photoPage(nas.path("photo/a"), nil, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, photo := range page.Photos {
			names = append(names, filepath.Base(photo.Path))
		}
		if got := strings.Join(names, " "); got != want || page.Total != len(names) {
			t.Errorf("photos = %q (%d), want %q", got, page.Total, want)
		}
	}
	expectPhotos("1.jpg 2.jpg 3.jpg")
	if folders, err := nas.store.photoFolders(); err != nil || len(folders) != 3 {
		t.Errorf("folders = %q, %v", folders, err)
	}

	stale := nas.ref("photo/a/3.jpg")
	stale.Version = "1-1"
	batch := nas.cleaner.clean(cleanupRequest{Photos: []fileRef{nas.ref("photo/a/1.jpg"), stale}, Keep: []fileRef{nas.ref("photo/a/2.jpg")}})
	nas.expectResult(batch, 1, 1)
	expectPhotos("3.jpg")
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 1, 0)
	expectPhotos("1.jpg 2.jpg 3.jpg")

	batch = nas.cleaner.clean(cleanupRequest{Photos: []fileRef{nas.ref("photo/a/1.jpg")}})
	nas.expectResult(batch, 1, 0)
	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, false), 1, 0)
	expectPhotos("2.jpg 3.jpg")
}

func TestDeleteForever(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/b.jpg", "same")
	nas.scan()
	handler := nas.handler()
	body, _ := json.Marshal(cleanupRequest{Groups: []groupCleanup{{Hash: nas.hashOf("photo/a.jpg"), Remove: []string{nas.path("photo/b.jpg")}}}})
	response := send(t, handler, "POST", "/api/cleanup", string(body))
	expectStatus(t, response, 200)
	var started struct{ Batch string }
	if err := json.Unmarshal(response.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	nas.expectResult(started.Batch, 1, 0)

	expectStatus(t, send(t, handler, "POST", "/api/quarantine/delete", `{}`), 400)
	expectStatus(t, send(t, handler, "POST", "/api/quarantine/restore", `{}`), 400)
	nas.expectResult(nas.cleaner.deleteForever(quarantineFilter{Batch: "other"}), 0, 0)
	// DSM makes thumbnails in the quarantine too, and earlier versions left empty folders behind.
	batches, _ := filepath.Glob(nas.path("photo/" + quarantineFolder + "/*"))
	nas.write(strings.TrimPrefix(batches[0], nas.path("")+"/")+"/@eaDir/b.jpg/SYNOPHOTO_THUMB_S.jpg", "x")
	if err := os.MkdirAll(nas.path("photo/"+quarantineFolder+"/old/2019/deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A shared folder without access to TidyNAS is not looked into.
	if err := os.Mkdir(nas.path("download"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(nas.path("download"), 0o755) })
	response = send(t, handler, "POST", "/api/quarantine/delete", `{"batch":"`+started.Batch+`"}`)
	expectStatus(t, response, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	nas.expectResult(started.Batch, 1, 0)
	nas.expectFiles(map[string]bool{"photo/a.jpg": true, "photo/b.jpg": false, "photo/" + quarantineFolder: false})
}

func TestRecoverAfterCrash(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/not-moved.jpg", "1")
	nas.write("photo/"+quarantineFolder+"/x/moved.jpg", "2")
	for _, name := range []string{"not-moved.jpg", "moved.jpg", "volume-missing.jpg"} {
		if _, err := nas.store.Exec(`INSERT INTO quarantine (batch, original, stored, size, mtime, hash, moved, is_settled) VALUES ('x', ?, ?, 1, 1, '', 1, 0)`,
			nas.path("photo/"+name), nas.path("photo/"+quarantineFolder+"/x/"+name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := nas.cleaner.recover(); err != nil {
		t.Fatal(err)
	}
	items, err := nas.store.quarantined(quarantineFilter{})
	if err != nil || len(items) != 2 || !items[0].settled || items[1].settled {
		t.Errorf("after recovery: %+v, %v", items, err)
	}
}

func TestNoCleanupWhileScanning(t *testing.T) {
	nas := newTestNAS(t)
	handler := nas.handler()
	nas.scanner.update(func(state *scanState) { state.IsRunning, state.Phase = true, "files" })
	expectStatus(t, send(t, handler, "POST", "/api/cleanup", `{}`), 400)
	nas.scanner.update(func(state *scanState) { state.IsRunning = false })
	expectStatus(t, send(t, handler, "POST", "/api/cleanup", `{}`), 200)
}

func TestRemoveEmptiedFolder(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("photo/copy/a.jpg", "same")
	nas.write("photo/copy/.DS_Store", "x")
	nas.write("photo/b.jpg", "other")
	nas.write("photo/mixed/b.jpg", "other")
	nas.write("photo/mixed/own.txt", "only here")
	nas.scan()
	group := func(name string) groupCleanup {
		return groupCleanup{Hash: nas.hashOf(name), Remove: []string{nas.path(name)}}
	}
	batch := nas.cleaner.clean(cleanupRequest{
		Groups:       []groupCleanup{group("photo/copy/a.jpg"), group("photo/mixed/b.jpg")},
		EmptyFolders: []string{nas.path("photo/copy"), nas.path("photo/mixed")},
	})
	result := nas.result(batch)
	if result.Done != 2 || len(result.Failed) != 0 {
		t.Errorf("result = %+v, want 2 done and the mixed folder kept", result)
	}
	nas.expectFiles(map[string]bool{"photo/copy": false, "photo/mixed/own.txt": true, "photo/mixed/b.jpg": false})

	nas.expectResult(nas.cleaner.restore(quarantineFilter{Batch: batch}, true), 2, 0)
	nas.expectFiles(map[string]bool{"photo/copy/a.jpg": true, "photo/mixed/b.jpg": true})
}
