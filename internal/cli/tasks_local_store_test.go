package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalTaskRecoversPublishedResultAfterWorkerExit(t *testing.T) {
	const id = "task_0123456789abcdef_0123456789abcdef"
	dir := filepath.Join(t.TempDir(), id)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeLocalTaskFile(filepath.Join(dir, "worker.lock"), nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	running := localTaskState{ID: id, State: "running", Created: now,
		Deadline: now.Add(time.Minute), InvocationAttempted: true}
	if err := saveLocalTaskState(dir, running); err != nil {
		t.Fatal(err)
	}
	finished := running
	finished.State, finished.ResultAvailable = "succeeded", true
	if err := publishLocalTaskResult(dir, finished, []byte(`{"ok":true,"data":{"value":42}}`)); err != nil {
		t.Fatal(err)
	}
	// The worker has exited and failed to replace the running state file.
	observed, err := observeLocalTask(dir, id)
	if err != nil || observed.State != "succeeded" || !observed.ResultAvailable {
		t.Fatalf("observed=%+v err=%v", observed, err)
	}
	stored, err := loadLocalTaskState(dir, id)
	if err != nil || stored.State != "succeeded" || !stored.ResultAvailable {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
}
