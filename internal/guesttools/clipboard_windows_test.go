//go:build windows

package guesttools

import (
	"bytes"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

func TestClipboardWorkerUsesOneThreadAndWindow(t *testing.T) {
	type owner struct {
		thread uint32
		hwnd   uintptr
	}
	const jobs = 32
	results := make(chan owner, jobs)
	var wg sync.WaitGroup
	for range jobs {
		wg.Go(func() {
			if err := onClipboardThread(func(hwnd uintptr) error {
				results <- owner{windows.GetCurrentThreadId(), hwnd}
				return nil
			}); err != nil {
				t.Errorf("clipboard worker: %v", err)
			}
		})
	}
	wg.Wait()
	close(results)
	want := <-results
	if want.thread == 0 || want.hwnd == 0 {
		t.Fatalf("expected a thread and owner window, got %+v", want)
	}
	for got := range results {
		if got != want {
			t.Errorf("clipboard job ran on %+v, want %+v", got, want)
		}
	}
}

func TestWindowsClipboardSnapshotFormats(t *testing.T) {
	origPNG := makeSamplePNG(t, 1, 2, 3)
	dib, err := EncodePNGToDIB(origPNG)
	if err != nil {
		t.Fatal(err)
	}
	dibPNG, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		snap clipboardSnapshot
		want ClipPayload
	}{
		{"files first", clipboardSnapshot{files: []string{`C:\work\report.pdf`}, text: []uint16{'x', 0}, kind: ClipFiles},
			ClipPayload{Kind: ClipFiles, Files: []string{`C:\work\report.pdf`}}},
		{"text first", clipboardSnapshot{text: []uint16{'x', 0}, png: origPNG, kind: ClipText},
			ClipPayload{Kind: ClipText, Data: []byte("x")}},
		{"empty text does not hide PNG", clipboardSnapshot{text: []uint16{0}, png: append(bytes.Clone(origPNG), 0, 0)},
			ClipPayload{Kind: ClipPNG, Data: origPNG}},
		{"bad PNG falls back to DIB", clipboardSnapshot{png: origPNG[:len(origPNG)-2], dib: dib},
			ClipPayload{Kind: ClipPNG, Data: dibPNG}},
		{"empty text is representable", clipboardSnapshot{text: []uint16{0}, kind: ClipText},
			ClipPayload{Kind: ClipText}},
		{"unusable image is skipped", clipboardSnapshot{dib: []byte{1, 2}},
			ClipPayload{Kind: ClipEmpty}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.snap.payload()
			if !clipPayloadEqual(got, tc.want) {
				t.Fatalf("got %s (%d bytes, files=%v), want %s (%d bytes, files=%v)",
					got.Kind, len(got.Data), got.Files, tc.want.Kind, len(tc.want.Data), tc.want.Files)
			}
		})
	}
}

func TestWindowsClipboardSnapshotSkipsDisabledImages(t *testing.T) {
	const pngFormat = 0xc000
	for _, format := range []uintptr{pngFormat, cfDIB} {
		for _, snap := range []clipboardSnapshot{{}, {text: []uint16{0}, kind: ClipText}} {
			err := snap.readImagesLocked(false, pngFormat, func(candidate uintptr) bool {
				return candidate == format
			}, func(uintptr, int) ([]byte, error) {
				t.Fatalf("disabled image format %#x must not be copied for decoding", format)
				return nil, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := snap.payload(); got.Kind != ClipEmpty || len(got.Data) != 0 {
				t.Fatalf("disabled image format %#x: got %+v, want ClipEmpty", format, got)
			}
		}
	}
}

func TestWindowsClipboardSnapshotFilesGate(t *testing.T) {
	hdrop, err := encodeHDropBytes([]string{`C:\Docs\a.txt`, `C:\Docs\Sub`})
	if err != nil {
		t.Fatal(err)
	}
	var disabled clipboardSnapshot
	ok, err := disabled.readFilesLocked(false, func(candidate uintptr) bool {
		return candidate == cfHDrop
	}, func(uintptr, int) ([]byte, error) {
		t.Fatal("disabled CF_HDROP must not copy clipboard memory")
		return nil, nil
	})
	if err != nil || ok {
		t.Fatalf("disabled readFilesLocked = (%v, %v), want (false, nil)", ok, err)
	}

	var enabled clipboardSnapshot
	ok, err = enabled.readFilesLocked(true, func(candidate uintptr) bool {
		return candidate == cfHDrop
	}, func(uintptr, int) ([]byte, error) {
		return hdrop, nil
	})
	if err != nil || !ok {
		t.Fatalf("enabled readFilesLocked = (%v, %v), want (true, nil)", ok, err)
	}
	got := enabled.payload()
	if got.Kind != ClipFiles || len(got.Files) != 2 || got.Files[0] != `C:\Docs\a.txt` || got.Files[1] != `C:\Docs\Sub` {
		t.Fatalf("enabled payload = %+v", got)
	}
}
