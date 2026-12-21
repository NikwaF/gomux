package vt

import (
	"io"
	"sync"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestBufferWriteTrueColorAndCursor(t *testing.T) {
	buf := NewBuffer(20, 5)
	defer buf.Close()
	go io.Copy(io.Discard, buf)

	_, err := buf.Write([]byte("\x1b[1;38;2;12;34;56mAB\x1b[0m"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	c := buf.CellAt(0, 0)
	if c == nil || c.Content != "A" {
		t.Fatalf("CellAt(0,0) = %#v, want 'A'", c)
	}
	if c.Style.Attrs&uv.AttrBold == 0 {
		t.Fatalf("expected bold attribute on cell (0,0), got attrs=%d", c.Style.Attrs)
	}
	if c.Style.Fg == nil {
		t.Fatalf("expected non-nil fg color on cell (0,0)")
	}
	r, g, b, _ := c.Style.Fg.RGBA()
	if r>>8 != 12 || g>>8 != 34 || b>>8 != 56 {
		t.Fatalf("got RGB(%d,%d,%d), want (12,34,56)", r>>8, g>>8, b>>8)
	}

	cur := buf.Cursor()
	if cur.X != 2 || cur.Y != 0 {
		t.Fatalf("cursor = (%d,%d), want (2,0)", cur.X, cur.Y)
	}
}

func TestBufferResizeAndSendKey(t *testing.T) {
	buf := NewBuffer(10, 4)
	defer buf.Close()

	outCh := make(chan string, 1)
	go func() {
		b := make([]byte, 64)
		n, _ := buf.Read(b)
		outCh <- string(b[:n])
	}()

	buf.Resize(40, 12)
	if buf.Width() != 40 || buf.Height() != 12 {
		t.Fatalf("size = %dx%d, want 40x12", buf.Width(), buf.Height())
	}

	buf.SendKey(uv.KeyPressEvent{Code: 'b', Mod: uv.ModCtrl})
	select {
	case got := <-outCh:
		if got != "\x02" {
			t.Fatalf("SendKey(Ctrl+B) = %q, want %q", got, "\x02")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SendKey output")
	}
}

func TestBufferWithReadLockZeroAllocAndConcurrentSafety(t *testing.T) {
	buf := NewBuffer(200, 50)
	defer buf.Close()
	go io.Copy(io.Discard, buf)

	_, err := buf.Write([]byte("\x1b[38;2;200;100;50mHello World\x1b[0m"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	// Verify scanning an entire 200x50 frame under WithReadLock allocates 0 times.
	allocs := testing.AllocsPerRun(20, func() {
		buf.WithReadLock(func(view ReadView) {
			w, h := view.Width(), view.Height()
			for y := range h {
				for x := range w {
					_ = view.CellAt(x, y)
				}
			}
			_ = view.Cursor()
		})
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs per frame with WithReadLock, got %v", allocs)
	}

	// Concurrent Write + SendKey + WithReadLock must stay race-free and deadlock-free.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 100 {
			_, _ = buf.Write([]byte("x\r\n"))
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			buf.SendKey(uv.KeyPressEvent{Code: 'a', Text: "a"})
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			buf.WithReadLock(func(view ReadView) {
				_ = view.CellAt(0, 0)
				_ = view.Cursor()
			})
		}
	}()
	wg.Wait()
}
