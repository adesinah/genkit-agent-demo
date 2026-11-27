// Package sandbox confines the agent's file operations to one directory.
//
// Both agents in this repo (the from-scratch one and the Genkit one) use it,
// so the demo can never read or write outside the playground folder.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Dir is a directory the agent is allowed to work in.
type Dir struct {
	Root string
}

// New returns a sandbox rooted at root, which must exist.
func New(root string) (*Dir, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("sandbox root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("sandbox root %q is not a directory", abs)
	}
	return &Dir{Root: abs}, nil
}

// Resolve maps a path relative to the sandbox root to an absolute path that
// is guaranteed to stay inside the root ("../../etc/passwd" becomes
// "<root>/etc/passwd"). Symlinks inside the root are not followed specially;
// keep the playground free of them.
func (d *Dir) Resolve(rel string) string {
	return filepath.Join(d.Root, filepath.Clean("/"+rel))
}

// ReadFile returns the contents of a file.
func (d *Dir) ReadFile(rel string) (string, error) {
	b, err := os.ReadFile(d.Resolve(rel))
	if err != nil {
		return "", d.clean(err)
	}
	return string(b), nil
}

// ListFiles walks a directory and returns paths relative to the root.
// Directories end in "/".
func (d *Dir) ListFiles(rel string) ([]string, error) {
	start := d.Resolve(rel)
	var out []string
	err := filepath.WalkDir(start, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && (e.Name() == ".git" || e.Name() == "node_modules") {
			return filepath.SkipDir
		}
		r, err := filepath.Rel(d.Root, p)
		if err != nil || r == "." {
			return err
		}
		if e.IsDir() {
			r += "/"
		}
		out = append(out, filepath.ToSlash(r))
		return nil
	})
	if err != nil {
		return nil, d.clean(err)
	}
	return out, nil
}

// EditFile replaces every occurrence of oldStr with newStr. If the file does
// not exist and oldStr is empty, the file is created with newStr as its
// content. These are the edit_file semantics from the Amp post.
func (d *Dir) EditFile(rel, oldStr, newStr string) (string, error) {
	if rel == "" {
		return "", errors.New("path is required")
	}
	if oldStr == newStr {
		return "", errors.New("old_str and new_str must differ")
	}
	p := d.Resolve(rel)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) && oldStr == "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", d.clean(err)
		}
		if err := os.WriteFile(p, []byte(newStr), 0o644); err != nil {
			return "", d.clean(err)
		}
		return "created " + rel, nil
	}
	if err != nil {
		return "", d.clean(err)
	}
	if oldStr == "" {
		return "", fmt.Errorf("%s already exists; old_str must not be empty", rel)
	}
	content := string(b)
	if !strings.Contains(content, oldStr) {
		return "", fmt.Errorf("old_str not found in %s", rel)
	}
	if err := os.WriteFile(p, []byte(strings.ReplaceAll(content, oldStr, newStr)), 0o644); err != nil {
		return "", d.clean(err)
	}
	return "edited " + rel, nil
}

var pkgPattern = regexp.MustCompile(`^\./[A-Za-z0-9_./-]*$`)

// RunTests runs `go test` on a package pattern such as "./..." inside the
// sandbox, with a timeout, and returns the combined output.
func (d *Dir) RunTests(ctx context.Context, pkg string) (string, error) {
	if pkg == "" {
		pkg = "./..."
	}
	if !pkgPattern.MatchString(pkg) || strings.Contains(pkg, "..") && pkg != "./..." {
		return "", fmt.Errorf("invalid package pattern %q; use something like ./... or ./calc", pkg)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", pkg)
	cmd.Dir = d.Root
	out, err := cmd.CombinedOutput()
	s := string(out)
	if len(s) > 4000 {
		s = s[:4000] + "\n…(truncated)"
	}
	if err != nil {
		// A failing test is a normal result for the model to read, not a tool error.
		return "FAIL\n" + s, nil
	}
	return s, nil
}

// clean strips the absolute root from error messages so the model sees
// project-relative paths.
func (d *Dir) clean(err error) error {
	return errors.New(strings.ReplaceAll(err.Error(), d.Root+string(filepath.Separator), ""))
}
