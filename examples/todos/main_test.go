package main

import (
	"bytes"
	"testing"
)

func TestTheScriptTalksToTheAPI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(&stdout, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	want := `[ ] #1 write the client
[ ] #2 serve the API
[ ] #3 ship it
done: [x] #2 serve the API
[ ] #1 write the client
[x] #2 serve the API
[ ] #3 ship it
404: no todo 99
open: write the client, ship it
`
	if stdout.String() != want {
		t.Fatalf("output:\n%s\nwant:\n%s", stdout.String(), want)
	}
}
