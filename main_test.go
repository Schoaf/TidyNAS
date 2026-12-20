package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeChecker struct{}

func (fakeChecker) checkAdmin(_ context.Context, _, password, _ string) error {
	if password != "secret" {
		return loginError(400)
	}
	return nil
}

func send(t *testing.T, handler http.Handler, method, path, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func login(t *testing.T, handler http.Handler) []*http.Cookie {
	t.Helper()
	response := send(t, handler, "POST", "/api/login", `{"account":"anna","password":"secret"}`, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("login: %d %s", response.Code, response.Body)
	}
	return response.Result().Cookies()
}

func expectStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Errorf("status = %d, want %d: %s", response.Code, want, response.Body)
	}
}

func TestAccessNeedsLogin(t *testing.T) {
	handler := (&app{auth: newAuth(fakeChecker{}), volumes: t.TempDir()}).handler()
	expectStatus(t, send(t, handler, "GET", "/", "", nil), 200)
	expectStatus(t, send(t, handler, "GET", "/healthz", "", nil), 200)
	expectStatus(t, send(t, handler, "GET", "/api/shares", "", nil), 401)

	cookies := login(t, handler)
	expectStatus(t, send(t, handler, "GET", "/api/shares", "", cookies), 200)
	expectStatus(t, send(t, handler, "POST", "/api/logout", "", cookies), 200)
	expectStatus(t, send(t, handler, "GET", "/api/shares", "", cookies), 401)
}

func TestRequestsFromOtherOriginsAreRefused(t *testing.T) {
	handler := (&app{auth: newAuth(fakeChecker{})}).handler()
	request := httptest.NewRequest("POST", "http://nas:28095/api/logout", nil)
	request.Header.Set("Origin", "http://nas:8080")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	expectStatus(t, response, 403)
}

func TestFailedLoginsAreLimited(t *testing.T) {
	handler := (&app{auth: newAuth(fakeChecker{})}).handler()
	for range maxFailedLogins {
		expectStatus(t, send(t, handler, "POST", "/api/login", `{"account":"anna","password":"wrong"}`, nil), 401)
	}
	expectStatus(t, send(t, handler, "POST", "/api/login", `{"account":"anna","password":"secret"}`, nil), 429)
}

func TestDSMLogin(t *testing.T) {
	isLoggedOut := false
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.FormValue("method") == "logout":
			isLoggedOut = r.FormValue("_sid") == "abc"
			w.Write([]byte(`{"success":true}`))
		case r.FormValue("passwd") != "secret":
			w.Write([]byte(`{"success":false,"error":{"code":400}}`))
		case r.FormValue("account") == "otto" && r.FormValue("otp_code") == "":
			w.Write([]byte(`{"success":false,"error":{"code":403}}`))
		default:
			w.Write([]byte(`{"success":true,"data":{"sid":"abc"}}`))
		}
	}))
	defer secure.Close()
	redirecting := httptest.NewServer(http.RedirectHandler(secure.URL, http.StatusFound))
	defer redirecting.Close()

	groupFile := filepath.Join(t.TempDir(), "group")
	if err := os.WriteFile(groupFile, []byte("users:x:100:\nadministrators:x:101:admin,Anna,otto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dsm := newDSM("missing", groupFile)
	dsm.urls = []string{redirecting.URL, secure.URL}

	tests := []struct {
		account, password, otp string
		want                   string
	}{
		{"anna", "secret", "", ""},
		{"anna", "wrong", "", "Wrong user name"},
		{"otto", "secret", "", "one-time code"},
		{"otto", "secret", "123456", ""},
		{"berta", "secret", "", "administrators group"},
	}
	for _, test := range tests {
		err := dsm.checkAdmin(t.Context(), test.account, test.password, test.otp)
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s/%s/%s: error = %v, want %q", test.account, test.password, test.otp, err, test.want)
		}
	}
	if !isLoggedOut {
		t.Error("the DSM session was not closed")
	}
}

func TestListShares(t *testing.T) {
	root := t.TempDir()
	for _, folder := range []string{"volume1/photo", "volume1/empty", "volume1/@appstore", "volume1/#snapshot", "volume2/video"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	shares, err := listShares(filepath.Join(root, "volume[0-9]*"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, share := range shares {
		names = append(names, share.Name)
		if !share.IsReadable || !share.IsWritable {
			t.Errorf("%s should be readable and writable", share.Name)
		}
	}
	if got := strings.Join(names, " "); got != "empty photo video" {
		t.Errorf("shares = %q", got)
	}
}
