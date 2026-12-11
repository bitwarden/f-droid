package main

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"metascoop/apps"
)

func TestPruneStaleAPKs(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"bitwarden_v2026.11.0-bwpm.apk",
		"bitwarden_v2026.12.0-bwpm.apk",
		"bitwarden_v2025.3.0.apk",
		"index-v1.json",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "com.x8bit.bitwarden"), 0o755); err != nil {
		t.Fatal(err)
	}

	keep := map[string]apps.Application{
		"bitwarden_v2026.12.0-bwpm.apk": {},
	}

	removed, err := pruneStaleAPKs(dir, keep)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	sort.Strings(removed)
	want := []string{"bitwarden_v2025.3.0.apk", "bitwarden_v2026.11.0-bwpm.apk"}
	if len(removed) != len(want) || removed[0] != want[0] || removed[1] != want[1] {
		t.Errorf("removed = %v, want %v", removed, want)
	}

	for _, f := range []string{"bitwarden_v2026.12.0-bwpm.apk", "index-v1.json", "com.x8bit.bitwarden"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("expected %q to be kept: %s", f, err)
		}
	}
}

func TestPruneStaleAPKsEmptyKeep(t *testing.T) {
	dir := t.TempDir()
	apk := filepath.Join(dir, "bitwarden_v2026.12.0-bwpm.apk")
	if err := os.WriteFile(apk, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := pruneStaleAPKs(dir, map[string]apps.Application{})
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if len(removed) != 0 {
		t.Errorf("expected nothing removed, got %v", removed)
	}
	if _, err := os.Stat(apk); err != nil {
		t.Errorf("expected APK to be kept: %s", err)
	}
}
