package main

import (
	"fmt"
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
	nas.scan()
	nas.expectGroups("home/Projects/one/lib/x.js home/Projects/two/lib/x.js", "home/app/node_modules/y.js home/web/node_modules/y.js",
		"home/photo/a.jpg home/photo/b.jpg")

	handler := nas.handler()
	for _, body := range []string{
		`{"paths":["home/Projects"]}`,
		fmt.Sprintf(`{"paths":[%q]}`, nas.path("home/missing")),
		fmt.Sprintf(`{"paths":[%q]}`, nas.path("home")),
		`{"names":["a/b"]}`,
	} {
		expectStatus(t, send(t, handler, "PUT", "/api/skipped", body), 400)
	}
	body := fmt.Sprintf(`{"paths":[%q, %q, ""],"names":[" node_modules ", "node_modules"]}`, nas.path("home/Projects")+"/", nas.path("home/Projects/one"))
	expectStatus(t, send(t, handler, "PUT", "/api/skipped", body), 200)
	settings, err := nas.store.skipped()
	if err != nil || len(settings.Paths) != 1 || settings.Paths[0] != nas.path("home/Projects") || len(settings.Names) != 1 || settings.Names[0] != "node_modules" {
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
	nas.expectGroups("home/Projects/one/lib/x.js home/Projects/two/lib/x.js", "home/app/node_modules/y.js home/web/node_modules/y.js",
		"home/photo/a.jpg home/photo/b.jpg")
}
