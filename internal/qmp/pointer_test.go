package qmp

import (
	"encoding/json"
	"reflect"
	"testing"
)

type pointerRecorder struct {
	command string
	args    any
	result  json.RawMessage
	err     error
}

func (r *pointerRecorder) Execute(command string, args any) error {
	r.command, r.args = command, args
	return r.err
}

func (r *pointerRecorder) Query(command string, args any) (json.RawMessage, error) {
	r.command, r.args = command, args
	return r.result, r.err
}

func TestQueryMiceAndAbsolutePointerDetection(t *testing.T) {
	q := &pointerRecorder{result: json.RawMessage(`[
		{"name":"PS/2 Mouse","index":0,"current":false,"absolute":false},
		{"name":"QEMU HID Tablet","index":1,"current":true,"absolute":true}
	]`)}
	mice, err := QueryMice(q)
	if err != nil {
		t.Fatal(err)
	}
	if q.command != "query-mice" || !HasCurrentAbsoluteMouse(mice) {
		t.Fatalf("query=%q mice=%+v", q.command, mice)
	}
}

func TestMouseMoveMapsFramebufferCoordinates(t *testing.T) {
	q := &pointerRecorder{}
	if err := MouseMove(q, 4, 2, 5, 3); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"events": []any{
		map[string]any{"type": "abs", "data": map[string]any{"axis": "x", "value": 32767}},
		map[string]any{"type": "abs", "data": map[string]any{"axis": "y", "value": 32767}},
	}}
	if q.command != "input-send-event" || !reflect.DeepEqual(q.args, want) {
		t.Fatalf("command=%q args=%#v, want %#v", q.command, q.args, want)
	}
}

func TestMouseClickIsOneSerializedEventSequence(t *testing.T) {
	q := &pointerRecorder{}
	if err := MouseClick(q, " LEFT "); err != nil {
		t.Fatal(err)
	}
	if q.command != "input-send-event" {
		t.Fatalf("command=%q", q.command)
	}
	want := map[string]any{"events": []any{
		map[string]any{"type": "btn", "data": map[string]any{"down": true, "button": "left"}},
		map[string]any{"type": "btn", "data": map[string]any{"down": false, "button": "left"}},
	}}
	if !reflect.DeepEqual(q.args, want) {
		t.Fatalf("args=%#v, want %#v", q.args, want)
	}
}

func TestMouseScrollDirectionAndBounds(t *testing.T) {
	tests := []struct {
		name       string
		delta      int
		horizontal bool
		button     string
	}{
		{name: "down", delta: 2, button: "wheel-down"},
		{name: "up", delta: -1, button: "wheel-up"},
		{name: "right", delta: 1, horizontal: true, button: "wheel-right"},
		{name: "left", delta: -2, horizontal: true, button: "wheel-left"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &pointerRecorder{}
			if err := MouseScroll(q, tt.delta, tt.horizontal); err != nil {
				t.Fatal(err)
			}
			var args struct {
				Events []struct {
					Type string `json:"type"`
					Data struct {
						Down   bool   `json:"down"`
						Button string `json:"button"`
					} `json:"data"`
				} `json:"events"`
			}
			b, err := json.Marshal(q.args)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &args); err != nil {
				t.Fatal(err)
			}
			if len(args.Events) != 2*absInt(tt.delta) {
				t.Fatalf("event count=%d", len(args.Events))
			}
			for i, event := range args.Events {
				if event.Type != "btn" || event.Data.Button != tt.button || event.Data.Down != (i%2 == 0) {
					t.Fatalf("event %d=%+v", i, event)
				}
			}
		})
	}
	for _, delta := range []int{121, -121, -int(^uint(0)>>1) - 1} {
		if err := MouseScroll(&pointerRecorder{}, delta, false); err == nil {
			t.Fatalf("MouseScroll(%d) unexpectedly succeeded", delta)
		}
	}
}

func TestMouseMoveAndButtonRejectInvalidInputs(t *testing.T) {
	if err := MouseMove(&pointerRecorder{}, 0, 0, 0, 10); err == nil {
		t.Fatal("expected invalid framebuffer dimensions to fail")
	}
	if err := MouseButton(&pointerRecorder{}, "side", true); err == nil {
		t.Fatal("expected unsupported button to fail")
	}
	if err := MouseClick(&pointerRecorder{}, "side"); err == nil {
		t.Fatal("expected unsupported click button to fail")
	}
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
