package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tagRepository(t *testing.T, dir string, tags ...string) {
	t.Helper()
	initRepository(t, dir, "main")
	for _, tag := range tags {
		if _, err := git(t.Context(), dir, "-c", "tag.gpgSign=false", "tag", tag); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAvailableUpgrade(t *testing.T) {
	remote := t.TempDir()
	// v0.10.0 is the newest release, although v0.9.0 sorts after it as text.
	tagRepository(t, remote, "v0.9.0", "v0.10.0", "v0.10.1-rc1", "v0.11", "v1", "nightly", "release-9.9.9")
	for _, tc := range []struct {
		current string
		newer   bool
	}{
		{"0.9.0", true},
		{"0.9.12", true},
		{"0.10.0", false},
		{"1.0.0", false},
	} {
		t.Run(tc.current, func(t *testing.T) {
			latest, newer, err := availableUpgrade(t.Context(), remote, tc.current)
			if err != nil || latest != "v0.10.0" || newer != tc.newer {
				t.Fatalf("latest = %q, newer = %v, error = %v", latest, newer, err)
			}
		})
	}
	t.Run("broken checkout in the working directory", func(t *testing.T) {
		broken := t.TempDir()
		pointer := "gitdir: " + filepath.Join(broken, "gone") + "\n"
		if err := os.WriteFile(filepath.Join(broken, ".git"), []byte(pointer), 0600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(broken)
		if latest, _, err := availableUpgrade(t.Context(), remote, "1.0.0"); err != nil || latest != "v0.10.0" {
			t.Fatalf("latest = %q, error = %v", latest, err)
		}
	})
	t.Run("no release tags", func(t *testing.T) {
		untagged := t.TempDir()
		tagRepository(t, untagged, "nightly", "v2.0.0-beta")
		if latest, newer, err := availableUpgrade(t.Context(), untagged, "1.0.0"); err == nil {
			t.Fatalf("found %q, newer = %v", latest, newer)
		}
	})
	t.Run("unreachable repository", func(t *testing.T) {
		if latest, newer, err := availableUpgrade(t.Context(), filepath.Join(remote, "missing"), "1.0.0"); err == nil {
			t.Fatalf("found %q, newer = %v", latest, newer)
		}
	})
}

func TestUpgradeRejectsArguments(t *testing.T) {
	for _, args := range [][]string{{"upgrade", "now"}, {"upgrade", "--config", "config.json"}} {
		if err := run("localdev", args); err == nil || !strings.Contains(err.Error(), "Usage: localdev upgrade") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
