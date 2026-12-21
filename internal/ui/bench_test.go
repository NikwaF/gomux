package ui

import (
	"io"
	"testing"
	"time"

	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/protocol"
	"github.com/NikwaF/gomux/internal/vt"
)

func BenchmarkFramePipeline200x50(b *testing.B) {
	buf := vt.NewBuffer(200, 49)
	defer buf.Close()
	go io.Copy(io.Discard, buf)
	_, _ = buf.Write([]byte("\x1b[38;2;255;100;50mHello gomux benchmark line\x1b[0m\r\n"))

	state := FrameState{
		SessionName: "dev",
		Windows:     []WindowTab{{Index: 0, Name: "editor", Active: true}},
		Panes:       []PaneView{{PaneID: 0, Rect: layout.Rect{X: 0, Y: 0, W: 200, H: 49}, Buffer: buf, Focused: true}},
		Hostname:    "bench",
		Now:         time.Unix(1700000000, 0),
	}

	b.ReportAllocs()
	var prev *Grid
	b.ResetTimer()
	for range b.N {
		g := ComposeGrid(state, 200, 50)
		mt, f := DiffGrid(prev, g)
		if mt != 0 {
			encoded := protocol.EncodeFrame(f)
			_, _ = protocol.DecodeFrame(encoded)
		}
		prev = g
	}
}

func BenchmarkSingleRowChange200x50(b *testing.B) {
	buf := vt.NewBuffer(200, 49)
	defer buf.Close()
	go io.Copy(io.Discard, buf)

	state := FrameState{
		SessionName: "dev",
		Windows:     []WindowTab{{Index: 0, Name: "editor", Active: true}},
		Panes:       []PaneView{{PaneID: 0, Rect: layout.Rect{X: 0, Y: 0, W: 200, H: 49}, Buffer: buf, Focused: true}},
		Hostname:    "bench",
		Now:         time.Unix(1700000000, 0),
	}

	var back, last Grid
	ComposeGridInto(&last, state, 200, 50)
	var enc []byte

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if i&1 == 0 {
			_, _ = buf.Write([]byte("\x1b[1;1Hline A"))
		} else {
			_, _ = buf.Write([]byte("\x1b[1;1Hline B"))
		}
		ComposeGridInto(&back, state, 200, 50)
		mt, f := DiffGrid(&last, &back)
		if mt != 0 {
			last.SyncFrom(&back)
			enc = protocol.EncodeFrameInto(enc[:0], f)
			_, _ = protocol.DecodeFrame(enc)
		}
	}
}

func BenchmarkSingleRowServerOnly200x50(b *testing.B) {
	buf := vt.NewBuffer(200, 49)
	defer buf.Close()
	go io.Copy(io.Discard, buf)

	state := FrameState{
		SessionName: "dev",
		Windows:     []WindowTab{{Index: 0, Name: "editor", Active: true}},
		Panes:       []PaneView{{PaneID: 0, Rect: layout.Rect{X: 0, Y: 0, W: 200, H: 49}, Buffer: buf, Focused: true}},
		Hostname:    "bench",
		Now:         time.Unix(1700000000, 0),
	}

	var back, last Grid
	ComposeGridInto(&last, state, 200, 50)
	var enc []byte

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if i&1 == 0 {
			_, _ = buf.Write([]byte("\x1b[1;1Hline A"))
		} else {
			_, _ = buf.Write([]byte("\x1b[1;1Hline B"))
		}
		ComposeGridInto(&back, state, 200, 50)
		mt, f := DiffGrid(&last, &back)
		if mt != 0 {
			last.SyncFrom(&back)
			enc = protocol.EncodeFrameInto(enc[:0], f)
		}
	}
	_ = enc
}
