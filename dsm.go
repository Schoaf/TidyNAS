package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// dsm checks logins against the DSM that runs on the same NAS.
type dsm struct {
	urls      []string // tried in this order
	groupFile string
	client    *http.Client
}

func newDSM(configFile, groupFile string) *dsm {
	httpPort, httpsPort := "5000", "5001"
	if data, err := os.ReadFile(configFile); err == nil {
		for line := range strings.Lines(string(data)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			value = strings.Trim(value, `"`)
			if value == "" {
				continue
			}
			switch key {
			case "admin_port":
				httpPort = value
			case "secure_admin_port":
				httpsPort = value
			}
		}
	}
	return &dsm{
		urls:      []string{"http://127.0.0.1:" + httpPort, "https://127.0.0.1:" + httpsPort},
		groupFile: groupFile,
		client: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				// The certificate is for the public name of the NAS, and this never leaves the NAS.
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
			// DSM may redirect HTTP to HTTPS. Following that would lose the form data.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (d *dsm) checkAdmin(ctx context.Context, account, password, otp string) error {
	params := url.Values{
		"method": {"login"}, "account": {account}, "passwd": {password},
		"session": {"webui"}, "format": {"sid"},
	}
	if otp != "" {
		params.Set("otp_code", otp)
	}
	base, response, err := d.call(ctx, params)
	if err != nil {
		log.Printf("DSM login: %v", err)
		return userError{http.StatusBadGateway, "DSM did not answer the login. Try again in a moment."}
	}
	if !response.Success {
		return loginError(response.Error.Code)
	}
	// Only the answer was needed, so don't leave a DSM session behind.
	if err := d.logout(ctx, base, response.Data.SID); err != nil {
		log.Printf("DSM logout: %v", err)
	}

	isAdmin, err := isGroupMember(d.groupFile, "administrators", account)
	if err != nil {
		return err
	}
	if !isAdmin {
		return userError{http.StatusForbidden, "Only members of the administrators group can use TidyNAS."}
	}
	return nil
}

func loginError(code int) error {
	switch code {
	case 403:
		return errOTPRequired
	case 404:
		return userError{http.StatusUnauthorized, "The code is wrong or has expired."}
	case 400:
		return userError{http.StatusUnauthorized, "Wrong user name or password."}
	case 401:
		return userError{http.StatusForbidden, "This account is disabled."}
	case 402:
		return userError{http.StatusForbidden, "This account is not allowed to sign in to DSM."}
	case 406:
		return userError{http.StatusForbidden, "Set up 2-factor authentication in DSM first."}
	case 407:
		return userError{http.StatusForbidden, "DSM has blocked logins from 127.0.0.1. Remove it in Control Panel > Security > Protection."}
	case 408, 409, 410:
		return userError{http.StatusForbidden, "Your password has expired. Change it in DSM first."}
	}
	return userError{http.StatusForbidden, fmt.Sprintf("DSM refused the login (error %d).", code)}
}

type dsmResponse struct {
	Success bool
	Data    struct{ SID string }
	Error   struct{ Code int }
}

func (d *dsm) call(ctx context.Context, params url.Values) (string, dsmResponse, error) {
	var lastError error
	for _, base := range d.urls {
		response, err := d.request(ctx, base, params)
		if err == nil {
			return base, response, nil
		}
		lastError = err
	}
	return "", dsmResponse{}, lastError
}

func (d *dsm) logout(ctx context.Context, base, sid string) error {
	_, err := d.request(ctx, base, url.Values{"method": {"logout"}, "_sid": {sid}})
	return err
}

func (d *dsm) request(ctx context.Context, base string, params url.Values) (dsmResponse, error) {
	var result dsmResponse
	params.Set("api", "SYNO.API.Auth")
	params.Set("version", "6")
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/webapi/entry.cgi", strings.NewReader(params.Encode()))
	if err != nil {
		return result, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := d.client.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("%s answered with status %d", base, response.StatusCode)
	}
	return result, json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result)
}

// isGroupMember reads /etc/group. DSM ignores the case of user names.
func isGroupMember(groupFile, group, account string) (bool, error) {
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
