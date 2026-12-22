package main

import (
	"fmt"
	"os"
	"testing"
)

func TestSkippedFolders(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("home/Projects/one/lib/x.js", "library")
	nas.write("home/Projects/two/lib/x.js", "library")
	nas.write("home/app/node_modules/y.js", "module")
	nas.write("home/web/node_modules/y.js", "module")
	nas.write("home/photo/a.jpg", "same")
	nas.write("home/photo/b.jpg", "same")
	nas.write("home/photo/.DS_Store", "finder")
	nas.write("home/app/.DS_Store", "finder")
	nas.scan()
	nas.expectGroups("home/Projects/one/lib/x.js home/Projects/two/lib/x.js", "home/app/.DS_Store home/photo/.DS_Store", "home/app/node_modules/y.js home/web/node_modules/y.js",
		"home/photo/a.jpg home/photo/b.jpg")

	handler := nas.handler()
	for _, body := range []string{
		`{"paths":["home/Projects"]}`,
		fmt.Sprintf(`{"paths":[%q]}`, nas.path("home/missing")),
		fmt.Sprintf(`{"paths":[%q]}`, nas.path("home")),
		`{"names":["a/b"]}`,
		`{"files":[".."]}`,
	} {
		expectStatus(t, send(t, handler, "PUT", "/api/skipped", body), 400)
	}
	body := fmt.Sprintf(`{"paths":[%q, %q, ""],"names":[" node_modules ", "node_modules"],"files":[".DS_Store"]}`, nas.path("home/Projects")+"/", nas.path("home/Projects/one"))
	expectStatus(t, send(t, handler, "PUT", "/api/skipped", body), 200)
	settings, err := nas.store.skipped()
	if err != nil || len(settings.Paths) != 1 || settings.Paths[0] != nas.path("home/Projects") || len(settings.Names) != 1 || settings.Names[0] != "node_modules" || len(settings.Files) != 1 {
		t.Fatalf("skipped = %+v, %v", settings, err)
	}
	// Right away, and after the next scan.
	nas.expectGroups("home/photo/a.jpg home/photo/b.jpg")
	nas.scan()
	nas.expectGroups("home/photo/a.jpg home/photo/b.jpg")
	var count int
	if err := nas.store.QueryRow("SELECT count(*) FROM files").Scan(&count); err != nil || count != 2 {
		t.Errorf("%d files in the index, %v", count, err)
	}

	expectStatus(t, send(t, handler, "PUT", "/api/skipped", `{}`), 200)
	nas.scan()
	nas.expectGroups("home/Projects/one/lib/x.js home/Projects/two/lib/x.js", "home/app/.DS_Store home/photo/.DS_Store", "home/app/node_modules/y.js home/web/node_modules/y.js",
		"home/photo/a.jpg home/photo/b.jpg")
}

func TestProjectsAreNotListed(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("home/one/package.json", `{"name": "one"}`)
	nas.write("home/one/src/lib.js", "library")
	nas.write("home/two/.git/HEAD", "ref: refs/heads/main")
	nas.write("home/two/deep/lib.js", "library")
	nas.write("home/two/deep/copy.txt", "also outside")
	nas.write("home/Downloads/copy.txt", "also outside")
	nas.scan()
	nas.expectGroups("home/two/deep/copy.txt home/Downloads/copy.txt")
	settings, err := nas.store.skippedWithProjects()
	if err != nil || settings.Projects != 2 || len(settings.Libraries) == 0 {
		t.Fatalf("skipped = %+v, %v", settings, err)
	}

	handler := nas.handler()
	expectStatus(t, send(t, handler, "PUT", "/api/skipped", `{"areProjectsShown": true}`), 200)
	nas.expectGroups("home/two/deep/copy.txt home/Downloads/copy.txt", "home/two/deep/lib.js home/one/src/lib.js")

	// A project that is no project any more is listed again after the next scan.
	expectStatus(t, send(t, handler, "PUT", "/api/skipped", `{}`), 200)
	if err := os.Remove(nas.path("home/one/package.json")); err != nil {
		t.Fatal(err)
	}
	nas.scan()
	nas.expectGroups("home/two/deep/copy.txt home/Downloads/copy.txt", "home/two/deep/lib.js home/one/src/lib.js")
}

func TestSkippedPatterns(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("home/a/report.doc.backup", "old")
	nas.write("home/b/report.doc.backup", "old")
	nas.write("home/a/[draft].txt", "same")
	nas.write("home/b/[draft].txt", "same")
	nas.write("home/a/cache-1/x.bin", "cache")
	nas.write("home/b/cache-2/x.bin", "cache")
	nas.scan()
	nas.expectGroups("home/a/cache-1/x.bin home/b/cache-2/x.bin", "home/a/[draft].txt home/b/[draft].txt",
		"home/a/report.doc.backup home/b/report.doc.backup")

	handler := nas.handler()
	for _, body := range []string{`{"files":["*"]}`, `{"names":["*.*"]}`} {
		expectStatus(t, send(t, handler, "PUT", "/api/skipped", body), 400)
	}
	expectStatus(t, send(t, handler, "PUT", "/api/skipped", `{"files":["*.backup"],"names":["cache-?"]}`), 200)
	nas.expectGroups("home/a/[draft].txt home/b/[draft].txt")
	nas.scan()
	nas.expectGroups("home/a/[draft].txt home/b/[draft].txt")

	// Brackets are part of the name.
	expectStatus(t, send(t, handler, "PUT", "/api/skipped", `{"files":["[draft]*"]}`), 200)
	nas.scan()
	nas.expectGroups("home/a/cache-1/x.bin home/b/cache-2/x.bin", "home/a/report.doc.backup home/b/report.doc.backup")
}
