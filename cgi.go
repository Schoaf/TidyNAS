package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxRequestBody = 4 << 20

// bridge connects the page in DSM with the service. DSM runs it as a CGI program for every request,
// as the user of the package. It asks DSM who is signed in and lets only administrators through.
type bridge struct {
	socket    string
	loginCGI  string
	authCGI   string
	groupFile string
}

func newBridge(socket string) *bridge {
	return &bridge{
		socket:    socket,
		loginCGI:  "/usr/syno/synoman/webman/login.cgi",
		authCGI:   "/usr/syno/synoman/webman/modules/authenticate.cgi",
		groupFile: "/etc/group",
	}
}

type cgiEnvironment map[string]string

func parseEnvironment(lines []string) cgiEnvironment {
	environment := cgiEnvironment{}
	for _, line := range lines {
		name, value, _ := strings.Cut(line, "=")
		environment[name] = value
	}
	return environment
}

// serve answers one request. The status is always 200, because DSM replaces the body of any other
// status with a page of its own. The real one is in the JSON: {"status": 400, "data": {...}}.
func (b *bridge) serve(environment cgiEnvironment, input io.Reader, output io.Writer) error {
	// The web server wants its whole request to be read, even when it gets refused.
	length, _ := strconv.ParseInt(environment["CONTENT_LENGTH"], 10, 64)
	body, err := io.ReadAll(io.LimitReader(input, min(length, maxRequestBody+1)))
	if err != nil {
		return err
	}
	response, err := b.answer(environment, body)
	if err != nil {
		response = cgiResponse{status: http.StatusBadGateway, body: errorBody("TidyNAS is not running. Start it in Package Center.")}
		fmt.Fprintf(output, "X-TidyNAS-Error: %s\r\n", strings.Join(strings.Fields(err.Error()), " "))
	}
	if response.status == http.StatusOK && response.contentType == "image/jpeg" {
		_, err = fmt.Fprintf(output, "Status: 200 OK\r\nContent-Type: image/jpeg\r\nX-Content-Type-Options: nosniff\r\nCache-Control: private, max-age=86400\r\n\r\n%s", response.body)
		return err
	}
	if !json.Valid(response.body) {
		response.body = []byte("null")
	}
	_, err = fmt.Fprintf(output, "Status: 200 OK\r\nContent-Type: application/json\r\nX-Content-Type-Options: nosniff\r\nCache-Control: no-store\r\n\r\n{\"status\":%d,\"data\":%s}", response.status, response.body)
	return err
}

type cgiResponse struct {
	status      int
	contentType string
	body        []byte
}

func errorBody(message string) []byte {
	data, _ := json.Marshal(map[string]string{"error": message})
	return data
}

func refuse(status int, message string) (cgiResponse, error) {
	return cgiResponse{status: status, body: errorBody(message)}, nil
}

func (b *bridge) answer(environment cgiEnvironment, body []byte) (cgiResponse, error) {
	query, err := url.ParseQuery(environment["QUERY_STRING"])
	if err != nil {
		return refuse(http.StatusBadRequest, "The request could not be read.")
	}
	route, method := query.Get("route"), query.Get("method")
	query.Del("route")
	query.Del("method")
	// Only pictures come without the header. Other sites can't add it, so they can't change anything.
	isPicture := environment["REQUEST_METHOD"] == http.MethodGet && route == "thumbnail"
	if isPicture {
		method = http.MethodGet
	} else if environment["REQUEST_METHOD"] != http.MethodPost || environment["HTTP_X_TIDYNAS"] != "1" {
		return refuse(http.StatusForbidden, "This request is not allowed.")
	}
	if !slices.Contains([]string{"GET", "POST", "PUT", "DELETE"}, method) {
		return refuse(http.StatusBadRequest, "The request could not be read.")
	}
	if len(body) > maxRequestBody {
		return refuse(http.StatusRequestEntityTooLarge, "The request is too large.")
	}
	if environment["HTTP_COOKIE"] == "" {
		return refuse(http.StatusUnauthorized, "Please sign in to DSM.")
	}

	target := url.URL{Scheme: "http", Host: "tidynas", Path: "/api/" + route, RawQuery: query.Encode()}
	key := sha256.Sum256([]byte(environment["REMOTE_ADDR"] + "\x00" + environment["HTTP_COOKIE"]))
	headers := http.Header{sessionHeader: {hex.EncodeToString(key[:])}}
	response, err := b.forward(method, target.String(), headers, body)
	if err != nil || response.status != http.StatusUnauthorized {
		return response, err
	}

	// The service does not know this session, or not any more.
	user := b.signedInUser(environment)
	if user == "" {
		return refuse(http.StatusUnauthorized, "Please sign in to DSM.")
	}
	isAdmin, err := isGroupMember(b.groupFile, "administrators", user)
	if err != nil {
		return response, err
	}
	if !isAdmin {
		return refuse(http.StatusForbidden, "Only members of the administrators group can use TidyNAS.")
	}
	headers.Set(userHeader, user)
	return b.forward(method, target.String(), headers, body)
}

func (b *bridge) forward(method, target string, headers http.Header, body []byte) (cgiResponse, error) {
	client := http.Client{Timeout: time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", b.socket)
		},
		DisableKeepAlives: true,
	}}
	request, err := http.NewRequest(method, target, bytes.NewReader(body))
	if err != nil {
		return cgiResponse{}, err
	}
	request.Header = headers.Clone()
	response, err := client.Do(request)
	if err != nil {
		return cgiResponse{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	return cgiResponse{response.StatusCode, response.Header.Get("Content-Type"), data}, err
}

// signedInUser asks DSM whose session the browser has.
func (b *bridge) signedInUser(environment cgiEnvironment) string {
	token := environment["HTTP_X_SYNO_TOKEN"]
	if token == "" {
		var answer struct{ SynoToken string }
		_ = json.Unmarshal(runCGI(b.loginCGI, environment, nil), &answer)
		token = answer.SynoToken
	}
	user := runCGI(b.authCGI, environment, map[string]string{
		"QUERY_STRING": url.Values{"SynoToken": {token}}.Encode(), "HTTP_X_SYNO_TOKEN": token,
	})
	return strings.TrimSpace(string(user))
}

func runCGI(path string, environment cgiEnvironment, extra map[string]string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	variables := cgiEnvironment{"REQUEST_METHOD": "GET", "QUERY_STRING": ""}
	for name, value := range environment {
		isNeeded := slices.Contains([]string{"REMOTE_ADDR", "SERVER_ADDR", "SERVER_NAME", "SERVER_PORT", "HTTPS", "PATH"}, name)
		if isNeeded || strings.HasPrefix(name, "HTTP_") {
			variables[name] = value
		}
	}
	for name, value := range extra {
		variables[name] = value
	}
	command := exec.CommandContext(ctx, path)
	command.Env = []string{}
	for name, value := range variables {
		command.Env = append(command.Env, name+"="+value)
	}
	output, err := command.Output()
	if err != nil {
		return nil
	}
	return output
}
