package taskengine

import (
	"path/filepath"
	"testing"
)

func TestWorkRecoveryRejectsMalformedScopeCursorAndConfirmation(t *testing.T) {
	for _, mode := range []string{"cursor", "scope", "confirmation", "status"} {
		t.Run(mode, func(t *testing.T) {
			task := actionTask()
			s := newState()
			s.Runs = []Run{{ID: "run", ProviderID: task.ProviderID, AccountIDs: []string{task.AccountID}, Status: StatusQueued}}
			work := runWork{Tasks: []Task{task}, Status: StatusSkipped}
			switch mode {
			case "cursor":
				work.Next = 2
			case "scope":
				work.Tasks[0].AccountID = "foreign"
			case "confirmation":
				work.Confirmed = map[string]bool{"invalid": true}
			case "status":
				work.Status = "invalid"
			}
			s.Work["run"] = work
			path := filepath.Join(t.TempDir(), "state.json")
			if err := writeState(path, s); err != nil {
				t.Fatal(err)
			}
			if _, err := readState(path); err == nil {
				t.Fatal("malformed durable work accepted")
			}
		})
	}
}
