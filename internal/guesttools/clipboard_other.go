//go:build !windows

package guesttools

import "sync"

type OSClipboard struct {
	mu    sync.Mutex
	kind  ClipKind
	data  []byte
	files []string
	seq   uint32
}

func (c *OSClipboard) SequenceNumber() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seq
}

func (c *OSClipboard) ReadText() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kind != ClipText {
		return "", nil
	}
	return string(c.data), nil
}

func (c *OSClipboard) WriteText(text string) error {
	_, err := c.writeClipboard(ClipPayload{Kind: ClipText, Data: []byte(text)}, nil)
	return err
}

func (c *OSClipboard) Read() (ClipPayload, error) {
	payload, _, err := c.readClipboardOpts(true, true)
	return payload, err
}

func (c *OSClipboard) readClipboard(wantImage bool) (ClipPayload, uint32, error) {
	return c.readClipboardOpts(wantImage, false)
}

func (c *OSClipboard) readClipboardOpts(wantImage, wantFiles bool) (ClipPayload, uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !wantFiles && c.kind == ClipFiles {
		return ClipPayload{Kind: ClipEmpty}, c.seq, nil
	}
	if !wantImage && c.kind == ClipPNG {
		return ClipPayload{Kind: ClipEmpty}, c.seq, nil
	}
	cp := make([]byte, len(c.data))
	copy(cp, c.data)
	files := append([]string(nil), c.files...)
	return ClipPayload{Kind: c.kind, Data: cp, Files: files}, c.seq, nil
}

func (c *OSClipboard) WritePNG(pngBytes []byte) error {
	_, err := c.writeClipboard(ClipPayload{Kind: ClipPNG, Data: pngBytes}, nil)
	return err
}

func (c *OSClipboard) WriteFiles(paths []string) error {
	_, err := c.writeClipboard(ClipPayload{Kind: ClipFiles, Files: paths}, nil)
	return err
}

func (c *OSClipboard) writeClipboard(payload ClipPayload, baseSeq *uint32) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if baseSeq != nil && c.seq != *baseSeq {
		return c.seq, errClipboardConflict
	}
	c.kind = payload.Kind
	c.data = append([]byte(nil), payload.Data...)
	c.files = append([]string(nil), payload.Files...)
	c.seq++
	return c.seq, nil
}
