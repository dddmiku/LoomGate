package taskengine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Syntax corruption is isolated so the gateway can still boot and the console
// can repair it. Legacy pending-verification fields from older state files are
// ignored on open: they must not block tasks or fail the store validation.
func TestCorruptStoreIsIsolatedAndLegacyPendingFieldsAreIgnored(t *testing.T) {
	t.Run("syntax_corruption_is_isolated", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "task-engine.json")
		if err := os.WriteFile(path, []byte("{not valid json"), 0600); err != nil {
			t.Fatal(err)
		}
		e, err := Open(Options{Path: path})
		if err != nil {
			t.Fatalf("syntax corruption blocked startup: %v", err)
		}
		defer e.Close()
		if len(e.Schedules()) != 0 || len(e.Runs()) != 0 {
			t.Fatal("corrupt store produced phantom state")
		}
		backup, err := os.ReadFile(path + ".corrupt")
		if err != nil || string(backup) != "{not valid json" {
			t.Fatalf("original corrupt bytes were not preserved: %v", err)
		}
	})
	t.Run("legacy_pending_fields_are_ignored", func(t *testing.T) {
		task := actionTask()
		key := taskKey(task)
		doc, _ := json.Marshal(map[string]any{
			"version": 4, "schedules": map[string]any{}, "runs": []any{}, "completed": map[string]any{},
			"uncertain":              map[string]any{key: "claim"},
			"uncertain_at":           map[string]any{key: "2026-12-10T13:21:24Z"},
			"pending_tasks":          map[string]any{key: task},
			"receipts":               map[string]any{key: map[string]any{"attempt": "00000000000000000000000000000001", "stage": "claim", "binding": "x"}},
			"attempts":               map[string]any{key: map[string]any{"attempt": "00000000000000000000000000000001", "stage": "claim", "binding": "x"}},
			"future_field":           map[string]any{"kept_by_other_writer": true},
			"offline_migration_hold": false,
		})
		path := filepath.Join(t.TempDir(), "tasks.json")
		if err := os.WriteFile(path, doc, 0600); err != nil {
			t.Fatal(err)
		}
		e, err := Open(Options{Path: path})
		if err != nil {
			t.Fatalf("legacy pending fields blocked startup: %v", err)
		}
		defer e.Close()
		if len(e.Runs()) != 0 {
			t.Fatal("legacy pending state produced phantom runs")
		}
	})
}
