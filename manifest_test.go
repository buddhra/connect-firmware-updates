package main

import (
	"os"
	"regexp"
	"testing"
)

// The host starts the process, asks it who it is, and refuses to run it when
// the version it answers differs from the one in module.yaml
// (RESOURCE_MANIFEST_DISAGREES). A release raises both, so they are held
// together here.
func TestManifestVersionIsTheBinaryVersion(t *testing.T) {
	manifest, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^version:\s*(\S+)`).FindSubmatch(manifest)
	if m == nil {
		t.Fatal("module.yaml has no version")
	}
	if got := string(m[1]); got != string(release) {
		t.Errorf("module.yaml says %s and main.go says %s", got, release)
	}
}
