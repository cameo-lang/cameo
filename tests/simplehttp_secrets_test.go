package tests

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
)

// secretsServers are two servers, one that speaks https and one that
// speaks http, and a client that reaches them under any host name: the
// https one for an https URL, the other for an http URL. Both answer
// with the host they were asked as and the headers X-Key and
// Authorization they got; /moved redirects to the URL its query names.
func secretsServers(t *testing.T) *http.Client {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "%s key=%s auth=%s", r.Host, r.Header.Get("X-Key"), r.Header.Get("Authorization"))
	})
	secure := httptest.NewTLSServer(handler)
	t.Cleanup(secure.Close)
	plain := httptest.NewServer(handler)
	t.Cleanup(plain.Close)
	to := func(srv *httptest.Server) func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
	}
	return &http.Client{Transport: &http.Transport{
		DialContext: to(plain),
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := to(secure)(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			// The servers' certificate is for no host the tests name.
			return tls.Client(conn, &tls.Config{InsecureSkipVerify: true}), nil
		},
	}}
}

// asked is what a host's secrets were asked: the host and the value of
// each call.
type asked struct{ calls []string }

// forGitHub replaces $$(token) with the secret for github.com and the
// hosts below it, as a host's store does, and notes each call.
func (a *asked) forGitHub(host, value string) (string, error) {
	a.calls = append(a.calls, host+" "+value)
	if host == "github.com" || strings.HasSuffix(host, ".github.com") {
		return strings.ReplaceAll(value, "$$(token)", "s3cret"), nil
	}
	return value, nil
}

// runSecretsScript runs src with simple/http allowed, network access
// through client and, unless it is nil, secrets as the program's header
// secrets. It returns what the script printed, and the error of its run.
func runSecretsScript(t *testing.T, client *http.Client, secrets func(host, value string) (string, error), src string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	prog, err := cameo.LoadFromString("t.cameo", "require \"simple/http\"\n"+src, cameoio.Streams(&stdout, &stderr))
	if err != nil {
		t.Fatal(err)
	}
	prog.AllowIO("simple/http")
	prog.HTTPClient(client)
	if secrets != nil {
		prog.HeaderSecrets(secrets)
	}
	err = prog.Run()
	return stdout.String(), err
}

// A script names a secret in a header's value, and the request sends the
// secret to the host it is for: the script holds the name alone.
func TestSimpleHTTPSendsASecretTheScriptDoesNotHold(t *testing.T) {
	var a asked
	out, err := runSecretsScript(t, secretsServers(t), a.forGitHub, `
http = Simple::HTTP.new(base_url: "https://API.GitHub.com:8443")
http.default_headers = {"X-Key" => "$$(token)"}
headers = {"Authorization" => "Bearer $$(token)"}
puts http.checked_get("/user", headers)
puts headers["Authorization"], http.default_headers["X-Key"]
puts Simple::HTTP.new.get("https://github.com/x", {"X-Key" => "k-$$(token)-$$(other)"}).request.headers["X-Key"]
`)
	assert.NoError(t, err)
	assert.Equals(t, out, `API.GitHub.com:8443 key=s3cret auth=Bearer s3cret
Bearer $$(token)
$$(token)
k-$$(token)-$$(other)
`)
	assert.Equals(t, a.calls, []string{
		"api.github.com $$(token)",
		"api.github.com Bearer $$(token)",
		"github.com k-$$(token)-$$(other)",
	}, "the host is the URL's, in lower case and without its port")
}

// A secret is for a host: a request to another host sends the name as
// the script wrote it, and so does a redirection to another host, which
// is asked for with its own host.
func TestSimpleHTTPSendsASecretOnlyToTheHostItIsFor(t *testing.T) {
	var a asked
	out, err := runSecretsScript(t, secretsServers(t), a.forGitHub, `
http = Simple::HTTP.new
puts http.checked_get("https://evilgithub.com/", {"X-Key" => "$$(token)"})
puts http.checked_get("https://api.github.com/moved?to=https://example.net/landed", {"X-Key" => "$$(token)"})
puts http.checked_get("https://example.net/moved?to=https://api.github.com/back", {"X-Key" => "$$(token)"})
`)
	assert.NoError(t, err)
	assert.Equals(t, out, `evilgithub.com key=$$(token) auth=
example.net key=$$(token) auth=
api.github.com key=s3cret auth=
`)
	assert.Equals(t, a.calls, []string{
		"evilgithub.com $$(token)",
		"api.github.com $$(token)", "example.net $$(token)",
		"example.net $$(token)", "api.github.com $$(token)",
	})
}

// A secret does not go out in clear text: a request over http sends the
// name as written and does not ask for the secret, unless it goes to the
// machine itself. A redirection from https to http is such a request.
func TestSimpleHTTPSendsASecretOverHTTPSAndToTheMachineItselfAlone(t *testing.T) {
	var a asked
	everywhere := func(host, value string) (string, error) {
		a.calls = append(a.calls, host)
		return strings.ReplaceAll(value, "$$(token)", "s3cret"), nil
	}
	out, err := runSecretsScript(t, secretsServers(t), everywhere, `
http = Simple::HTTP.new
key = {"X-Key" => "$$(token)"}
puts http.checked_get("http://api.github.com/", key)
puts http.checked_get("https://api.github.com/moved?to=http://api.github.com/plain", key)
puts http.checked_get("http://localhost:8080/", key)
puts http.checked_get("http://127.0.0.1/", key)
puts http.checked_get("http://[::1]/", key)
puts http.checked_get("http://localhost.example.com/", key)
`)
	assert.NoError(t, err)
	assert.Equals(t, out, `api.github.com key=$$(token) auth=
api.github.com key=$$(token) auth=
localhost:8080 key=s3cret auth=
127.0.0.1 key=s3cret auth=
[::1] key=s3cret auth=
localhost.example.com key=$$(token) auth=
`)
	assert.Equals(t, a.calls, []string{"api.github.com", "localhost", "127.0.0.1", "::1"})
}

// A program without header secrets sends every header as written, and
// the host is asked only for a value that names a secret.
func TestSimpleHTTPLeavesAHeaderWithoutASecretAlone(t *testing.T) {
	client := secretsServers(t)
	out, err := runSecretsScript(t, client, nil, `
puts Simple::HTTP.new.checked_get("https://api.github.com/", {"X-Key" => "$$(token)"})
`)
	assert.NoError(t, err)
	assert.Equals(t, out, "api.github.com key=$$(token) auth=\n")

	var a asked
	out, err = runSecretsScript(t, client, a.forGitHub, `
puts Simple::HTTP.new.checked_get("https://api.github.com/", {"X-Key" => "$(token) costs $$5", "Authorization" => "Bearer abc"})
`)
	assert.NoError(t, err)
	assert.Equals(t, out, "api.github.com key=$(token) costs $$5 auth=Bearer abc\n")
	assert.Equals(t, len(a.calls), 0, "no value names a secret")
}

// Only a header's value is replaced: a secret's name in a URL or a body
// stays as written.
func TestSimpleHTTPReplacesASecretInAHeaderAlone(t *testing.T) {
	var got string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		body.ReadFrom(r.Body)
		got = r.URL.RawQuery + " " + body.String()
	}))
	t.Cleanup(srv.Close)
	everywhere := func(_, value string) (string, error) {
		return strings.ReplaceAll(value, "$$(token)", "s3cret"), nil
	}
	_, err := runSecretsScript(t, srv.Client(), everywhere, `
Simple::HTTP.new.post("`+srv.URL+`/?key=$$(token)", "token=$$(token)", {"Content-Type" => "text/plain"})
`)
	assert.NoError(t, err)
	assert.Equals(t, got, "key=$$(token) token=$$(token)")
}

// What the host's secrets fail with is raised in the script, and the
// request is not sent.
func TestSimpleHTTPRaisesWhatTheHostsSecretsFailWith(t *testing.T) {
	requests := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	t.Cleanup(srv.Close)
	failing := func(string, string) (string, error) { return "", errors.New("the keychain is locked") }
	out, err := runSecretsScript(t, srv.Client(), failing, `
begin
  Simple::HTTP.new.get("`+srv.URL+`/", {"X-Key" => "$$(token)"})
rescue RuntimeError => e
  puts e.class, e.message
end
`)
	assert.NoError(t, err)
	assert.Equals(t, out, "RuntimeError\nsimple/http: the secrets of the header X-Key: the keychain is locked\n")
	assert.Equals(t, requests, 0)
}

// Net::HTTP sends a header as written: the secrets are simple/http's.
func TestNetHTTPSendsNoSecret(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header.Get("X-Key") }))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	prog, err := cameo.LoadFromString("t.cameo", `require "net/http"
Net::HTTP.get(URI("`+srv.URL+`/"), {"X-Key" => "$$(token)"})
`, cameoio.Streams(&stdout, &stderr))
	assert.NoError(t, err)
	prog.AllowIO("network")
	prog.HTTPClient(srv.Client())
	prog.HeaderSecrets(func(_, value string) (string, error) { return "s3cret", nil })
	assert.NoError(t, prog.Run())
	assert.Equals(t, got, "$$(token)")
}
