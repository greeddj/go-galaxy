package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/greeddj/go-galaxy/cmd/go-galaxy/buildinfo"
	"github.com/greeddj/go-galaxy/cmd/go-galaxy/exitcode"
)

// runWithArgs calls run with os.Args set to argv and os.Stdout and os.Stderr
// swapped for pipes, restoring all three; it returns the code and both streams.
func runWithArgs(t *testing.T, argv ...string) (int, string, string) {
	t.Helper()
	origArgs, origOut, origErr := os.Args, os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe (stdout): %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe (stderr): %v", err)
	}
	var outBuf, errBuf bytes.Buffer
	outDone, errDone := make(chan struct{}), make(chan struct{})
	go func() { _, _ = io.Copy(&outBuf, outR); close(outDone) }()
	go func() { _, _ = io.Copy(&errBuf, errR); close(errDone) }()

	os.Args, os.Stdout, os.Stderr = append([]string{"go-galaxy"}, argv...), outW, errW
	code := run()
	os.Args, os.Stdout, os.Stderr = origArgs, origOut, origErr

	_ = outW.Close()
	_ = errW.Close()
	<-outDone
	<-errDone
	_ = outR.Close()
	_ = errR.Close()
	return code, outBuf.String(), errBuf.String()
}

// TestRunPrintsTheFormattedVersion pins that --version prints the
// buildinfo.Version string, never the raw Version global a dev build leaves
// empty, and exits 0.
func TestRunPrintsTheFormattedVersion(t *testing.T) {
	code, stdout, stderr := runWithArgs(t, "--version")
	if code != exitcode.ExitOK {
		t.Fatalf("run() = %d, want %d; stderr = %q", code, exitcode.ExitOK, stderr)
	}
	want := buildinfo.Version(Version, Commit, Date, BuiltBy) + "\n"
	if stdout != want || strings.TrimSpace(stdout) == "" {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

// TestRunReportsAFlagFailureOnce pins that a flag failure urfave reports itself
// exits ExitUsage and is not printed a second time by run.
func TestRunReportsAFlagFailureOnce(t *testing.T) {
	code, _, stderr := runWithArgs(t, "install", "--workers=abc")
	if code != exitcode.ExitUsage {
		t.Fatalf("run() = %d, want %d; stderr = %q", code, exitcode.ExitUsage, stderr)
	}
	if n := strings.Count(stderr, `invalid value "abc" for flag -workers`); n != 1 {
		t.Errorf("stderr reports the bad value %d times, want once:\n%s", n, stderr)
	}
}

// TestRunRefusesTheVersionFlagAfterACommandWord pins that the root's version
// flag is undefined after a command word, so both spellings exit ExitUsage.
func TestRunRefusesTheVersionFlagAfterACommandWord(t *testing.T) {
	version := buildinfo.Version(Version, Commit, Date, BuiltBy) + "\n"
	for _, argv := range [][]string{{"hash", "-v"}, {"hash", "--version"}, {"install", "-v"}} {
		code, stdout, stderr := runWithArgs(t, argv...)
		if code != exitcode.ExitUsage {
			t.Errorf("%q: run() = %d, want %d; stderr = %q", argv, code, exitcode.ExitUsage, stderr)
		}
		if !strings.Contains(stderr, "flag provided but not defined") {
			t.Errorf("%q: stderr = %q, want an undefined flag", argv, stderr)
		}
		if stdout == version {
			t.Errorf("%q: stdout = %q, want the help, not the version", argv, stdout)
		}
	}
}

// TestRunRefusesAnEmptyOnOffValue pins that an on-off flag written with "="
// and no value is a usage error, root and command flags alike.
func TestRunRefusesAnEmptyOnOffValue(t *testing.T) {
	for _, argv := range [][]string{
		{"--quiet=", "hash", "-r", "requirements.txt"},
		{"-q=", "hash", "-r", "requirements.txt"},
		{"install", "--offline=", "-r", "requirements.txt"},
	} {
		code, _, stderr := runWithArgs(t, argv...)
		if code != exitcode.ExitUsage {
			t.Errorf("%q: run() = %d, want %d; stderr = %q", argv, code, exitcode.ExitUsage, stderr)
		}
		if !strings.Contains(stderr, `invalid value "" for flag`) {
			t.Errorf("%q: stderr = %q, want the empty value refused", argv, stderr)
		}
	}
}

// TestRunPrintsHelpPastAWordNamingNoCommand pins that help ignores a word or
// an undefined flag after it: the help of the command so far, exit 0.
func TestRunPrintsHelpPastAWordNamingNoCommand(t *testing.T) {
	for _, tc := range []struct {
		usage string
		argv  []string
	}{
		{argv: []string{"-h", "nosuchcommand"}, usage: "go-galaxy [global options] [command [command options]]"},
		{argv: []string{"-h", "--nosuchflag"}, usage: "go-galaxy [global options] [command [command options]]"},
		{argv: []string{"hash", "--help", "extra"}, usage: "go-galaxy hash [options]"},
	} {
		code, stdout, stderr := runWithArgs(t, tc.argv...)
		if code != exitcode.ExitOK {
			t.Errorf("%q: run() = %d, want %d; stderr = %q", tc.argv, code, exitcode.ExitOK, stderr)
		}
		if !strings.Contains(stdout, tc.usage) {
			t.Errorf("%q: stdout = %q, want the help naming %q", tc.argv, stdout, tc.usage)
		}
	}
}

// TestRunTakesVersionFalseAsNoVersionFlag pins that --version=false prints no
// version: the command runs, here hash refusing its file name.
func TestRunTakesVersionFalseAsNoVersionFlag(t *testing.T) {
	code, stdout, stderr := runWithArgs(t, "--version=false", "hash", "-r", "requirements.txt")
	if code != exitcode.ExitUsage {
		t.Fatalf("run() = %d, want %d from hash; stderr = %q", code, exitcode.ExitUsage, stderr)
	}
	if version := buildinfo.Version(Version, Commit, Date, BuiltBy); strings.Contains(stdout, version) {
		t.Errorf("stdout = %q, want no version", stdout)
	}
	if !strings.Contains(stderr, `"requirements.txt"`) {
		t.Errorf("stderr = %q, want hash's refusal of the file name", stderr)
	}
}

// TestRunPrintsACapturedActionError pins that an error an action returns is
// classified by exitcode.FromError and printed by run, once.
func TestRunPrintsACapturedActionError(t *testing.T) {
	code, stdout, stderr := runWithArgs(t, "hash", "-r", "requirements.txt")
	if code != exitcode.ExitUsage {
		t.Fatalf("run() = %d, want %d; stderr = %q", code, exitcode.ExitUsage, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing from a refused hash", stdout)
	}
	if n := strings.Count(stderr, `"requirements.txt"`); n != 1 {
		t.Errorf("stderr names the refused file %d times, want once:\n%s", n, stderr)
	}
}
