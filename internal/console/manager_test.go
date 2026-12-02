package console

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type fakeQMPSession struct {
	closeCount *int
}

func (s *fakeQMPSession) Execute(string, any) error { return nil }
func (s *fakeQMPSession) Query(string, any) (json.RawMessage, error) {
	return json.RawMessage(`[]`), nil
}
func (s *fakeQMPSession) Screendump(string) (string, error) { return "ppm", nil }
func (s *fakeQMPSession) Close() error {
	(*s.closeCount)++
	return nil
}

func TestNormalizeKeyCodeAndModifiers(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: " Escape ", want: "esc"},
		{input: "Enter", want: "ret"},
		{input: "space", want: "spc"},
		{input: "pageup", want: "page_up"},
	}
	for _, tt := range tests {
		got, err := normalizeKeyCode(tt.input)
		if err != nil || got != tt.want {
			t.Fatalf("normalizeKeyCode(%q) = %q, %v, want %q", tt.input, got, err, tt.want)
		}
	}
	if got, err := normalizeModifier("command"); err != nil || got != "meta_l" {
		t.Fatalf("command modifier = %q, %v", got, err)
	}
	if _, err := normalizeKeyCode("bad key"); err == nil {
		t.Fatal("expected invalid qcode characters to be rejected")
	}
	if _, err := normalizeModifier("made up"); err == nil {
		t.Fatal("expected unsupported modifiers to be rejected")
	}
}

func TestManagerSerializesOperationsPerVM(t *testing.T) {
	m := NewManager()
	firstStarted := make(chan struct{})
	firstRelease := make(chan struct{})
	secondStarted := make(chan struct{})
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)

	go func() {
		firstDone <- m.withVM(context.Background(), `C:\vms\one`, func() error {
			close(firstStarted)
			<-firstRelease
			return nil
		})
	}()
	<-firstStarted
	go func() {
		secondDone <- m.withVM(context.Background(), `c:\VMS\ONE`, func() error {
			close(secondStarted)
			return nil
		})
	}()

	select {
	case <-secondStarted:
		t.Fatal("second operation entered while the first operation held the VM console")
	case <-time.After(30 * time.Millisecond):
	}
	close(firstRelease)
	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		t.Fatal("second operation did not enter after the first released the console")
	}
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
}

func TestManagerLetsDifferentVMsRunConcurrently(t *testing.T) {
	m := NewManager()
	started := make(chan string, 2)
	blocked := make(chan struct{})
	done := make(chan error, 2)
	for _, vmDir := range []string{`C:\vms\one`, `C:\vms\two`} {
		go func(vmDir string) {
			done <- m.withVM(context.Background(), vmDir, func() error {
				started <- vmDir
				<-blocked
				return nil
			})
		}(vmDir)
	}
	first := <-started
	second := <-started
	if first == second {
		t.Fatalf("both operations used the same VM lock: %q", first)
	}
	close(blocked)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestManagerCanceledWaitDoesNotLeakVMLock(t *testing.T) {
	m := NewManager()
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.withVM(context.Background(), `C:\vms\one`, func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.withVM(ctx, `C:\vms\one`, func() error { return nil }); err == nil {
		t.Fatal("expected canceled console wait to fail")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := m.withVM(context.Background(), `C:\vms\one`, func() error { return nil }); err != nil {
		t.Fatalf("console lock remained blocked: %v", err)
	}
}

func TestManagerReusesAndForgetsQMPConnection(t *testing.T) {
	m := NewManager()
	dials := 0
	closes := 0
	m.dial = func(context.Context, string) (qmpSession, error) {
		dials++
		return &fakeQMPSession{closeCount: &closes}, nil
	}

	for range 2 {
		if err := m.PressKey(context.Background(), `C:\vms\one`, "a"); err != nil {
			t.Fatalf("PressKey: %v", err)
		}
	}
	if dials != 1 || closes != 0 {
		t.Fatalf("after repeated operations: dials=%d closes=%d, want 1 and 0", dials, closes)
	}
	if err := m.Forget(context.Background(), `C:\vms\one`); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if closes != 1 {
		t.Fatalf("Close called %d times, want 1", closes)
	}
	if err := m.PressKey(context.Background(), `C:\vms\one`, "b"); err != nil {
		t.Fatalf("PressKey after Forget: %v", err)
	}
	if dials != 2 {
		t.Fatalf("dial count after Forget = %d, want 2", dials)
	}
	m.Close()
	if closes != 2 {
		t.Fatalf("Close called %d times after manager Close, want 2", closes)
	}
}
