package pool

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// fs.dirs lists the folders in one folder of the host, for the owner's folder picker: the
// desktop app's native picker reaches only this machine, while the host may be an SSH machine or the
// app a browser. Owner only (in no allow-list); hidden folders are left out unless asked for.
//
// It looks inside a listed folder only to mark a Git repository, and never inside a folder macOS
// guards with a privacy prompt (Music, Pictures, Movies, Documents… in the home folder, and every
// volume): looking there makes macOS ask the owner to let PenguPool reach their music or photos
// just because the picker opened. A guarded folder is still listed; opening it asks, as it should.

type dirEntry struct {
	Name string `json:"name"`
	Git  bool   `json:"git,omitempty"`
}

type dirsOut struct {
	Path      string     `json:"path"`
	Parent    string     `json:"parent,omitempty"`
	Home      string     `json:"home"`
	Dirs      []dirEntry `json:"dirs"`
	Truncated bool       `json:"truncated,omitempty"`
	Warning   string     `json:"warning,omitempty"`
}

type dirsIn struct {
	Path     string `json:"path"`
	Hidden   bool   `json:"hidden,omitempty"`
	Query    string `json:"query,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
}

const maxDirs = 500

// normalizePath accepts the forms a copied path commonly takes: surrounding quotes and file URLs.
// A literal existing path keeps its name even when that name itself begins and ends with quotes.
func normalizePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if len(p) >= 2 {
		first, last := p[0], p[len(p)-1]
		if (first == '"' || first == '\'') && first == last {
			inner := strings.TrimSpace(p[1 : len(p)-1])
			if strings.HasPrefix(inner, "/") || inner == "~" || strings.HasPrefix(inner, "~/") || strings.HasPrefix(inner, "file://") {
				if _, err := os.Lstat(p); err != nil {
					p = inner
				}
			}
		}
	}
	if strings.HasPrefix(p, "file://") {
		u, err := url.Parse(p)
		if err != nil || (u.Host != "" && u.Host != "localhost") || !strings.HasPrefix(u.Path, "/") || u.RawQuery != "" || u.Fragment != "" {
			return "", invalid("%s is not a local file URL", p)
		}
		p = u.Path
	}
	if strings.ContainsRune(p, 0) {
		return "", invalid("the path contains an invalid character")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", invalid("%v", err)
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p, nil
}

func expandPath(raw string) string {
	p, err := normalizePath(raw)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return p
}

func (p *Pool) listDirs(path string, in dirsIn) (dirsOut, error) {
	home, _ := os.UserHomeDir()
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return dirsOut{}, invalid("%s is not a folder", path)
	case err != nil:
		return dirsOut{}, invalid("cannot read %s: %v", path, err)
	case !fi.IsDir():
		return dirsOut{}, invalid("%s is not a folder", path)
	}
	ents, err := os.ReadDir(path)
	if err != nil {
		return dirsOut{}, invalid("cannot read %s: %v", path, err)
	}
	out := dirsOut{Path: path, Home: home, Dirs: []dirEntry{}}
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	}
	query := strings.ToLower(strings.TrimSpace(in.Query))
	slices.SortFunc(ents, func(a, b os.DirEntry) int {
		return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
	})
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") && !in.Hidden {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.Name()), query) {
			continue
		}
		full := filepath.Join(path, e.Name())
		if fi, err := os.Stat(full); err != nil || !fi.IsDir() { // follows symlinks to folders
			continue
		}
		if len(out.Dirs) >= maxDirs {
			out.Truncated = true
			break
		}
		git := false
		if !guarded(path, e.Name(), home) {
			_, gerr := os.Stat(filepath.Join(full, ".git"))
			git = gerr == nil
		}
		out.Dirs = append(out.Dirs, dirEntry{Name: e.Name(), Git: git})
	}
	return out, nil
}

func (p *Pool) fsDirs(_ context.Context, in dirsIn) (any, error) {
	home, _ := os.UserHomeDir()
	path, err := normalizePath(in.Path)
	if err == nil {
		if path == "" {
			path = home
		}
		path, err = filepath.Abs(path)
	}
	if err == nil {
		var out dirsOut
		out, err = p.listDirs(path, in)
		if err == nil {
			return out, nil
		}
	}
	if !in.Fallback {
		return nil, err
	}
	warning := err.Error()
	if i := strings.Index(warning, ": "); i >= 0 && strings.HasPrefix(warning, "invalid_argument: ") {
		warning = warning[i+2:]
	}
	if path != "" && filepath.IsAbs(path) {
		for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
			if out, e := p.listDirs(parent, dirsIn{Hidden: in.Hidden}); e == nil {
				out.Warning = warning
				return out, nil
			}
			if parent == filepath.Dir(parent) {
				break
			}
		}
	}
	if out, e := p.listDirs(home, dirsIn{Hidden: in.Hidden}); e == nil {
		out.Warning = warning
		return out, nil
	}
	return nil, err
}

// guardedHome are the home folders macOS puts behind a privacy prompt (TCC) for an app that reads
// inside them; none of them is a repository itself.
var guardedHome = []string{"Desktop", "Documents", "Downloads", "Movies", "Music", "Pictures"}

// guarded reports whether looking inside the folder name in dir could raise a macOS privacy prompt:
// a guarded home folder, or a volume (removable and network volumes have prompts of their own).
func guarded(dir, name, home string) bool {
	return (dir == home && slices.Contains(guardedHome, name)) || dir == "/Volumes"
}

type mkdirIn struct {
	Parent string `json:"parent"`
	Name   string `json:"name"`
}

// fs.mkdir makes one new folder in the folder the owner is browsing. Owner only.
func (p *Pool) fsMkdir(_ context.Context, in mkdirIn) (any, error) {
	parent, err := absDir(in.Parent)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return nil, invalid("enter one folder name, without slashes")
	}
	target := filepath.Join(parent, name)
	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, conflict("%s already exists", target)
		}
		return nil, invalid("cannot create %s: %v", target, err)
	}
	return map[string]string{"path": target}, nil
}

type checkIn struct {
	Path string `json:"path"`
	Mode string `json:"mode,omitempty"` // existing | worktree | new | create | helper
}

type checkOut struct {
	Path    string `json:"path"`
	Status  string `json:"status"` // ready | available | missing | file | unreadable | invalid | exists
	Message string `json:"message"`
	Git     bool   `json:"git"`
	Busy    string `json:"busy,omitempty"`
	Skills  *int   `json:"skills,omitempty"`
}

// fs.check tells every path field what the host finds there, before the owner submits. Owner only.
func (p *Pool) fsCheck(ctx context.Context, in checkIn) (any, error) {
	out := checkOut{}
	path, err := normalizePath(in.Path)
	if err != nil {
		out.Status = "invalid"
		out.Message = strings.TrimPrefix(err.Error(), "invalid_argument: ")
		return out, nil
	}
	if path == "" || !filepath.IsAbs(path) {
		out.Status = "invalid"
		out.Message = "Enter a full path starting with / or ~/."
		return out, nil
	}
	path = filepath.Clean(path)
	out.Path = path

	if in.Mode == "new" || in.Mode == "create" {
		fi, err := os.Lstat(path)
		switch {
		case err == nil:
			if in.Mode == "create" && fi.IsDir() {
				ents, rerr := os.ReadDir(path)
				if rerr != nil {
					out.Status, out.Message = "unreadable", "PenguPool cannot read this folder."
				} else if len(ents) == 0 {
					out.Status, out.Message = "available", "This folder is empty and ready for the new helper."
				} else {
					out.Status, out.Message = "exists", "This folder is not empty. Choose an empty folder or enter a new name."
				}
			} else {
				out.Status, out.Message = "exists", "This destination already exists. Choose another folder name."
			}
			return out, nil
		case errors.Is(err, syscall.ENOTDIR):
			for parent := filepath.Dir(path); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
				if fi, e := os.Stat(parent); e == nil && !fi.IsDir() {
					out.Status, out.Message = "file", parent+" is a file, not a folder."
					return out, nil
				}
			}
			out.Status, out.Message = "unreadable", "PenguPool cannot access this destination."
			return out, nil
		case !errors.Is(err, fs.ErrNotExist):
			out.Status, out.Message = "unreadable", "PenguPool cannot access this destination."
			return out, nil
		}
		for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
			fi, err := os.Stat(parent)
			if err == nil {
				if !fi.IsDir() {
					out.Status, out.Message = "file", parent+" is a file, not a folder."
				} else if syscall.Access(parent, 3) != nil { // W_OK | X_OK
					out.Status, out.Message = "unreadable", "PenguPool cannot create a folder in "+parent+"."
				} else {
					out.Status, out.Message = "available", "A new folder will be created here."
				}
				return out, nil
			}
			if !errors.Is(err, fs.ErrNotExist) || parent == filepath.Dir(parent) {
				out.Status, out.Message = "unreadable", "PenguPool cannot access the parent folder."
				return out, nil
			}
		}
	}

	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		out.Status, out.Message = "missing", "This folder does not exist."
		return out, nil
	case err != nil:
		out.Status, out.Message = "unreadable", "PenguPool cannot access this folder."
		return out, nil
	case !fi.IsDir():
		out.Status, out.Message = "file", "This path is a file. Choose a folder."
		return out, nil
	}
	f, err := os.Open(path)
	if err == nil {
		f.Close()
		err = syscall.Access(path, 1) // X_OK
	}
	if err != nil {
		out.Status, out.Message = "unreadable", "PenguPool does not have permission to open this folder."
		return out, nil
	}
	out.Status = "ready"
	out.Git = exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--git-dir").Run() == nil
	if out.Git {
		out.Message = "Git repository"
	} else {
		out.Message = "Folder found"
	}
	if in.Mode == "worktree" {
		branches, _ := p.repoBranches(ctx, pathIn{Path: path})
		if !out.Git {
			out.Message = "This folder is not a Git repository. Choose a Git repository for a worktree."
		} else if bs, ok := branches.([]string); ok && len(bs) == 0 {
			out.Message = "This Git repository has no branches yet. Make a first commit to create a worktree."
		}
	}
	if in.Mode == "helper" {
		if files, _, err := scanSkills(path); err == nil {
			n := len(files)
			out.Skills = &n
		}
	}
	if p.st != nil {
		out.Busy = p.busyFolder(path)
	}
	return out, nil
}

// fs.defaults gives the picker the host's home and the default location for new helpers. Owner only.
func (p *Pool) fsDefaults(_ context.Context, _ struct{}) (any, error) {
	home, _ := os.UserHomeDir()
	return map[string]string{"home": home, "helpers": filepath.Join(p.st.Dir(), "helpers")}, nil
}
