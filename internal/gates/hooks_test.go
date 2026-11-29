package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hooks/ holds pre-commit and pre-push and nothing else: the two hooks hatch ships. A clone whose
// core.hooksPath names the tracked hooks/ runs the hooks of whatever tree it has checked out, so a branch
// that adds a post-checkout, a post-merge or any other hook there runs it on the machine of whoever checks
// it out, merges it or rebases onto it.
//
// What this check gives: a pull request that adds a hook, or turns one into a link or a folder, is red
// here on CI, so the hook does not reach main. What it does not give: it protects no checkout. git runs
// a branch's own hooks when the branch is checked out, before any test of it runs, so a clone with the
// hooks installed is exposed to an outside branch whatever CI says. Only checking such a branch out in a
// clone without the hooks installed, or reading it on GitHub, keeps it off a machine.
func TestHooksHoldsPreCommitAndPrePushAlone(t *testing.T) {
	t.Parallel()
	if bad, err := hooksNotShipped("../../hooks"); err != nil || len(bad) != 0 {
		t.Errorf("hooks/: %v, read error %v; it holds the files pre-commit and pre-push alone", bad, err)
	}
}

// The check reads the folder it is given, and names each entry that is wrong and why: a hook it does not
// ship, a shipped name that is a link or a folder, a shipped hook that is missing.
func TestAPlantedHooksFolderIsReadAndEachBadEntryNamed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "post-checkout"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "target"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(dir, "pre-commit")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "pre-push"), 0o755); err != nil {
		t.Fatal(err)
	}
	bad, err := hooksNotShipped(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(bad, "; ")
	want := "post-checkout (not shipped); pre-commit (link); pre-push (folder); target (not shipped)"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	clean := t.TempDir()
	for _, name := range []string{"pre-commit", "pre-push"} {
		if err := os.WriteFile(filepath.Join(clean, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if bad, err := hooksNotShipped(clean); err != nil || len(bad) != 0 {
		t.Fatalf("the two regular files: %v, %v; want none", bad, err)
	}
	if bad, err := hooksNotShipped(t.TempDir()); err != nil || strings.Join(bad, "; ") != "pre-commit (missing); pre-push (missing)" {
		t.Fatalf("an empty folder: %v, %v; want both missing", bad, err)
	}
}

// hooksNotShipped lists each entry of dir that is not one of the two regular files hatch ships, and
// each of the two that is missing, in name order, the reason after the name.
func hooksNotShipped(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	shipped := map[string]bool{"pre-commit": false, "pre-push": false}
	var bad []string
	for _, e := range entries {
		name := e.Name()
		_, ships := shipped[name]
		switch {
		case !ships:
			bad = append(bad, name+" (not shipped)")
		case e.Type()&os.ModeSymlink != 0:
			bad = append(bad, name+" (link)")
		case e.IsDir():
			bad = append(bad, name+" (folder)")
		case !e.Type().IsRegular():
			bad = append(bad, name+" (not a regular file)")
		}
		if ships {
			shipped[name] = true
		}
	}
	for _, name := range []string{"pre-commit", "pre-push"} {
		if !shipped[name] {
			bad = append(bad, name+" (missing)")
		}
	}
	return bad, nil
}
