package command

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func sh(script string) Cmd {
	return Cmd{Name: "sh", Args: []string{"-c", script}}
}

func TestLines(t *testing.T) {
	var got []string
	err := NewRunner(1).Lines(context.Background(), sh(`printf 'a\n\nb'`), func(l []byte) bool {
		got = append(got, string(l))
		return true
	})
	if err != nil || strings.Join(got, "|") != "a||b" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestLongLineIsTruncated(t *testing.T) {
	var sizes []int
	err := NewRunner(1).Lines(context.Background(), sh(`head -c 200000 /dev/zero | tr '\0' x; echo; echo ok`), func(l []byte) bool {
		sizes = append(sizes, len(l))
		return true
	})
	if err != nil || len(sizes) != 2 || sizes[0] != maxLine || sizes[1] != 2 {
		t.Fatalf("got %v, %v", sizes, err)
	}
}

func TestStopKillsProgram(t *testing.T) {
	n := 0
	start := time.Now()
	err := NewRunner(1).Lines(context.Background(), Cmd{Name: "yes"}, func([]byte) bool {
		n++
		return n < 200
	})
	if err != nil || n != 200 || time.Since(start) > 5*time.Second {
		t.Fatalf("n=%d err=%v after %v", n, err, time.Since(start))
	}
}

func TestCancelKillsProgramAndFreesSlot(t *testing.T) {
	r := NewRunner(1)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := r.Lines(ctx, Cmd{Name: "sleep", Args: []string{"30"}}, func([]byte) bool { return true })
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
	if err := r.Lines(context.Background(), sh("true"), nil); err != nil {
		t.Fatalf("slot not released: %v", err)
	}
}

func TestWaitingForSlotHonoursCancel(t *testing.T) {
	r := NewRunner(1)
	r.slots <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Lines(ctx, sh("true"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestExitError(t *testing.T) {
	err := NewRunner(1).Lines(context.Background(), sh("echo bad >&2; exit 3"), nil)
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 3 || exit.Stderr != "bad" {
		t.Fatalf("got %v", err)
	}
}
