package clock_test

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
)

func TestSystem_ReturnsUTC(t *testing.T) {
	t.Parallel()
	now := clock.System{}.Now()
	if now.Location() != time.UTC {
		t.Fatalf("System.Now() location = %v, want UTC", now.Location())
	}
	if d := time.Since(now); d < -time.Minute || d > time.Minute {
		t.Fatalf("System.Now() = %v is not close to wall clock", now)
	}
}

func TestFake_ManualAdvanceAndSet(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	f := clock.NewFake(start)
	if got := f.Now(); !got.Equal(start) {
		t.Fatalf("fake Now() = %v, want %v", got, start)
	}
	f.Advance(2 * time.Hour)
	if got, want := f.Now(), start.Add(2*time.Hour); !got.Equal(want) {
		t.Fatalf("after Advance: Now() = %v, want %v", got, want)
	}
	next := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	f.Set(next)
	if got := f.Now(); !got.Equal(next) {
		t.Fatalf("after Set: Now() = %v, want %v", got, next)
	}
}

func TestFake_IsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	f := clock.NewFake(time.Now().UTC())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			f.Advance(time.Millisecond)
			_ = f.Now()
		}
	}()
	for i := 0; i < 1000; i++ {
		_ = f.Now()
	}
	<-done
}
