package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// module is the path the Go toolchain installs Localdev from. The release tags
// of its repository are the versions an upgrade can install.
const module = "github.com/jiyeol-lee/localdev"

var releaseTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// release reads a vMAJOR.MINOR.PATCH tag. A pre-release is not a release.
func release(tag string) (number [3]int, ok bool) {
	parts := releaseTag.FindStringSubmatch(tag)
	if parts == nil {
		return number, false
	}
	for i := range number {
		n, err := strconv.Atoi(parts[i+1])
		if err != nil {
			return number, false
		}
		number[i] = n
	}
	return number, true
}

// availableUpgrade finds the newest release tagged in the Git repository at
// remote and reports whether it is newer than the current version.
func availableUpgrade(ctx context.Context, remote, current string) (latest string, newer bool, err error) {
	running, ok := release("v" + current)
	if !ok {
		return "", false, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", current)
	}
	// Git runs outside the working directory, so a checkout there, even a
	// broken one, has no effect on the lookup.
	refs, err := git(ctx, os.TempDir(), "ls-remote", "--tags", "--refs", remote)
	if err != nil {
		return "", false, err
	}
	var newest [3]int
	for line := range strings.SplitSeq(refs, "\n") {
		_, ref, _ := strings.Cut(line, "\t")
		tag := strings.TrimPrefix(ref, "refs/tags/")
		if number, ok := release(tag); ok && (latest == "" || slices.Compare(number[:], newest[:]) > 0) {
			latest, newest = tag, number
		}
	}
	if latest == "" {
		return "", false, fmt.Errorf("no release tags at %s", remote)
	}
	return latest, slices.Compare(newest[:], running[:]) > 0, nil
}

// installRelease builds a release with the Go toolchain and moves it over the
// binary at target, so harness registrations keep pointing at a working file.
func installRelease(ctx context.Context, tag, target string) (err error) {
	dir, err := os.MkdirTemp(filepath.Dir(target), ".localdev-upgrade-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	build := exec.CommandContext(ctx, "go", "install", module+"@"+tag)
	build.Env = append(os.Environ(), "GOBIN="+dir)
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err = build.Run(); err != nil {
		return fmt.Errorf("go install %s@%s: %w", module, tag, err)
	}
	return os.Rename(filepath.Join(dir, path.Base(module)), target)
}

func upgradeCommand(args []string) error {
	if _, _, err := options("upgrade", args); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	latest, newer, err := availableUpgrade(ctx, "https://"+module, version)
	if err != nil {
		return err
	}
	if !newer {
		fmt.Printf("localdev %s is up to date. The latest release is %s.\n", version, latest)
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	fmt.Printf("Installing %s over localdev %s at %s\n", latest, version, self)
	if err = installRelease(ctx, latest, self); err != nil {
		return err
	}
	fmt.Printf("Installed %s. A running daemon keeps the previous version: ask an agent to call daemon_stop, then restart your harnesses.\n", latest)
	return nil
}
