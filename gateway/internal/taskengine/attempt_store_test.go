package taskengine

import (
	"encoding/json"
	"strings"
	"testing"
)

// ActionReference is the engine-issued attempt identity for one stage. It must
// stay private and stage-bound; providers use it to bind private recovery
// journals without exposing it through task JSON.
func TestActionReferencePrivatePersistedAndBoundToStage(t *testing.T) {
	task := actionTask()
	task.actionAttempt = "0123456789abcdef0123456789abcdef"
	task.actionStage = StageExecute
	ref := ActionReference(task, StageExecute)
	if len(ref) != 64 || ActionReference(task, StageClaim) != "" {
		t.Fatal("reference not stage bound")
	}
	raw, _ := json.Marshal(task)
	if strings.Contains(string(raw), ref) || strings.Contains(string(raw), task.actionAttempt) {
		t.Fatal("internal reference exposed by task JSON")
	}
}
