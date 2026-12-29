//go:build unix

package runner

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/j75689/cueflow/internal/acpdrive"
	"github.com/j75689/cueflow/internal/runnerapi"
)

// A third signal stops the runner at once, even with a job that does not end when it is canceled. The runner
// runs in a child process (this test binary again), since that signal kills it.
func TestThirdSignalStopsAtOnce(t *testing.T) {
	if cfg := os.Getenv("CUEFLOW_TEST_THIRD_SIGNAL_CONFIG"); cfg != "" {
		executeJob = func(*Runner, context.Context, runnerapi.Job, *sink) acpdrive.Result {
			fmt.Println("job started")
			time.Sleep(time.Minute) // ignores the cancel
			return acpdrive.Result{}
		}
		err := Main([]string{"run", "--config", cfg}, "1.0.0")
		fmt.Println("runner returned:", err)
		os.Exit(0)
	}

	srv := &jobServer{jobs: []runnerapi.Job{{ID: "job-a"}}}
	cfg := writeConfig(t, fmt.Sprintf(`{"url":%q,"token":"t","poll_interval":1,"shutdown_grace":600}`, srv.start(t).URL))
	cmd := exec.Command(os.Args[0], "-test.run=^TestThirdSignalStopsAtOnce$")
	cmd.Env = append(os.Environ(), "CUEFLOW_TEST_THIRD_SIGNAL_CONFIG="+cfg, "CUEFLOW_RUNNER_SHUTDOWN_GRACE=")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	lines := bufio.NewScanner(stdout)
	if !lines.Scan() || lines.Text() != "job started" {
		t.Fatalf("the child did not start the job: %q", lines.Text())
	}
	exited := make(chan error, 1)
	go func() {
		for lines.Scan() {
			t.Log("child:", lines.Text())
		}
		exited <- cmd.Wait()
	}()

	for i := range 2 {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-exited:
			t.Fatalf("signal %d stopped the runner (%v); only a third may", i+1, err)
		case <-time.After(300 * time.Millisecond):
		}
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
		ws := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
			t.Fatalf("the runner ended with %s, want killed by SIGTERM", strings.TrimSpace(cmd.ProcessState.String()))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a third signal did not stop the runner")
	}
}
