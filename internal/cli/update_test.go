package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestNewerOnly(t *testing.T) {
	for _, tc := range []struct {
		to, from string
		ok       bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.2.0", "v0.2.0-beta.1", true},
		{"v0.2.0", "dev", true},                 // built from the source: nobody can tell
		{"v0.1.0", "v0.1.0-239-g94f96aa", true}, // asked for by name
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v0.2.0-beta.1", "v0.2.0", false},
	} {
		if err := newerOnly(tc.to, tc.from); (err == nil) != tc.ok {
			t.Errorf("%s over %s: %v", tc.to, tc.from, err)
		}
	}
}

// A build of the main branch is newer than the version it is named after.
func TestUnpublishedVersion(t *testing.T) {
	for _, v := range []string{"dev", "v0.1.0-239-g94f96aa", "v0.1.0-239-g94f96aa-dirty", "main-db87e88"} {
		if _, ok := compareVersions("v0.1.0", v); ok {
			t.Errorf("%s compared", v)
		}
	}
	if order, ok := compareVersions("v0.2.0", "v0.2.0-beta.1"); !ok || order <= 0 {
		t.Error("a beta is a published version")
	}
}

// Nothing is looked at, still less stopped, when the request makes no sense.
func TestUpdateArguments(t *testing.T) {
	for _, args := range [][]string{
		{"update", "apply", "-archive", "x.tar.gz"},
		{"update", "apply", "-sha256", "00"},
		{"update", "apply", "-archive", "x.tar.gz", "-sha256", "00", "-version", "v0.2.0"},
	} {
		var out bytes.Buffer
		if err := Run(args, Env{In: strings.NewReader(""), Out: &out, Err: &out, Getenv: func(string) string { return "" }}); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
