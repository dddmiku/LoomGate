package usage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestModelMergeBoundAcrossFlushCyclesAndInstances(t *testing.T) {
	for _, writers := range []int{1, 2} {
		t.Run(fmt.Sprintf("writers_%d", writers), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.json")
			var stores []*Store
			for i := 0; i < writers; i++ {
				s, err := Open(path, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				stores = append(stores, s)
				t.Cleanup(func() { _ = s.Close() })
			}
			at := time.Now()
			var want Totals
			for i := 0; i < maxModelsPerKey+4; i++ {
				store := stores[i%writers]
				outcome := Outcome{Failed: i%2 == 0, Unreported: i%3 == 0}
				store.RecordOutcome("fixture-key", "fixture", "redacted", fmt.Sprintf("cn:fixture-%03d", i), i+1, 1, 1, 0.5, true, outcome, at)
				want.add(i+1, 1, 1, 0.5, true, outcome)
				if err := store.Flush(); err != nil {
					t.Fatal(err)
				}
			}
			for _, store := range stores {
				view := store.Snapshot()
				if view.Totals != want || len(view.Keys) != 1 || view.Keys[0].Totals != want || len(view.Keys[0].Models) > maxModelsPerKey {
					t.Fatal("snapshot exceeded model bound or changed aggregate usage")
				}
				if len(view.Keys[0].DayModels) != 1 || len(view.Keys[0].DayModels[0].Models) > maxModelsPerKey || view.Keys[0].Days[0].Totals != want {
					t.Fatal("daily usage changed while trimming model details")
				}
			}
			disk, err := readLedgerSnapshot(path)
			if err != nil {
				t.Fatal(err)
			}
			if disk.Totals != want || disk.Keys["fixture-key"].Totals != want || len(disk.Keys["fixture-key"].Models) > maxModelsPerKey {
				t.Fatal("persisted merge resurrected evicted models or changed aggregate totals")
			}
			reopened, err := Open(path, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if got := reopened.Snapshot(); got.Totals != want || len(got.Keys[0].Models) > maxModelsPerKey {
				t.Fatal("reopen lost bounded model usage")
			}
		})
	}
}

func TestModelMergeBoundIncludesNewAndUntouchedKeys(t *testing.T) {
	makeRecord := func() *keyRecord {
		r := &keyRecord{Models: map[string]*Totals{}, Totals: Totals{Requests: 300, TotalTokens: 12345}}
		for i := 0; i < maxModelsPerKey+3; i++ {
			r.Models[fmt.Sprintf("fixture-%03d", i)] = &Totals{Requests: 1, TotalTokens: int64(i)}
		}
		return r
	}
	base := document{Keys: map[string]*keyRecord{"untouched": makeRecord()}}
	delta := document{Keys: map[string]*keyRecord{"new": makeRecord()}}
	merged := addDocument(base, delta)
	for _, id := range []string{"untouched", "new"} {
		if len(merged.Keys[id].Models) > maxModelsPerKey || merged.Keys[id].Totals.TotalTokens != 12345 {
			t.Fatal("merge omitted a key branch or changed aggregate counters")
		}
	}
}
