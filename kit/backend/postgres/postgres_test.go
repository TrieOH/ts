package postgres

import (
	"context"
	"slices"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

func TestPending(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/001_create_todos.sql":     {},
		"migrations/002_add_todo_details.sql": {},
		"migrations/010_add_todo_owner.sql":   {},
		"migrations/.gitkeep":                 {},
		"migrations/003_not_a_migration.txt":  {},
	}
	got, err := Pending(fsys, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"002_add_todo_details", "010_add_todo_owner"}; !slices.Equal(got, want) {
		t.Errorf("Pending(1) = %v, want %v", got, want)
	}
	got, _ = Pending(fsys, 10)
	if len(got) != 0 {
		t.Errorf("Pending(10) = %v, want none", got)
	}
}

func TestAfterBootRunsOnceAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ran := 0
		boot, end := context.WithCancel(t.Context())
		stop := afterBoot(boot, func(ctx context.Context) {
			if ctx.Err() == nil {
				ran++
			}
		})
		end() // the boot's context ending doesn't stop the check
		time.Sleep(checkDelay - time.Millisecond)
		synctest.Wait()
		if ran != 0 {
			t.Fatal("the check ran during the boot")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		stop()
		if ran != 1 {
			t.Errorf("the check ran %d times, want 1", ran)
		}

		stop = afterBoot(t.Context(), func(context.Context) { ran++ })
		stop()
		if ran != 1 {
			t.Error("a stopped check still ran")
		}
	})
}
