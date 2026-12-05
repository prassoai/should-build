package main

import (
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/prassoai/should-build/config"
	"github.com/prassoai/should-build/depgraph"
	"github.com/prassoai/should-build/diff"
	"github.com/prassoai/should-build/eval"
)

// targetRevisions evaluates each first-parent change under the caller's
// configuration. The range base determines Build, never the lower bound
// for Revision: an unchanged target can have an older pin.
func targetRevisions(repo, head string, cfg *config.Config, names []string) (map[string]string, error) {
	history := revisionConfig(cfg, names)
	pins := make(map[string]string)
	pending := map[string]bool{}
	for _, name := range names {
		pending[name] = true
	}
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		data, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		return strings.TrimSuffix(string(data), "\n"), nil
	}
	sha, err := git("rev-parse", "--verify", head+"^{commit}")
	if err != nil {
		return nil, err
	}
	graph, err := revisionGraph(repo, sha, history)
	if err != nil {
		return nil, err
	}
	for sha != "" {
		// Read the parent recorded in the commit itself. Revision walks treat
		// a shallow boundary as a root and could invent a pin there.
		raw, err := git("cat-file", "commit", sha)
		if err != nil {
			return nil, err
		}
		headers, _, _ := strings.Cut(raw, "\n\n")
		var parent string
		for _, line := range strings.Split(headers, "\n") {
			if p, ok := strings.CutPrefix(line, "parent "); ok {
				parent = p
				break
			}
		}
		var paths []string
		if parent == "" {
			files, err := git("ls-tree", "-rz", "--name-only", sha)
			if err != nil {
				return nil, err
			}
			if files != "" {
				paths = strings.Split(strings.TrimSuffix(files, "\x00"), "\x00")
			}
		} else {
			paths, err = diff.Changed(repo, parent, sha)
			if err != nil {
				return nil, fmt.Errorf("read first-parent change at %s (target revisions require its history): %w", sha, err)
			}
		}
		before, err := revisionGraph(repo, parent, history)
		if err != nil {
			return nil, err
		}
		union := maps.Clone(graph)
		for name, files := range before {
			union[name] = slices.Concat(union[name], files)
		}
		results, err := eval.Evaluate(history, paths, union, nil)
		if err != nil {
			return nil, fmt.Errorf("evaluate inputs at %s: %w", sha, err)
		}
		for _, result := range results {
			if result.Build && pending[result.Target] {
				pins[result.Target] = sha
				delete(pending, result.Target)
			}
		}
		if len(pending) == 0 {
			return pins, nil
		}
		sha, graph = parent, before
	}
	return nil, fmt.Errorf("no input change in first-parent history for %s", strings.Join(slices.Sorted(maps.Keys(pending)), ", "))
}

// Keep incoming trigger sources. A target using the unknown-file fallback
// also needs all other targets' ownership to distinguish an unclaimed file.
func revisionConfig(cfg *config.Config, names []string) *config.Config {
	h := *cfg
	h.Targets = make(map[string]config.Target)
	var visit func(string)
	visit = func(name string) {
		if _, seen := h.Targets[name]; seen {
			return
		}
		h.Targets[name] = cfg.Targets[name]
		for src, t := range cfg.Targets {
			if slices.Contains(t.Triggers, name) {
				visit(src)
			}
		}
	}
	for _, n := range names {
		visit(n)
	}
	for _, t := range h.Targets {
		if cfg.UnknownFile == config.UnknownFileTriggerAll && t.Selection != config.SelectionExplicit {
			return cfg
		}
	}
	// Unknown-file errors validate today's range. Unowned historical files
	// do not select a target when using the caller's current ownership rules.
	h.UnknownFile = config.UnknownFileIgnore
	for n, t := range h.Targets {
		t.Triggers = slices.DeleteFunc(slices.Clone(t.Triggers), func(s string) bool { _, keep := h.Targets[s]; return !keep })
		h.Targets[n] = t
	}
	return &h
}

// Load each historical Go graph once per platform. Path-only targets need
// only Git trees and never check out an intermediate commit.
func revisionGraph(repo, sha string, cfg *config.Config) (map[string][]string, error) {
	deps := map[string][]string{}
	if sha == "" {
		return deps, nil
	}
	platforms := map[platform][]string{}
	for name, target := range cfg.Targets {
		if target.HasDepGraph() {
			for _, p := range platformsOf(target) {
				platforms[p] = append(platforms[p], name)
			}
		}
	}
	for p, names := range platforms {
		var paths []string
		for _, name := range names {
			paths = append(paths, cfg.Targets[name].Path)
		}
		slices.Sort(paths)
		analyzer := depgraph.Go{}
		if p.goos != "" {
			analyzer.Env = append(analyzer.Env, "GOOS="+p.goos)
		}
		if p.goarch != "" {
			analyzer.Env = append(analyzer.Env, "GOARCH="+p.goarch)
		}
		graph, err := analyzer.DepsAt(repo, sha, slices.Compact(paths))
		if err != nil {
			return nil, fmt.Errorf("load %s dependencies at %s: %w", p, sha, err)
		}
		for _, name := range names {
			deps[name] = append(deps[name], graph[cfg.Targets[name].Path]...)
		}
	}
	return deps, nil
}
