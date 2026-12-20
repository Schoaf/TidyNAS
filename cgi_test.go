package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestBridge starts the service and a stand-in for DSM. Its session cookies are "id=<user>".
func newTestBridge(t *testing.T, a *app) *bridge {
	t.Helper()
	folder, err := os.MkdirTemp("/tmp", "tidynas") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	b := &bridge{
		socket: filepath.Join(folder, "socket"), loginCGI: filepath.Join(folder, "login.cgi"),
		authCGI: filepath.Join(folder, "authenticate.cgi"), groupFile: filepath.Join(folder, "group"),
	}
	for path, content := range map[string]string{
		b.loginCGI: "#!/bin/sh\necho '{\"SynoToken\":\"good\"}'\n",
		b.authCGI: "#!/bin/sh\necho asked >> " + folder + "/asked\n" +
			"[ \"$QUERY_STRING\" = SynoToken=good ] && [ \"$HTTP_X_SYNO_TOKEN\" = good ] && echo \"${HTTP_COOKIE#id=}\"\nexit 0\n",
		b.groupFile: "users:x:100:\nadministrators:x:101:admin,Anna\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := listen(b.socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: a.handler()}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return b
}

func call(t *testing.T, b *bridge, environment cgiEnvironment, body string) (int, string) {
	t.Helper()
	environment["CONTENT_LENGTH"] = fmt.Sprint(len(body))
	var output bytes.Buffer
	if err := b.serve(environment, strings.NewReader(body), &output); err != nil {
		t.Fatal(err)
	}
	headers, content, _ := strings.Cut(output.String(), "\r\n\r\n")
	if !strings.Contains(headers, "Status: 200 OK") {
		t.Errorf("headers = %q", headers)
	}
	if strings.Contains(headers, "image/jpeg") {
		return 200, content
	}
	var answer struct {
		Status int
		Data   json.RawMessage
	}
	if err := json.Unmarshal([]byte(content), &answer); err != nil {
		t.Fatalf("%v: %s", err, content)
	}
	return answer.Status, string(answer.Data)
}

func pageRequest(cookie, token, query string) cgiEnvironment {
	return cgiEnvironment{"REQUEST_METHOD": "POST", "HTTP_X_TIDYNAS": "1", "HTTP_COOKIE": cookie, "HTTP_X_SYNO_TOKEN": token, "QUERY_STRING": query}
}

func TestBridgeLetsOnlyAdministratorsIn(t *testing.T) {
	b := newTestBridge(t, newTestApp(t, t.TempDir()))
	withoutHeader := pageRequest("id=anna", "good", "route=session&method=GET")
	delete(withoutHeader, "HTTP_X_TIDYNAS")
	asGet := pageRequest("id=anna", "good", "route=session&method=GET")
	asGet["REQUEST_METHOD"] = "GET"
	tests := []struct {
		name        string
		environment cgiEnvironment
		want        int
	}{
		{"no cookie", pageRequest("", "good", "route=session&method=GET"), 401},
		{"no session", pageRequest("id=", "good", "route=session&method=GET"), 401},
		{"wrong token", pageRequest("id=anna", "bad", "route=session&method=GET"), 401},
		{"other user", pageRequest("id=berta", "good", "route=session&method=GET"), 403},
		{"other site", withoutHeader, 403},
		{"opened as a link", asGet, 403},
		{"administrator", pageRequest("id=anna", "good", "route=session&method=GET"), 200},
		{"token from DSM", pageRequest("id=admin", "", "route=session&method=GET"), 200},
		{"unknown route", pageRequest("id=anna", "good", "route=nothing&method=GET"), 404},
	}
	for _, test := range tests {
		if got, data := call(t, b, test.environment, ""); got != test.want {
			t.Errorf("%s: status = %d, want %d: %s", test.name, got, test.want, data)
		}
	}
}

func TestBridgeRemembersSession(t *testing.T) {
	b := newTestBridge(t, newTestApp(t, t.TempDir()))
	for range 3 {
		if status, data := call(t, b, pageRequest("id=anna", "good", "route=session&method=GET"), ""); status != 200 || !strings.Contains(data, `"anna"`) {
			t.Fatalf("%d: %s", status, data)
		}
	}
	asked, err := os.ReadFile(filepath.Join(filepath.Dir(b.socket), "asked"))
	if err != nil || strings.Count(string(asked), "asked") != 1 {
		t.Errorf("DSM was asked %q, want once (%v)", asked, err)
	}
}

func TestBridgePassesRequests(t *testing.T) {
	nas := newTestNAS(t)
	nas.write("photo/ä & b.jpg", string(testPhoto(t, 1)))
	nas.scan()
	b := newTestBridge(t, nas.app)
	if status, data := call(t, b, pageRequest("id=anna", "good", "route=rules&method=POST"), `{"first":"x","second":"y"}`); status != 400 || !strings.Contains(data, "full paths") {
		t.Errorf("%d: %s", status, data)
	}
	ref := nas.ref("photo/ä & b.jpg")
	picture := cgiEnvironment{"REQUEST_METHOD": "GET", "HTTP_COOKIE": "id=anna",
		"QUERY_STRING": "route=thumbnail&size=small&version=" + ref.Version + "&path=" + strings.NewReplacer("&", "%26", " ", "+").Replace(ref.Path)}
	if status, data := call(t, b, picture, ""); status != 200 || !strings.HasPrefix(data, "\xFF\xD8") {
		t.Errorf("thumbnail: %d, %d bytes", status, len(data))
	}
}

func TestBridgeWithoutService(t *testing.T) {
	b := newBridge("/tmp/tidynas-missing-socket")
	if status, data := call(t, b, pageRequest("id=anna", "good", "route=session&method=GET"), ""); status != 502 || !strings.Contains(data, "not running") {
		t.Errorf("%d: %s", status, data)
	}
}

func TestServiceRefusesUnconfirmedRequests(t *testing.T) {
	handler := newTestApp(t, t.TempDir()).handler()
	request, _ := http.NewRequest("GET", "/api/shares", nil)
	request.Header.Set(sessionHeader, "unknown")
	if user := newAuth().user(request); user != "" {
		t.Errorf("user = %q", user)
	}
	expectStatus(t, send(t, handler, "GET", "/api/shares", ""), 200)
}

func TestIsGroupMember(t *testing.T) {
	file := filepath.Join(t.TempDir(), "group")
	if err := os.WriteFile(file, []byte("administrators:x:101:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "anna"} {
		if isMember, err := isGroupMember(file, "administrators", name); isMember || err != nil {
			t.Errorf("%q: %v, %v", name, isMember, err)
		}
	}
}
