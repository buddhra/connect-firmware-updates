package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The browser half sends capability verbs to the core by name, and the core
// refuses a name it does not know (core.printer/VERB_UNKNOWN). Nothing in the
// TypeScript types catches a wrong spelling, because a verb is a plain string
// there. So every verb the UI sends is held to the verb table of the pinned
// core checkout in .core/ (`make core`).
func TestUIVerbsExistInCore(t *testing.T) {
	const table = ".core/internal/authz/generatedverbs.go"
	src, err := os.ReadFile(table)
	if err != nil {
		t.Fatalf("the core's verb table: %v (run `make core`)", err)
	}
	known := map[string]bool{}
	for _, m := range regexp.MustCompile(`verb:\s*"([^"]+)"`).FindAllSubmatch(src, -1) {
		known[string(m[1])] = true
	}
	if len(known) == 0 {
		t.Fatalf("no verbs read from %s: its layout changed, adjust this test", table)
	}

	var files []string
	for _, pattern := range []string{"ui/src/*.ts", "ui/src/*.svelte"} {
		found, _ := filepath.Glob(pattern)
		files = append(files, found...)
	}
	sent := regexp.MustCompile(`verb:\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	count := 0
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range sent.FindAllSubmatch(b, -1) {
			count++
			if verb := string(m[1]); !known[verb] {
				t.Errorf("%s sends the verb %q, which the core at .core/ does not know", file, verb)
			}
		}
	}
	if count == 0 {
		t.Fatal("no verb found in ui/src: the UI sends the flash verb, so this test no longer reads it")
	}
}
