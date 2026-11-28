package taskengine_test

import (
	"path/filepath"
	"testing"
	"time"
	"workbuddy2api/internal/taskengine"
)

func TestWeeklyScheduleNextMondayAndRestart(t *testing.T) {
	s := taskengine.Schedule{ID: "weekly", ProviderID: "fake", TaskKey: "task-a", Enabled: true, Hours: []int{0}, Minute: 5, Weekdays: []int{1}, Timezone: "Asia/Shanghai"}
	for _, tc := range []struct{ after, want string }{{"2026-11-29T00:00:00+08:00", "2026-11-30T00:05:00+08:00"}, {"2026-11-30T00:05:00+08:00", "2026-12-07T00:05:00+08:00"}, {"2026-12-01T09:00:00+08:00", "2026-12-07T00:05:00+08:00"}} {
		got := taskengine.NextFire(s, parseBehaviorTime(t, tc.after))
		if !got.Equal(parseBehaviorTime(t, tc.want)) {
			t.Fatalf("next=%v want=%s", got, tc.want)
		}
	}
	path := filepath.Join(t.TempDir(), "state.json")
	e := openBehaviorEngine(t, taskengine.Options{Path: path})
	registerBehavior(t, e, "fake", singleAdapter(syntheticTask("fake", "account-a", "task-a")))
	if _, err := e.SaveSchedule(s); err != nil {
		t.Fatal(err)
	}
	s.Weekdays[0] = 2
	if e.Schedules()[0].Weekdays[0] != 1 {
		t.Fatal("caller aliased stored weekdays")
	}
	e.Close()
	r, err := taskengine.Open(taskengine.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Schedules()[0].Weekdays[0] != 1 {
		t.Fatal("weekday lost after restart")
	}
}
func TestInvalidWeekdaysFailAtWriteAndNextFire(t *testing.T) {
	for _, days := range [][]int{{-1}, {7}, {1, 1}} {
		e := openBehaviorEngine(t, taskengine.Options{Path: filepath.Join(t.TempDir(), "state.json")})
		registerBehavior(t, e, "fake", singleAdapter(syntheticTask("fake", "a", "task-a")))
		s := taskengine.Schedule{ID: "weekly", ProviderID: "fake", TaskKey: "task-a", Enabled: true, Hours: []int{1}, Timezone: "UTC", Weekdays: days}
		if _, err := e.SaveSchedule(s); err == nil {
			t.Fatal("invalid weekday saved")
		}
		if !taskengine.NextFire(s, time.Now()).IsZero() {
			t.Fatal("invalid weekday scheduled")
		}
		if _, err := e.ImportDefaultSchedulesOnce("weekly-v1", []taskengine.Schedule{s}); err == nil {
			t.Fatal("invalid weekday imported")
		}
	}
}
