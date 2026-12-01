package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func executable(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestOpenRejectsMissingFile(t *testing.T) {
	_, err := Open("faketool", filepath.Join(t.TempDir(), "absent"))
	if err == nil {
		t.Fatal("Open accepted a path that does not exist")
	}
}

func TestOpenRejectsNonExecutableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "faketool")
	if err := os.WriteFile(path, []byte("not a program"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, err := Open("faketool", path)
	if err == nil {
		t.Fatal("Open accepted a file that is not executable")
	}
}

func TestVersionRunsTheTool(t *testing.T) {
	path := executable(t, t.TempDir(), "faketool", "echo faketool 1.2.3")
	bin, err := Open("faketool", path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	version, err := bin.Version(context.Background(), "--version")
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if version != "faketool 1.2.3" {
		t.Fatalf("Version = %q, want %q", version, "faketool 1.2.3")
	}
}

func TestResolveUsesTheProvidedPath(t *testing.T) {
	path := executable(t, t.TempDir(), "faketool", "true")

	if got := Resolve("faketool", path); got != path {
		t.Fatalf("Resolve = %q, want %q", got, path)
	}
}

func TestResolveFallsBackToWhich(t *testing.T) {
	dir := t.TempDir()
	path := executable(t, dir, "faketool", "true")
	executable(t, dir, "which", fmt.Sprintf("echo %q", path))

	t.Setenv("PATH", dir)
	if got := Resolve("faketool", filepath.Join(dir, "absent")); got != path {
		t.Fatalf("Resolve = %q, want %q", got, path)
	}
}

func TestFindFallsBackToWhereis(t *testing.T) {
	dir := t.TempDir()
	path := executable(t, dir, "faketool", "true")
	executable(t, dir, "which", "exit 1")
	executable(t, dir, "whereis", fmt.Sprintf("echo 'faketool: %s'", path))

	t.Setenv("PATH", dir)
	got, err := Find("faketool")
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if got != path {
		t.Fatalf("Find = %q, want %q", got, path)
	}
}

func TestFindReportsWhenNeitherFindsTheTool(t *testing.T) {
	dir := t.TempDir()
	executable(t, dir, "which", "exit 1")
	executable(t, dir, "whereis", "echo 'faketool:'")

	t.Setenv("PATH", dir)
	_, err := Find("faketool")
	if err == nil {
		t.Fatal("Find accepted a tool that is not on PATH")
	}
	if !strings.Contains(err.Error(), "faketool") {
		t.Fatalf("error does not name the tool: %v", err)
	}
}
