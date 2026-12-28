// Package testenv holds what the tests need to run on every platform.
package testenv

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Install makes script the program name in dir, ahead of everything on PATH.
// Windows cannot run a script, so there the test binary stands in for the
// program and hands the script to sh: the package's TestMain has to call Main.
func Install(t *testing.T, dir, name, script string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		binary, err := os.ReadFile(os.Args[0])
		if err == nil {
			err = os.WriteFile(path+".exe", binary, 0o700)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Main runs the script and exits, if this process is standing in for one.
func Main() {
	self, err := os.Executable()
	script, windows := strings.CutSuffix(self, ".exe")
	if _, missing := os.Stat(script); err != nil || !windows || missing != nil {
		return
	}
	cmd := exec.Command("sh", append([]string{filepath.ToSlash(script)}, os.Args[1:]...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	var exit *exec.ExitError
	switch err := cmd.Run(); {
	case errors.As(err, &exit):
		os.Exit(exit.ExitCode())
	case err != nil:
		os.Exit(127)
	}
	os.Exit(0)
}

// ShortDir returns a temporary directory short enough to hold a Unix socket,
// which t.TempDir is not always.
func ShortDir(t *testing.T) string {
	t.Helper()
	root := "/tmp" // macOS's own is too long
	if runtime.GOOS == "windows" {
		root = ""
	}
	dir, err := os.MkdirTemp(root, "jj")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
