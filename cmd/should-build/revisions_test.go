package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prassoai/should-build/eval"
)

func TestRequiredRevisions(t *testing.T) {
	repo, _, _ := setupTestRepo(t)
	writeFile(t, filepath.Join(repo, "should-build.yaml"), `
global:
  ignore: ["assets/**"]
unknown_file: error
targets:
  package:
    lang: none
    selection: explicit
    include: ["assets/**"]
    include_ignored: true
    triggers: [release]
  release:
    lang: none
    selection: explicit
  ui:
    lang: none
    include: ["web/**"]
`)
	writeFile(t, filepath.Join(repo, "assets/input"), "first")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "initial package")
	gitRun(t, repo, "checkout", "-qb", "feature")
	if err := os.Remove(filepath.Join(repo, "assets/input")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "commit", "-qam", "remove package input")
	gitRun(t, repo, "checkout", "-q", "-")
	gitRun(t, repo, "merge", "--no-ff", "-qm", "merge package change", "feature")
	pin := gitSHA(t, repo, "HEAD")
	writeFile(t, filepath.Join(repo, "web/page"), "first")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "ui change")
	base := gitSHA(t, repo, "HEAD")
	writeFile(t, filepath.Join(repo, "web/page"), "second")
	gitRun(t, repo, "commit", "-qam", "second ui change")
	head := gitSHA(t, repo, "HEAD")
	var out, stderr bytes.Buffer
	if code := run([]string{"--json", "--repo", repo, "--revision-target", "release", "--revision-target", "ui", base, head}, &out, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	var results []eval.Result
	if err := json.Unmarshal(out.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		switch r.Target {
		case "release":
			if r.Build || r.Revision != pin {
				t.Fatalf("release = %+v, want unchanged at %s", r, pin)
			}
		case "ui":
			if !r.Build || r.Revision != head {
				t.Fatalf("ui = %+v, want changed at %s", r, head)
			}
		case "package":
			if r.Revision != "" {
				t.Fatalf("unrequested pin: %v", r)
			}
		}
	}
}

func TestRevisionTargetSelection(t *testing.T) {
	repo, base, head := setupTestRepo(t)
	var out, stderr bytes.Buffer
	if code := run([]string{"--json", "--repo", repo, "--target", "api", "--target", "api", "--revision-target", "api", base, head}, &out, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	var results []eval.Result
	if err := json.Unmarshal(out.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("missing api result")
	}
	for _, r := range results {
		if r.Target != "api" || r.Revision != head {
			t.Fatalf("got %+v, want api at %s", r, head)
		}
	}
	out.Reset()
	stderr.Reset()
	if code := run([]string{"--json", "--repo", repo, "--target", "api", "--revision-target", "web", base, head}, &out, &stderr); code != 2 || !strings.Contains(stderr.String(), `revision target "web" is outside the selected targets`) {
		t.Fatalf("excluded revision: code %d, stderr %q", code, stderr.String())
	}
}
