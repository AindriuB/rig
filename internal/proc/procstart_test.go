package proc

import (
	"os"
	"testing"
)

func TestStartTimeOwnProcess(t *testing.T) {
	a, alive, err := StartTime(os.Getpid())
	if err != nil || !alive {
		t.Fatalf("StartTime(self) = %d, %v, %v", a, alive, err)
	}
	b, _, _ := StartTime(os.Getpid())
	if a != b {
		t.Fatalf("start time changed: %d then %d", a, b)
	}
}
