//go:build windows

package host

import (
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var (
	fullscreenHotkeyCallback = sync.OnceValue(func() uintptr { return syscall.NewCallback(fullscreenKeyboardProc) })
	activeFullscreenHotkey   atomic.Pointer[fullscreenHotkeyHook]
)

const wmPrioritizeFullscreenHotkey = 0x8002

type fullscreenHotkeyHook struct {
	service  *FullscreenHotkeyService
	threadID uintptr
	done     chan struct{}
	triggers chan fullscreenHotkeyEvent
	matcher  FullscreenHotkeyMatcher
	physical fullscreenPhysicalModifiers
	pending  sync.Map
}

type fullscreenHotkeyEvent struct {
	target IMETarget
	hotkey FullscreenHotkey
	hwnd   uintptr
}

func startFullscreenHotkeyHook(service *FullscreenHotkeyService) *fullscreenHotkeyHook {
	h := &fullscreenHotkeyHook{
		service:  service,
		done:     make(chan struct{}),
		triggers: make(chan fullscreenHotkeyEvent, 16),
	}
	ready := make(chan bool)
	go h.run(ready)
	if !<-ready {
		<-h.done
		return nil
	}
	go h.dispatch()
	return h
}

func (h *fullscreenHotkeyHook) run(ready chan<- bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(h.done)
	h.threadID, _, _ = procGetCurrentThreadId.Call()
	var msg winMsg
	procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)
	if !activeFullscreenHotkey.CompareAndSwap(nil, h) {
		ready <- false
		return
	}
	defer activeFullscreenHotkey.CompareAndSwap(h, nil)
	if keymapInputDesktopAccessible() {
		keymapActive := activeKeymapHook.Load() != nil
		for _, vk := range fullscreenModifierVKs {
			// Ctrl may already be held by key mapping when this hook starts.
			if keymapActive && (vk == vkLCtrl || vk == vkRCtrl) {
				continue
			}
			h.physical.handle(vk, keymapPhysicalDown(vk), false, keymapActive && hostModifiers[vk] != "")
		}
	}
	timer, _, _ := procKeymapSetTimer.Call(0, 0, 50, 0)
	if timer == 0 {
		ready <- false
		return
	}
	defer procKeymapKillTimer.Call(0, timer)
	module, _, _ := procGetModuleHandleW.Call(0)
	hook, _, _ := procSetWindowsHookExW.Call(whKeyboardLL, fullscreenHotkeyCallback(), module, 0)
	if hook == 0 {
		ready <- false
		return
	}
	defer func() { procUnhookWindowsHookEx.Call(hook) }()
	ready <- true
	for {
		result, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		switch msg.message {
		case wmTimer:
			h.reconcilePhysical()
		case wmPrioritizeFullscreenHotkey:
			// The newest hook runs first. See physical keys before key mapping can swallow them.
			next, _, err := procSetWindowsHookExW.Call(whKeyboardLL, fullscreenHotkeyCallback(), module, 0)
			if next == 0 {
				log.Printf("fullscreen hotkey: SetWindowsHookExW failed while reprioritizing the keyboard hook; exiting hook loop: %v", err)
				return
			}
			procUnhookWindowsHookEx.Call(hook)
			hook = next
		}
	}
}

func (h *fullscreenHotkeyHook) Close() {
	procPostThreadMessageW.Call(h.threadID, wmQuit, 0, 0)
	<-h.done
}

func (h *fullscreenHotkeyHook) active() bool {
	select {
	case <-h.done:
		return false
	default:
		return true
	}
}

func prioritizeFullscreenHotkeyHook() {
	if h := activeFullscreenHotkey.Load(); h != nil {
		procPostThreadMessageW.Call(h.threadID, wmPrioritizeFullscreenHotkey, 0, 0)
	}
}

func fullscreenKeyboardProc(code int32, message uintptr, kbd *kbdLLHookStruct) uintptr {
	if code == hcAction && kbd != nil {
		switch message {
		case wmKeyDown, wmSysKeyDown, wmKeyUp, wmSysKeyUp:
			if h := activeFullscreenHotkey.Load(); h != nil &&
				h.handleKey(kbd.vkCode, message == wmKeyDown || message == wmSysKeyDown, kbd.flags&llkhfInjected != 0) {
				return 1
			}
		}
	}
	result, _, _ := procCallNextHookEx.Call(0, uintptr(code), message, uintptr(unsafe.Pointer(kbd)))
	return result
}

func (h *fullscreenHotkeyHook) handleKey(vk uint32, down, injected bool) bool {
	h.physical.handle(vk, down, injected, activeKeymapHook.Load() != nil && hostModifiers[vk] != "")
	if injected {
		return false
	}
	settings := h.service.settings.Load()
	if settings == nil {
		return false
	}
	h.matcher.setHotkey(settings.hotkey)
	if vk != settings.hotkey.VK && vk != h.matcher.suppressedVK {
		return false
	}
	if !keymapInputDesktopAccessible() {
		h.resetKeys()
		return false
	}
	if !down || h.matcher.down || h.matcher.suppressedVK != 0 {
		consume, _ := h.matcher.Handle(vk, down, false, FullscreenHotkeyMods{})
		return consume
	}
	window, _, _ := procGetForegroundWindow.Call()
	pid := windowPID(window)
	target, found := settings.targets[pid]
	consume, trigger := h.matcher.Handle(vk, down, found && isProcessDisplayWindow(window, pid), h.physical.mods())
	if trigger {
		if _, pending := h.pending.LoadOrStore(pid, struct{}{}); !pending {
			select {
			case h.triggers <- fullscreenHotkeyEvent{target: target, hotkey: settings.hotkey, hwnd: window}:
			default:
				h.pending.Delete(pid)
			}
		}
	}
	return consume
}

func (h *fullscreenHotkeyHook) resetKeys() {
	h.matcher.Reset()
	h.physical = fullscreenPhysicalModifiers{}
}

func (h *fullscreenHotkeyHook) reconcilePhysical() {
	if !keymapInputDesktopAccessible() {
		h.resetKeys()
		return
	}
	if h.matcher.suppressedVK != 0 {
		// A swallowed down does not update GetAsyncKeyState.
		return
	}
	if h.matcher.down && !keymapPhysicalDown(h.matcher.Hotkey.VK) {
		h.matcher.Reset()
	}
	for i, vk := range fullscreenModifierVKs {
		if h.physical.down[i] && h.physical.asyncReliable[i] && !keymapPhysicalDown(vk) {
			h.physical.down[i] = false
		}
	}
}

func (h *fullscreenHotkeyHook) dispatch() {
	for {
		select {
		case <-h.done:
			return
		case event := <-h.triggers:
			select {
			case <-h.done:
			default:
				settings := h.service.settings.Load()
				if settings != nil && settings.hotkey == event.hotkey &&
					settings.targets[event.target.PID] == event.target {
					settings.onTrigger(event.target, event.hwnd)
				}
			}
			h.pending.Delete(event.target.PID)
		}
	}
}
