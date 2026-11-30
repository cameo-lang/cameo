package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestScriptsRunByTheCommandReachTheNetwork proves a script the command
// runs with --io=network gets a client for net/http, and one run without
// it is refused.
func TestScriptsRunByTheCommandReachTheNetwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "from the server")
	}))
	t.Cleanup(srv.Close)
	script := filepath.Join(t.TempDir(), "fetch.cameo")
	src := "require \"net/http\"\nputs Net::HTTP.get(URI(\"" + srv.URL + "/x\"))\n"
	if err := os.WriteFile(script, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if status := runScript(script, nil, []string{"network"}, false, false, false, &stdout, &stderr); status != 0 {
		t.Fatalf("exit status %d, stderr:\n%s", status, stderr.String())
	}
	if stdout.String() != "from the server\n" {
		t.Fatalf("output %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if status := runScript(script, nil, nil, false, false, false, &stdout, &stderr); status == 0 {
		t.Fatalf("a script without --io=network reached the server: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "--io=network") {
		t.Fatalf("stderr does not say how to allow the network:\n%s", stderr.String())
	}
}
