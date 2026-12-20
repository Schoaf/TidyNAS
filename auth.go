package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"sync"
	"time"
)

const (
	sessionCookie   = "tidynas_session"
	sessionLifetime = 12 * time.Hour
	// DSM blocks an address after 10 failed logins within 5 minutes by default, and all
	// logins from here come from the NAS itself. So stop earlier than DSM would.
	maxFailedLogins   = 5
	failedLoginWindow = 5 * time.Minute
)

var errOTPRequired = errors.New("one-time code required")

// loginChecker verifies the credentials of an administrator.
type loginChecker interface {
	checkAdmin(ctx context.Context, account, password, otp string) error
}

type session struct {
	user    string
	expires time.Time
}

type auth struct {
	checker loginChecker

	loginMutex sync.Mutex // one login at a time, so the limit can't be raced
	failures   []time.Time

	mutex    sync.Mutex
	sessions map[string]session
}

func newAuth(checker loginChecker) *auth {
	return &auth{checker: checker, sessions: map[string]session{}}
}

func (a *auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	var input struct{ Account, Password, OTP string }
	if err := readJSON(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.Account == "" || input.Password == "" {
		writeError(w, badRequest("Enter your user name and password."))
		return
	}
	err := a.login(r.Context(), input.Account, input.Password, input.OTP)
	if errors.Is(err, errOTPRequired) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Enter the code from your authenticator app.", "isOtpRequired": true})
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}

	token := rand.Text()
	a.mutex.Lock()
	for key, value := range a.sessions {
		if time.Now().After(value.expires) {
			delete(a.sessions, key)
		}
	}
	a.sessions[token] = session{input.Account, time.Now().Add(sessionLifetime)}
	a.mutex.Unlock()
	setSessionCookie(w, r, token, int(sessionLifetime.Seconds()))
	writeJSON(w, http.StatusOK, map[string]string{"user": input.Account, "version": version})
}

func (a *auth) login(ctx context.Context, account, password, otp string) error {
	a.loginMutex.Lock()
	defer a.loginMutex.Unlock()
	recent := a.failures[:0]
	for _, failure := range a.failures {
		if time.Since(failure) < failedLoginWindow {
			recent = append(recent, failure)
		}
	}
	a.failures = recent
	if len(a.failures) >= maxFailedLogins {
		return userError{http.StatusTooManyRequests, "Too many failed logins. Try again in 5 minutes."}
	}
	err := a.checker.checkAdmin(ctx, account, password, otp)
	var forUser userError
	if errors.As(err, &forUser) && forUser.status == http.StatusUnauthorized {
		a.failures = append(a.failures, time.Now())
	}
	return err
}

func (a *auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		a.mutex.Lock()
		delete(a.sessions, cookie.Value)
		a.mutex.Unlock()
	}
	setSessionCookie(w, r, "", -1)
	writeJSON(w, http.StatusOK, nil)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, MaxAge: maxAge, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
}

// user returns the signed-in user of a request, or "".
func (a *auth) user(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	a.mutex.Lock()
	defer a.mutex.Unlock()
	found, isKnown := a.sessions[cookie.Value]
	if !isKnown || time.Now().After(found.expires) {
		return ""
	}
	return found.user
}

func (a *auth) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.user(r) == "" {
			writeError(w, userError{http.StatusUnauthorized, "Please sign in."})
			return
		}
		next.ServeHTTP(w, r)
	})
}
