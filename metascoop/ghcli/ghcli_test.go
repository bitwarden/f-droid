package ghcli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

func fake(t *testing.T, out string, err error) {
	t.Helper()
	orig := stream
	stream = func(_ context.Context, w io.Writer, _ ...string) error {
		_, _ = io.WriteString(w, out)
		return err
	}
	t.Cleanup(func() { stream = orig })
}

func TestListReleasesFlattensPages(t *testing.T) {
	fake(t, `[[{"tag_name":"v1","draft":true,"assets":[{"id":7,"name":"a.apk","state":"uploaded"}]}],[{"tag_name":"v0","prerelease":true,"html_url":"u"}]]`, nil)
	rels, err := ListReleases("o", "r")
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 2 || rels[0].TagName != "v1" || !rels[0].Draft || rels[0].Assets[0].ID != 7 || !rels[1].Prerelease || rels[1].HTMLURL != "u" {
		t.Fatalf("unexpected: %+v", rels)
	}
}

func TestGetRepo(t *testing.T) {
	fake(t, `{"description":"d","license":{"spdx_id":"GPL-3.0"}}`, nil)
	info, err := GetRepo("o", "r")
	if err != nil || info.Description != "d" || info.License != "GPL-3.0" {
		t.Fatalf("%+v %v", info, err)
	}
	fake(t, `{"description":"d","license":null}`, nil)
	info, err = GetRepo("o", "r")
	if err != nil || info.License != "" {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestErrorsPropagate(t *testing.T) {
	fake(t, "", errors.New("boom"))
	if _, err := GetRepo("o", "r"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := ListReleases("o", "r"); err == nil {
		t.Fatal("expected error")
	}
}

func TestDownloadAsset(t *testing.T) {
	fake(t, "apk-bytes", nil)
	var buf bytes.Buffer
	if err := DownloadAsset("o", "r", 7, &buf); err != nil || buf.String() != "apk-bytes" {
		t.Fatalf("%q %v", buf.String(), err)
	}
	fake(t, "", errors.New("boom"))
	if err := DownloadAsset("o", "r", 7, &buf); err == nil {
		t.Fatal("expected error")
	}
}

func TestInvalidRepoRejected(t *testing.T) {
	called := false
	orig := stream
	stream = func(context.Context, io.Writer, ...string) error { called = true; return nil }
	t.Cleanup(func() { stream = orig })

	for _, bad := range [][2]string{{"foo?x", "r"}, {"o", "r/../x"}, {"..", "r"}, {"o", ""}} {
		if _, err := GetRepo(bad[0], bad[1]); err == nil {
			t.Errorf("GetRepo(%q, %q): expected error", bad[0], bad[1])
		}
		if _, err := ListReleases(bad[0], bad[1]); err == nil {
			t.Errorf("ListReleases(%q, %q): expected error", bad[0], bad[1])
		}
		if err := DownloadAsset(bad[0], bad[1], 1, io.Discard); err == nil {
			t.Errorf("DownloadAsset(%q, %q): expected error", bad[0], bad[1])
		}
	}
	if called {
		t.Fatal("gh must not run for invalid repositories")
	}
}
