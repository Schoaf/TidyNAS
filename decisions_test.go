package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestKeptGroupReturnsOnlyWithNewCopy(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("backup/a.jpg", "same")
	nas.scan()
	handler := nas.handler()
	groups, err := nas.groups.all()
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/groups/" + groups[0].Hash + "/keep"
	expectStatus(t, send(t, handler, "PUT", path, ""), 200)
	nas.expectGroups()

	if err := os.Rename(nas.path("photo/a.jpg"), nas.path("photo/renamed.jpg")); err != nil {
		t.Fatal(err)
	}
	nas.scan()
	nas.expectGroups()

	nas.write("photo/third.jpg", "same")
	nas.scan()
	nas.expectGroups("photo/renamed.jpg photo/third.jpg backup/a.jpg")
	groups, err = nas.groups.all()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range groups[0].Files {
		if want := !strings.HasSuffix(file.Path, "backup/a.jpg"); file.IsNew != want {
			t.Errorf("%s: isNew = %v, want %v", file.Path, file.IsNew, want)
		}
	}

	if err := os.Remove(nas.path("photo/third.jpg")); err != nil {
		t.Fatal(err)
	}
	nas.scan()
	nas.expectGroups()
	expectStatus(t, send(t, handler, "DELETE", path, ""), 200)
	nas.expectGroups("photo/renamed.jpg backup/a.jpg")
	expectStatus(t, send(t, handler, "PUT", "/api/groups/unknown/keep", ""), 404)
}

func TestFolderRules(t *testing.T) {
	rules := []folderRule{{First: "/v/backup", Second: "/v/photo"}, {First: "/v/frame", Second: "/v/frame"}}
	tests := []struct {
		paths string
		want  bool
	}{
		{"/v/photo/a /v/backup/a", true},
		{"/v/photo/a /v/photo/b /v/backup/a", false},
		{"/v/photo/a /v/photos/a", false},
		{"/v/frame/a /v/frame/b /v/frame/x/c", true},
		{"/v/frame/a /v/photo/a", false},
		{"/v/other/a /v/other/b", false},
	}
	for _, test := range tests {
		files := []groupFile{}
		for path := range strings.FieldsSeq(test.paths) {
			files = append(files, groupFile{fileRef: fileRef{Path: path}})
		}
		if got := isCoveredByRules(files, rules); got != test.want {
			t.Errorf("%s: covered = %v, want %v", test.paths, got, test.want)
		}
	}
}

func TestRuleHandlers(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/a.jpg", "same")
	nas.write("backup/a.jpg", "same")
	nas.write("photo/b.jpg", "other")
	nas.write("photo/c.jpg", "other")
	nas.scan()
	handler := nas.handler()
	hashes := fmt.Sprintf(`[%q, %q]`, nas.hashOf("photo/a.jpg"), nas.hashOf("photo/b.jpg"))
	if response := send(t, handler, "POST", "/api/groups/open", hashes); !strings.Contains(response.Body.String(), nas.hashOf("photo/a.jpg")) {
		t.Errorf("open groups = %s", response.Body.String())
	}
	expectStatus(t, send(t, handler, "POST", "/api/rules", `{"first":"photo","second":""}`), 400)
	missing := fmt.Sprintf(`{"first":%q,"second":%q}`, nas.path("photo"), "/photo")
	expectStatus(t, send(t, handler, "POST", "/api/rules", missing), 400)
	body := fmt.Sprintf(`{"first":%q,"second":%q}`, nas.path("photo")+"/", nas.path("backup"))
	expectStatus(t, send(t, handler, "POST", "/api/rules", body), 200)
	nas.expectGroups("photo/b.jpg photo/c.jpg")
	// Only the group between the two folders is settled.
	if open, err := nas.groups.open([]string{nas.hashOf("photo/a.jpg"), nas.hashOf("photo/b.jpg")}, nil); err != nil || len(open) != 1 || open[0] != nas.hashOf("photo/b.jpg") {
		t.Errorf("open = %v, %v", open, err)
	}
	rules, err := nas.store.folderRules()
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules = %v, %v", rules, err)
	}
	expectStatus(t, send(t, handler, "GET", "/api/decisions", ""), 200)
	// A changed rule applies to other folders.
	changed := fmt.Sprintf(`{"first":%q,"second":%q}`, nas.path("photo"), nas.path("photo"))
	expectStatus(t, send(t, handler, "PUT", fmt.Sprintf("/api/rules/%d", rules[0].ID), changed), 200)
	nas.expectGroups("photo/a.jpg backup/a.jpg")
	expectStatus(t, send(t, handler, "PUT", "/api/rules/999", changed), 404)
	expectStatus(t, send(t, handler, "PUT", fmt.Sprintf("/api/rules/%d", rules[0].ID), body), 200)
	expectStatus(t, send(t, handler, "DELETE", fmt.Sprintf("/api/rules/%d", rules[0].ID), ""), 200)
	nas.expectGroups("photo/b.jpg photo/c.jpg", "photo/a.jpg backup/a.jpg")
}
