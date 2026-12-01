//go:build windows

package guesttools

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image/png"
	"strings"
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
	badPixels := bytes.Clone(origPNG)
	for off := len(pngMagic); off < len(badPixels); {
		size := int(binary.BigEndian.Uint32(badPixels[off:]))
		chunkEnd := off + 8 + size
		if string(badPixels[off+4:off+8]) == "IDAT" {
			badPixels[off+8] ^= 0xff
			binary.BigEndian.PutUint32(badPixels[chunkEnd:], crc32.ChecksumIEEE(badPixels[off+4:chunkEnd]))
			break
		}
		off = chunkEnd + 4
	}
	if _, ok := TrimPNG(badPixels); !ok {
		t.Fatal("corrupted pixels must leave PNG chunk structure intact")
	}
	if _, err := png.DecodeConfig(bytes.NewReader(badPixels)); err != nil {
		t.Fatalf("corrupted pixels must leave PNG config intact: %v", err)
	}
	oversizedPNG := bytes.Clone(origPNG)
	binary.BigEndian.PutUint32(oversizedPNG[16:20], 8192)
	binary.BigEndian.PutUint32(oversizedPNG[20:24], 4097)
	binary.BigEndian.PutUint32(oversizedPNG[29:33], crc32.ChecksumIEEE(oversizedPNG[12:29]))
	if _, err := decodeClipboardPNG(oversizedPNG); err == nil || !strings.Contains(err.Error(), "pixel count") {
		t.Fatalf("oversized PNG must fail the pixel check before decoding, got %v", err)
	}
	if _, ok := ValidatePNG(oversizedPNG); ok {
		t.Fatal("ValidatePNG accepted a PNG above the pixel limit")
	}
	for _, tc := range []struct {
		name string
		snap clipboardSnapshot
		want ClipPayload
	}{
		{"text first", clipboardSnapshot{text: []uint16{'x', 0}, png: origPNG, kind: ClipText},
			ClipPayload{Kind: ClipText, Data: []byte("x")}},
		{"empty text does not hide PNG", clipboardSnapshot{text: []uint16{0}, png: append(bytes.Clone(origPNG), 0, 0)},
			ClipPayload{Kind: ClipPNG, Data: origPNG}},
		{"bad PNG falls back to DIB", clipboardSnapshot{png: origPNG[:len(origPNG)-2], dib: dib},
			ClipPayload{Kind: ClipPNG, Data: dibPNG}},
		{"undecodable PNG pixels fall back to DIB", clipboardSnapshot{png: badPixels, dib: dib},
			ClipPayload{Kind: ClipPNG, Data: dibPNG}},
		{"oversized PNG falls back to DIB", clipboardSnapshot{png: oversizedPNG, dib: dib},
			ClipPayload{Kind: ClipPNG, Data: dibPNG}},
		{"empty text is representable", clipboardSnapshot{text: []uint16{0}, kind: ClipText},
			ClipPayload{Kind: ClipText}},
		{"unusable image is skipped", clipboardSnapshot{dib: []byte{1, 2}},
			ClipPayload{Kind: ClipEmpty}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.snap.payload()
			if got.Kind != tc.want.Kind || !bytes.Equal(got.Data, tc.want.Data) {
				t.Fatalf("got %s (%d bytes), want %s (%d bytes)", got.Kind, len(got.Data), tc.want.Kind, len(tc.want.Data))
			}
		})
	}
}

func TestWindowsClipboardReadUsesSequenceCache(t *testing.T) {
	var cache clipboardCache
	seq := uint32(15)
	sequence := func() uint32 { return seq }
	pixels := makeSamplePNG(t, 1, 2, 3)
	dib, err := EncodePNGToDIB(pixels)
	if err != nil {
		t.Fatal(err)
	}
	want, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	readSnapshot := func(wantImage bool) (clipboardSnapshot, uint32, error) {
		reads++
		if !wantImage {
			return clipboardSnapshot{kind: ClipEmpty}, seq, nil
		}
		return clipboardSnapshot{dib: dib}, seq, nil
	}
	for _, tc := range []struct {
		seq       uint32
		wantImage bool
		wantReads int
	}{
		{15, false, 1},
		{15, false, 1},
		{15, true, 2},
		{15, true, 2},
		{15, false, 2},
		{16, true, 3},
		{0, true, 4},
		{0, true, 5},
	} {
		seq = tc.seq
		got, gotSeq, err := cache.read(tc.wantImage, sequence, readSnapshot)
		if err != nil || gotSeq != seq || reads != tc.wantReads {
			t.Fatalf("read: sequence %d, reads %d, error %v, want sequence %d and reads %d", gotSeq, reads, err, seq, tc.wantReads)
		}
		if tc.wantImage {
			if got.Kind != ClipPNG || !bytes.Equal(got.Data, want) {
				t.Fatalf("expected intact PNG, got kind %q and %d bytes", got.Kind, len(got.Data))
			}
			got.Data[0] ^= 0xff
		} else if got.Kind != ClipEmpty {
			t.Fatalf("expected empty result without images, got %q", got.Kind)
		}
	}
}

func TestWindowsClipboardRetriesTransientImageReads(t *testing.T) {
	const pngFormat = 0xc000
	const seq = 15
	pixels := makeSamplePNG(t, 1, 2, 3)
	dib, err := EncodePNGToDIB(pixels)
	if err != nil {
		t.Fatal(err)
	}
	dibPNG, err := DecodeDIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		failedFormat uintptr
		fallback     bool
	}{
		{"PNG temporarily unavailable", pngFormat, false},
		{"DIB temporarily unavailable", cfDIB, false},
		{"DIB fallback stays cached", pngFormat, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cache clipboardCache
			reads := 0
			readSnapshot := func(wantImage bool) (clipboardSnapshot, uint32, error) {
				reads++
				var snap clipboardSnapshot
				err := snap.readImagesLocked(wantImage, pngFormat, func(format uintptr) bool {
					return tc.fallback || format == tc.failedFormat
				}, func(format uintptr, _ int) ([]byte, bool, error) {
					if reads == 1 && format == tc.failedFormat {
						return nil, true, nil
					}
					if format == cfDIB {
						return dib, false, nil
					}
					return pixels, false, nil
				})
				return snap, seq, err
			}
			sequence := func() uint32 { return seq }
			got, _, err := cache.read(true, sequence, readSnapshot)
			if err != nil || (cache.valid != tc.fallback) {
				t.Fatalf("first read: cache valid %t, error %v", cache.valid, err)
			}
			if tc.fallback {
				if got.Kind != ClipPNG || !bytes.Equal(got.Data, dibPNG) {
					t.Fatal("first read did not fall back to DIB")
				}
			} else if got.Kind != ClipEmpty {
				t.Fatalf("first read kind = %q, want empty", got.Kind)
			}
			want, wantReads := pixels, 2
			if tc.fallback {
				want, wantReads = dibPNG, 1
			} else if tc.failedFormat == cfDIB {
				want = dibPNG
			}
			got, _, err = cache.read(true, sequence, readSnapshot)
			if err != nil || reads != wantReads || got.Kind != ClipPNG || !bytes.Equal(got.Data, want) {
				t.Fatalf("second read: kind %q, %d snapshot reads, error %v", got.Kind, reads, err)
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
			}, func(uintptr, int) ([]byte, bool, error) {
				t.Fatalf("disabled image format %#x must not be copied for decoding", format)
				return nil, false, nil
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
