package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/MrDHat/noma/internal/api"
)

// claudeSetupItems are what of ~/.claude a workspace gets (M3.5-5): the
// user's instructions, skills and settings. Nothing else, so no login,
// history or project state leaves the laptop.
var claudeSetupItems = []string{"CLAUDE.md", "settings.json", "skills"}

// packClaudeSetup packs the user's Claude setup from home/.claude as a
// tar.gz. It skips .git directories and symlinks to anything but the setup
// items themselves, and warns about files that mention this machine's home
// directory, which workspaces don't have.
func packClaudeSetup(home string) (archive []byte, warnings []string, err error) {
	root := filepath.Join(home, ".claude")
	// Links resolve to canonical paths, so the root they are checked
	// against must be canonical too (home or ~/.claude may be a link).
	real, err := filepath.EvalSymlinks(root)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		real = root
	default:
		return nil, nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	var total int64
	add := func(path string, d fs.DirEntry) error {
		rel, _ := filepath.Rel(root, path)
		name := filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755})
		}
		info, err := os.Stat(path) // follows a symlink
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("skipped %s: %v", name, err))
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			// A link may only point at what would be packed anyway, so
			// one to .credentials.json or history can't carry it out.
			target, err := filepath.EvalSymlinks(path)
			if err != nil || !setupItem(real, target) || info.IsDir() {
				warnings = append(warnings, fmt.Sprintf("skipped %s: a link to a directory or to something other than CLAUDE.md, settings.json or skills", name))
				return nil
			}
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		// Checked before reading, so a huge file is never read whole.
		if total += info.Size(); total > api.MaxClaudeSetupUnpacked {
			return fmt.Errorf("your Claude setup's files are over %d MiB", api.MaxClaudeSetupUnpacked>>20)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(home+"/")) {
			warnings = append(warnings, fmt.Sprintf("%s mentions %s, which workspaces don't have", name, home))
		}
		mode := int64(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: int64(len(b))}); err != nil {
			return err
		}
		_, err = tw.Write(b)
		return err
	}
	for _, item := range claudeSetupItems {
		path := filepath.Join(root, item)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return add(p, d)
		}); err != nil {
			return nil, warnings, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, warnings, err
	}
	if err := gz.Close(); err != nil {
		return nil, warnings, err
	}
	if buf.Len() > api.MaxClaudeSetup {
		return nil, warnings, fmt.Errorf("your Claude setup is %d KiB packed; at most %d KiB", buf.Len()>>10, api.MaxClaudeSetup>>10)
	}
	return buf.Bytes(), warnings, nil
}

// setupItem reports whether path, under the canonical ~/.claude root, is
// one of the setup items or inside skills, outside any .git directory.
func setupItem(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	if rel == "CLAUDE.md" || rel == "settings.json" {
		return true
	}
	if !strings.HasPrefix(rel, "skills/") {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".git" {
			return false
		}
	}
	return true
}

// sendClaudeSetup uploads the user's Claude setup, which workspaces copy
// into their ~/.claude when they start. A problem packing it is only a
// warning: workspaces keep the copy from last time.
func sendClaudeSetup(ctx context.Context, c *Client, stdout io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stdout, "warning: not copying your Claude setup: %v; workspaces keep the last copy\n", err)
		return nil
	}
	archive, warnings, err := packClaudeSetup(home)
	for _, w := range warnings {
		fmt.Fprintln(stdout, "warning: Claude setup:", w)
	}
	if err != nil {
		fmt.Fprintf(stdout, "warning: not copying your Claude setup: %v; workspaces keep the last copy\n", err)
		return nil
	}
	return c.PutClaudeSetup(ctx, archive)
}
