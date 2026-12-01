package makemkv

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hanstheripper/internal/domain"
)

func TestIndexMap(t *testing.T) {
	info := domain.DiscInfo{
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls"},
			{Index: 3, SourceFileName: "00002.mpls"},
			{Index: 7, SourceFileName: "00003.mpls"},
		},
	}
	got, err := IndexMap(info)
	if err != nil {
		t.Fatalf("IndexMap: %v", err)
	}
	want := map[string]int{
		"00001.mpls": 0,
		"00002.mpls": 3,
		"00003.mpls": 7,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("IndexMap = %v, want %v", got, want)
	}
}

func TestIndexMapRejectsDuplicates(t *testing.T) {
	info := domain.DiscInfo{
		Titles: []domain.TitleInfo{
			{Index: 1, SourceFileName: "00001.mpls"},
			{Index: 2, SourceFileName: "00001.mpls"},
		},
	}
	_, err := IndexMap(info)
	if err == nil {
		t.Fatal("IndexMap accepted a duplicate source file name")
	}
	if !strings.Contains(err.Error(), "00001.mpls") {
		t.Fatalf("error does not name the duplicate: %v", err)
	}
}

func TestIndexMapRejectsEmptySourceFileName(t *testing.T) {
	info := domain.DiscInfo{
		Titles: []domain.TitleInfo{{Index: 4}},
	}
	_, err := IndexMap(info)
	if err == nil {
		t.Fatal("IndexMap accepted an empty source file name")
	}
	if !strings.Contains(err.Error(), "no source file name") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIndexMapEmptyDisc(t *testing.T) {
	got, err := IndexMap(domain.DiscInfo{})
	if err != nil {
		t.Fatalf("IndexMap: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("IndexMap = %v, want empty map", got)
	}
}

func fakeBinary(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestDriverReady(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "makemkvcon", "true")

	driver := New(nil, Options{Binary: path})
	if err := driver.IsReady(); err != nil {
		t.Fatalf("IsReady: %v", err)
	}
}

func TestDriverIsNotReadyForMissingBinary(t *testing.T) {
	driver := New(nil, Options{Binary: filepath.Join(t.TempDir(), "absent")})
	if err := driver.IsReady(); err == nil {
		t.Fatal("IsReady accepted a binary that does not exist")
	}
}

func TestDriverReportsVersion(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "makemkvcon",
		`echo 'MSG:1005,0,1,"MakeMKV v1.2.3 linux(x64-release) started","%1 started","MakeMKV v1.2.3 linux(x64-release)"'`)

	driver := New(nil, Options{Binary: path})
	version, err := driver.Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if version != "MakeMKV v1.2.3 linux(x64-release)" {
		t.Fatalf("Version = %q, want %q", version, "MakeMKV v1.2.3 linux(x64-release)")
	}
}

func TestSelectionRule(t *testing.T) {
	got, err := SelectionRule([]string{"deu", "eng"}, []string{"ger"})
	if err != nil {
		t.Fatalf("SelectionRule: %v", err)
	}
	want := "+sel:all," +
		"-sel:audio&!(ger|eng)&!(nolang),+sel:audio&(nolang)," +
		"-sel:sub&!(forced)&!(ger)&!(nolang),+sel:sub&(forced),+sel:sub&(nolang)"
	if got != want {
		t.Errorf("SelectionRule = %q, want %q", got, want)
	}

	if _, err := SelectionRule(nil, []string{"eng"}); err == nil {
		t.Error("SelectionRule accepted an empty audio language list")
	}
}
