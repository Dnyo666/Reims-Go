package appwindow

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/guesttools"
)

type captureConsole struct{ Console }

func TestInputQueueKeepsClickBetweenMoves(t *testing.T) {
	q := &inputQueue{ready: make(chan struct{}, 1)}
	for _, event := range []ViewerEvent{
		{Kind: ViewerMouseMove, X: 1},
		{Kind: ViewerMouseMove, X: 2},
		{Kind: ViewerMouseButton, X: 2, Down: true},
		{Kind: ViewerMouseMove, X: 3},
		{Kind: ViewerMouseMove, X: 4},
	} {
		if !q.push(event) {
			t.Fatal("queue unexpectedly full")
		}
	}
	for _, want := range []ViewerEvent{
		{Kind: ViewerMouseMove, X: 2},
		{Kind: ViewerMouseButton, X: 2, Down: true},
		{Kind: ViewerMouseMove, X: 4},
	} {
		select {
		case <-q.ready:
		default:
			t.Fatal("queue did not notify its reader")
		}
		if got := q.pop(); got != want {
			t.Fatalf("event = %+v, want %+v", got, want)
		}
	}
}

func (captureConsole) ScreendumpDisplay(_ context.Context, _ string, path, device string, head int) (string, error) {
	if device != "gfx" || head != 0 {
		return "", ErrNoWindow
	}
	ppm := append([]byte("P6\n8 6\n255\n"), make([]byte, 8*6*3)...)
	return "ppm", os.WriteFile(path, ppm, 0o600)
}

func TestCaptureTracksDisplayedGeometry(t *testing.T) {
	current := guesttools.ActiveWindow{
		ID: 1, AppName: "TextEdit", X: -1, Y: 1, Width: 4, Height: 2, DisplayWidth: 4, DisplayHeight: 3,
	}
	s := &session{
		SessionOptions: SessionOptions{
			Window:  func(time.Duration) (guesttools.ActiveWindow, bool) { return current, true },
			Console: captureConsole{},
		},
		path: filepath.Join(t.TempDir(), "test.ppm"), id: 1,
	}
	frame, err := s.capture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if frame.Image.Bounds() != image.Rect(0, 0, 6, 4) {
		t.Fatalf("crop bounds = %v", frame.Image.Bounds())
	}
	event := ViewerEvent{Kind: ViewerMouseButton, FrameTag: frame.Tag}
	if mapping, ok := s.eventMapping(event); !ok || mapping.crop.Min != image.Pt(0, 2) {
		t.Fatalf("event mapping = %#v, %v", mapping, ok)
	}
	current.X = 1
	if _, ok := s.eventMapping(event); ok {
		t.Fatal("accepted input against a stale window position")
	}
	next, err := s.capture(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if next.Tag == frame.Tag {
		t.Fatal("changed window position retained the previous frame tag")
	}
	current.ID++
	if _, err := s.capture(context.Background()); err != ErrNoWindow {
		t.Fatalf("capture after guest changed windows = %v", err)
	}
}
