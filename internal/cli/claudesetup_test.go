package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MrDHat/noma/internal/api"
)

func TestPackClaudeSetup(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".claude")
	outside := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Packed through a link to home, as when $HOME is one: the links that
	// stay inside the setup still count as inside.
	alias := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "CLAUDE.md"), "Be brief.\n")
	write(filepath.Join(root, "settings.json"), `{"hooks": "`+alias+`/bin/hook"}`)
	write(filepath.Join(root, "skills", "review", "SKILL.md"), "review things\n")
	write(filepath.Join(root, "skills", "review", ".git", "HEAD"), "ref\n")
	write(filepath.Join(root, ".credentials.json"), "secret\n")
	write(filepath.Join(root, "history.jsonl"), "private\n")
	write(filepath.Join(outside, "evil.md"), "outside\n")
	for link, target := range map[string]string{
		"evil.md": filepath.Join(outside, "evil.md"),
		"leak":    "../.credentials.json", // inside ~/.claude, but not a setup item
		"ok.md":   "../CLAUDE.md",
	} {
		if err := os.Symlink(target, filepath.Join(root, "skills", link)); err != nil {
			t.Fatal(err)
		}
	}

	archive, warnings, err := packClaudeSetup(alias)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	want := []string{"CLAUDE.md", "settings.json", "skills/", "skills/ok.md", "skills/review/", "skills/review/SKILL.md"}
	if !slices.Equal(names, want) {
		t.Errorf("packed %q, want %q", names, want)
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "settings.json mentions") || !strings.Contains(joined, "skills/evil.md") ||
		!strings.Contains(joined, "skills/leak") {
		t.Errorf("warnings %q should flag the laptop path and both links", warnings)
	}
	if strings.Contains(string(unpacked(t, archive)), "secret") {
		t.Error("the login was packed")
	}
}

func TestPackClaudeSetupWithNoClaudeDir(t *testing.T) {
	archive, warnings, err := packClaudeSetup(t.TempDir())
	if err != nil || len(warnings) != 0 || len(archive) == 0 {
		t.Fatalf("got %d bytes, %q, %v; want an empty archive", len(archive), warnings, err)
	}
}

func unpacked(t *testing.T, archive []byte) []byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A setup bigger unpacked than the agent takes is refused before upload,
// and before the big file is read.
func TestPackClaudeSetupTooLargeUnpacked(t *testing.T) {
	home := t.TempDir()
	skills := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(skills, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(skills, "big"))
	if err != nil {
		t.Fatal(err)
	}
	// Sparse: it takes no disk, and zeros pack to almost nothing.
	if err := f.Truncate(api.MaxClaudeSetupUnpacked + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, _, err := packClaudeSetup(home); err == nil {
		t.Fatal("packed a setup the agent would refuse")
	}
}
