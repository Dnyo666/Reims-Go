package host

import (
	"testing"
	"time"
)

func TestFullscreenHotkeyDispatchAfterInputServiceCloses(t *testing.T) {
	input := NewInputService(nil)
	input.Close()
	service := &FullscreenHotkeyService{}
	t.Cleanup(service.Close)
	target := IMETarget{VMName: "mac", PID: 1234}
	hotkey, _, _ := ParseFullscreenHotkey("F8")
	received := make(chan fullscreenHotkeyEvent, 1)
	service.Sync(true, hotkey, []IMETarget{target}, func(target IMETarget, hwnd uintptr) {
		received <- fullscreenHotkeyEvent{target: target, hwnd: hwnd}
	})
	if !service.HookActive() {
		t.Fatal("fullscreen hook did not start after closing the input service")
	}
	service.hook.triggers <- fullscreenHotkeyEvent{target: target, hotkey: hotkey, hwnd: 42}
	select {
	case got := <-received:
		if got.target != target || got.hwnd != 42 {
			t.Fatalf("dispatched event = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("fullscreen event did not reach the callback")
	}
}

func TestFullscreenHotkeyResetClearsPhysicalAndSuppressedKeys(t *testing.T) {
	hotkey, _, _ := ParseFullscreenHotkey("Ctrl+F8")
	h := fullscreenHotkeyHook{matcher: FullscreenHotkeyMatcher{Hotkey: hotkey}}
	h.physical.handle(vkLCtrl, true, false, false)
	if consume, trigger := h.matcher.Handle(hotkey.VK, true, true, h.physical.mods()); !consume || !trigger {
		t.Fatalf("initial chord = (%t, %t)", consume, trigger)
	}
	h.resetKeys()
	if h.matcher.suppressedVK != 0 || h.physical.mods() != (FullscreenHotkeyMods{}) {
		t.Fatal("reset left held keys behind")
	}
	if consume, trigger := h.matcher.Handle(hotkey.VK, false, true, h.physical.mods()); consume || trigger {
		t.Fatalf("release after reset = (%t, %t)", consume, trigger)
	}
}
