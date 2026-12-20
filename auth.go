package main

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Only api.cgi can reach the socket. It sets these headers itself and passes none on from the browser.
const (
	sessionHeader = "X-TidyNAS-Session" // stands for the DSM session of the browser
	userHeader    = "X-TidyNAS-User"    // set once DSM has confirmed the administrator
)

// Asking DSM takes a moment, and a page of thumbnails makes many requests.
const sessionLifetime = 2 * time.Minute

type session struct {
	user    string
	expires time.Time
}

type auth struct {
	mutex    sync.Mutex
	sessions map[string]session
}

func newAuth() *auth { return &auth{sessions: map[string]session{}} }

// user returns the confirmed administrator of a request, or "".
func (a *auth) user(r *http.Request) string {
	key, user := r.Header.Get(sessionHeader), r.Header.Get(userHeader)
	a.mutex.Lock()
	defer a.mutex.Unlock()
	if user != "" && key != "" {
		for other, found := range a.sessions {
			if time.Now().After(found.expires) {
				delete(a.sessions, other)
			}
		}
		a.sessions[key] = session{user, time.Now().Add(sessionLifetime)}
	}
	found, isKnown := a.sessions[key]
	if !isKnown || time.Now().After(found.expires) {
		return ""
	}
	return found.user
}

func (a *auth) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.user(r) == "" {
			writeError(w, userError{http.StatusUnauthorized, "Please sign in to DSM."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isGroupMember reads /etc/group. DSM ignores the case of user names.
func isGroupMember(groupFile, group, account string) (bool, error) {
	if account == "" {
		return false, nil
	}
	data, err := os.ReadFile(groupFile)
	if err != nil {
		return false, err
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) == 4 && fields[0] == group {
			return slices.ContainsFunc(strings.Split(fields[3], ","), func(member string) bool {
				return strings.EqualFold(member, account)
			}), nil
		}
	}
	return false, nil
}
