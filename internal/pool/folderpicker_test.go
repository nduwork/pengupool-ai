package pool

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNormalizeCopiedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "my project")
	fileURL := (&url.URL{Scheme: "file", Path: dir}).String()
	for _, raw := range []string{dir, "  " + dir + "  ", "~/my project", `"` + dir + `"`, "'" + dir + "'", fileURL, `"` + fileURL + `"`} {
		got, err := normalizePath(raw)
		if err != nil || got != dir {
			t.Errorf("normalizePath(%q) = %q, %v; want %q", raw, got, err, dir)
		}
	}
	for _, raw := range []string{"file://other-host/tmp/project", "file:///tmp/project?x=1", "/tmp/a\x00b"} {
		if got, err := normalizePath(raw); err == nil {
			t.Errorf("normalizePath(%q) = %q, want an error", raw, got)
		}
	}
}

func TestFolderPickerBrowsingAndCreation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{"Alpha", "beta", ".hidden"} {
		if err := os.Mkdir(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(home, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &Pool{}
	ctx := context.Background()
	list := func(in dirsIn) dirsOut {
		t.Helper()
		r, err := p.fsDirs(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return r.(dirsOut)
	}
	names := func(d dirsOut) []string {
		out := []string{}
		for _, e := range d.Dirs {
			out = append(out, e.Name)
		}
		return out
	}
	if got := names(list(dirsIn{})); !slices.Equal(got, []string{"Alpha", "beta"}) {
		t.Errorf("default listing = %v", got)
	}
	if got := names(list(dirsIn{Hidden: true})); !slices.Equal(got, []string{".hidden", "Alpha", "beta"}) {
		t.Errorf("listing with hidden folders = %v", got)
	}
	if got := names(list(dirsIn{Query: "ALP"})); !slices.Equal(got, []string{"Alpha"}) {
		t.Errorf("search = %v", got)
	}
	missing := filepath.Join(home, "missing", "deeper")
	if _, err := p.fsDirs(ctx, dirsIn{Path: missing}); err == nil {
		t.Error("missing folder listed without fallback")
	}
	if d := list(dirsIn{Path: missing, Fallback: true}); d.Path != home || d.Warning == "" {
		t.Errorf("fallback = %+v", d)
	}
	if d := list(dirsIn{Path: file, Fallback: true}); d.Path != home || d.Warning == "" {
		t.Errorf("file fallback = %+v", d)
	}

	if _, err := p.fsMkdir(ctx, mkdirIn{Parent: home, Name: "new"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(home, "new")); err != nil || !fi.IsDir() {
		t.Fatalf("created folder: %v", err)
	}
	for _, name := range []string{"", ".", "..", "../escape", "a/b", "Alpha", "file.txt"} {
		if _, err := p.fsMkdir(ctx, mkdirIn{Parent: home, Name: name}); err == nil {
			t.Errorf("created folder with invalid or existing name %q", name)
		}
	}
}

func TestFolderPickerChecksPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "folder")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &Pool{}
	for _, c := range []struct {
		path, mode, status string
	}{
		{"~/folder", "existing", "ready"},
		{filepath.Join(home, "missing"), "existing", "missing"},
		{file, "existing", "file"},
		{"relative", "existing", "invalid"},
		{"", "existing", "invalid"},
		{filepath.Join(home, "new"), "new", "available"},
		{dir, "new", "exists"},
		{dir, "create", "available"},
		{home, "create", "exists"},
		{filepath.Join(file, "child"), "new", "file"},
	} {
		r, err := p.fsCheck(context.Background(), checkIn{Path: c.path, Mode: c.mode})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.(checkOut); got.Status != c.status {
			t.Errorf("check %q (%s) = %+v, want %s", c.path, c.mode, got, c.status)
		}
	}
	for _, typ := range []string{"fs.dirs", "fs.check", "fs.mkdir", "fs.defaults"} {
		if agentAllowed[typ] {
			t.Errorf("%s must be owner only", typ)
		}
	}
}
