package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MrDHat/noma/internal/api"
)

func setupAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	// No server: reports go nowhere.
	return &Agent{Dir: dir, sendStatus: func(context.Context, api.AgentStatus) error { return nil }}, repo
}

func TestSetupRunsOnceAndResumesAfterAFailure(t *testing.T) {
	a, repo := setupAgent(t)
	log := filepath.Join(repo, "log")
	cmds := []string{"echo one >> log", "test -f ok || { echo broken; exit 3; }", "echo three >> log"}

	err := a.runSetup(context.Background(), repo, cmds)
	if err == nil || !strings.Contains(err.Error(), "setup failed: 2/3") || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("want the second command's failure with its output, got %v", err)
	}
	// Fixed, and started again: it resumes at the command that failed.
	if err := os.WriteFile(filepath.Join(repo, "ok"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.runSetup(context.Background(), repo, cmds); err != nil {
		t.Fatal(err)
	}
	// A third start skips the list that ran in full.
	if err := a.runSetup(context.Background(), repo, cmds); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, log); got != "one\nthree\n" {
		t.Errorf("commands ran %q, want each once", got)
	}
	// A changed list runs from the start.
	if err := a.runSetup(context.Background(), repo, append(cmds, "true")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, log); got != "one\nthree\none\nthree\n" {
		t.Errorf("a changed list ran %q", got)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A cancelled setup command takes what it started with it, so nothing keeps
// writing to the workspace after setup is reported failed.
func TestSetupCancelKillsTheCommandsChildren(t *testing.T) {
	a, repo := setupAgent(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	err := a.runSetup(ctx, repo, []string{"(sleep 1; touch late) & wait"})
	if err == nil || !strings.HasPrefix(err.Error(), api.SetupFailed) {
		t.Fatalf("want a setup failure, got %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(repo, "late")); !os.IsNotExist(err) {
		t.Fatalf("the command's child kept running after the cancel: %v", err)
	}
}

// A progress record that can't be saved is a setup failure, so noma start
// can run setup again.
func TestSetupSaveFailureIsASetupFailure(t *testing.T) {
	a, repo := setupAgent(t)
	if err := os.Mkdir(filepath.Join(a.Dir, setupFile+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := a.runSetup(context.Background(), repo, []string{"true"})
	if err == nil || !strings.HasPrefix(err.Error(), api.SetupFailed) {
		t.Fatalf("want a setup failure, got %v", err)
	}
}

// A long command and long output still fit in a status message, which keeps
// the end of the output: the part that says why.
func TestSetupFailureFitsAStatus(t *testing.T) {
	a, repo := setupAgent(t)
	var reports []api.AgentStatus
	a.sendStatus = func(_ context.Context, st api.AgentStatus) error { reports = append(reports, st); return nil }
	long := "true " + strings.Repeat("x", 20<<10) + "; for i in $(seq 1 300); do echo line $i; done; echo the-reason; exit 1"
	err := a.runSetup(context.Background(), repo, []string{long})
	if err == nil {
		t.Fatal("want a failure")
	}
	msg := err.Error()
	if len(msg) > maxSetupMessage || !strings.HasPrefix(msg, api.SetupFailed) || !strings.HasSuffix(msg, "the-reason") {
		t.Fatalf("message (%d bytes) = %q", len(msg), msg)
	}
	for _, st := range reports {
		if len(st.Message) > maxSetupMessage {
			t.Fatalf("a %d-byte status message", len(st.Message))
		}
	}
}
