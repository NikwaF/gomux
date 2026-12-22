package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// MaxFrameSize bounds a single IPC frame to 16 MiB.
	MaxFrameSize = 16 << 20
)

var (
	// ErrFrameTooLarge is returned when an incoming frame exceeds MaxFrameSize.
	ErrFrameTooLarge = errors.New("protocol: frame too large")
	// ErrTruncated is returned when a message payload is shorter than expected.
	ErrTruncated = errors.New("protocol: truncated payload")
)

// Type identifies an IPC message type.
type Type uint8

const (
	// Client -> Server
	MsgNewSession Type = iota + 1
	MsgAttach
	MsgDetach
	MsgKey
	MsgPaste
	MsgResize
	MsgListSessions
	MsgKillSession
	MsgKillServer
	MsgPing
	MsgMouse
	MsgRenameSession
	MsgSendKeys
	MsgSplitWindow
	MsgNewWindow
	MsgSourceFile

	// Server -> Client
	MsgAttached Type = iota + 100
	MsgDetached
	MsgSessionClosed
	MsgFrameSnapshot
	MsgFrameDiff
	MsgSessionList
	MsgOK
	MsgError
	MsgPong
	MsgClipboard
	MsgSetMouse
)

// ColorKind identifies how a CellColor is encoded.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorPalette
	ColorRGB
)

// CellColor represents a terminal cell color independent of tcell/ultraviolet.
type CellColor struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

// Cell represents a single terminal grid cell sent over IPC.
type Cell struct {
	Content string
	Width   uint8
	Fg      CellColor
	Bg      CellColor
	ULColor CellColor
	ULStyle uint8
	Attrs   uint8
}

// Equal reports whether two cells are visually identical.
func (c Cell) Equal(o Cell) bool {
	return c == o
}

// RowData contains all cells for one horizontal screen row Y.
type RowData struct {
	Y     uint16
	Cells []Cell
}

// Frame holds a full snapshot or row-diff screen update.
type Frame struct {
	Width        uint16
	Height       uint16
	CursorX      int16
	CursorY      int16
	CursorHidden bool
	CursorStyle  uint8
	CursorBlink  bool
	Rows         []RowData
}

// NewSessionReq requests creating and attaching to a new session.
type NewSessionReq struct {
	Name string
	Cols uint16
	Rows uint16
	Dir  string
	Env  []string
}

// AttachReq requests attaching to an existing session (empty Name picks first available).
type AttachReq struct {
	Name string
	Cols uint16
	Rows uint16
}

// KeyReq forwards a tcell/v3 key event to the server.
type KeyReq struct {
	Key int32
	Str string
	Mod uint8
}

// ResizeReq notifies the server of a client's terminal dimensions.
type ResizeReq struct {
	Cols uint16
	Rows uint16
}

// SessionInfo summarizes one active session for `gomux ls`.
type SessionInfo struct {
	Name        string
	Windows     uint16
	Clients     uint16
	Width       uint16
	Height      uint16
	CreatedUnix int64
}

// MouseReq forwards a mouse event from client to server.
type MouseReq struct {
	X       int16
	Y       int16
	Buttons uint16
	Mod     uint8
}

// RenameSessionReq requests renaming a session via CLI.
type RenameSessionReq struct {
	OldName string
	NewName string
}

// SendKeysReq sends scripted keys into a session's active pane.
type SendKeysReq struct {
	Target string
	Keys   []string
}

// SplitWindowReq splits a session's active pane via CLI (Axis: 0=vertical/-h, 1=horizontal/-v).
type SplitWindowReq struct {
	Target string
	Axis   uint8
}

// Pre-interned single-byte ASCII strings eliminate per-cell heap allocations during frame decode.
var asciiStrings [128]string

func init() {
	for i := range 128 {
		asciiStrings[i] = string(byte(i))
	}
}

// ASCIIString returns a zero-allocation string for ASCII runes, falling back to string(r).
func ASCIIString(r rune) string {
	if r >= 0 && r < 128 {
		return asciiStrings[r]
	}
	return string(r)
}

// WriteMessage writes a length-prefixed framed message to w in a single Write call.
func WriteMessage(w io.Writer, msgType Type, payload []byte) error {
	frameLen := 1 + len(payload)
	if frameLen > MaxFrameSize {
		return ErrFrameTooLarge
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(frameLen))
	hdr[4] = byte(msgType)
	if len(payload) == 0 {
		return writeFull(w, hdr[:])
	}
	// Fast path for small/medium payloads: single write syscall via stack/heap merge.
	if len(payload) <= 64*1024 {
		var stackBuf [5 + 1024]byte
		var buf []byte
		if len(payload) <= 1024 {
			buf = stackBuf[:5+len(payload)]
		} else {
			buf = make([]byte, 5+len(payload))
		}
		copy(buf[:5], hdr[:])
		copy(buf[5:], payload)
		return writeFull(w, buf)
	}
	if err := writeFull(w, hdr[:]); err != nil {
		return err
	}
	return writeFull(w, payload)
}

// WriteFramedBuffer writes a pre-framed buffer whose first 5 bytes are reserved for header.
// Callers build payload starting at buf[5:], keeping encoding and framing to 1 syscall & 0 copies.
func WriteFramedBuffer(w io.Writer, msgType Type, framedBuf []byte) error {
	if len(framedBuf) < 5 {
		return ErrTruncated
	}
	frameLen := len(framedBuf) - 4
	if frameLen > MaxFrameSize {
		return ErrFrameTooLarge
	}
	binary.BigEndian.PutUint32(framedBuf[:4], uint32(frameLen))
	framedBuf[4] = byte(msgType)
	return writeFull(w, framedBuf)
}

// ReadMessage reads a single length-prefixed framed message from r.
func ReadMessage(r io.Reader) (Type, []byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	frameLen := binary.BigEndian.Uint32(hdr[:])
	if frameLen < 1 || frameLen > MaxFrameSize {
		return 0, nil, fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, frameLen)
	}
	buf := make([]byte, frameLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return Type(buf[0]), buf[1:], nil
}

func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// --- compact binary encoder/decoder ---

type encoder struct {
	buf []byte
}

func (e *encoder) u8(v uint8) {
	e.buf = append(e.buf, v)
}

func (e *encoder) u16(v uint16) {
	e.buf = binary.BigEndian.AppendUint16(e.buf, v)
}

func (e *encoder) i16(v int16) {
	e.u16(uint16(v))
}

func (e *encoder) u32(v uint32) {
	e.buf = binary.BigEndian.AppendUint32(e.buf, v)
}

func (e *encoder) i32(v int32) {
	e.u32(uint32(v))
}

func (e *encoder) bool(v bool) {
	if v {
		e.u8(1)
	} else {
		e.u8(0)
	}
}

func (e *encoder) str(s string) {
	e.u32(uint32(len(s)))
	e.buf = append(e.buf, s...)
}

func (e *encoder) strSlice(ss []string) {
	e.u32(uint32(len(ss)))
	for _, s := range ss {
		e.str(s)
	}
}

func (e *encoder) colorPayload(c CellColor) {
	switch c.Kind {
	case ColorPalette:
		e.u8(c.Index)
	case ColorRGB:
		e.u8(c.R)
		e.u8(c.G)
		e.u8(c.B)
	}
}

func (e *encoder) cell(c Cell) {
	blank := c.Content == " " && c.Width == 1
	hasStyle := c.ULStyle != 0 || c.Attrs != 0

	var flags uint8
	flags |= uint8(c.Fg.Kind & 0x03)
	flags |= uint8(c.Bg.Kind&0x03) << 2
	flags |= uint8(c.ULColor.Kind&0x03) << 4
	if hasStyle {
		flags |= 1 << 6
	}
	if blank {
		flags |= 1 << 7
	}
	e.u8(flags)

	if !blank {
		n := len(c.Content)
		if n > 0xffff {
			n = 0xffff
		}
		e.u16(uint16(n))
		e.buf = append(e.buf, c.Content[:n]...)
		e.u8(c.Width)
	}
	if hasStyle {
		e.u8(c.ULStyle)
		e.u8(c.Attrs)
	}
	e.colorPayload(c.Fg)
	e.colorPayload(c.Bg)
	e.colorPayload(c.ULColor)
}

type decoder struct {
	buf []byte
	pos int
}

func (d *decoder) need(n int) error {
	if n < 0 || d.pos+n > len(d.buf) {
		return ErrTruncated
	}
	return nil
}

func (d *decoder) u8() (uint8, error) {
	if err := d.need(1); err != nil {
		return 0, err
	}
	v := d.buf[d.pos]
	d.pos++
	return v, nil
}

func (d *decoder) u16() (uint16, error) {
	if err := d.need(2); err != nil {
		return 0, err
	}
	v := binary.BigEndian.Uint16(d.buf[d.pos:])
	d.pos += 2
	return v, nil
}

func (d *decoder) i16() (int16, error) {
	v, err := d.u16()
	return int16(v), err
}

func (d *decoder) u32() (uint32, error) {
	if err := d.need(4); err != nil {
		return 0, err
	}
	v := binary.BigEndian.Uint32(d.buf[d.pos:])
	d.pos += 4
	return v, nil
}

func (d *decoder) i32() (int32, error) {
	v, err := d.u32()
	return int32(v), err
}

func (d *decoder) bool() (bool, error) {
	v, err := d.u8()
	return v != 0, err
}

func (d *decoder) str() (string, error) {
	n, err := d.u32()
	if err != nil {
		return "", err
	}
	if err := d.need(int(n)); err != nil {
		return "", err
	}
	s := string(d.buf[d.pos : d.pos+int(n)])
	d.pos += int(n)
	return s, nil
}

func (d *decoder) strSlice() ([]string, error) {
	n, err := d.u32()
	if err != nil {
		return nil, err
	}
	if n > MaxFrameSize/4 {
		return nil, ErrFrameTooLarge
	}
	out := make([]string, n)
	for i := range out {
		s, err := d.str()
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func (d *decoder) colorPayload(kind ColorKind) (CellColor, error) {
	cc := CellColor{Kind: kind}
	switch kind {
	case ColorPalette:
		idx, err := d.u8()
		if err != nil {
			return cc, err
		}
		cc.Index = idx
	case ColorRGB:
		if err := d.need(3); err != nil {
			return cc, err
		}
		cc.R = d.buf[d.pos]
		cc.G = d.buf[d.pos+1]
		cc.B = d.buf[d.pos+2]
		d.pos += 3
	}
	return cc, nil
}

func (d *decoder) cell() (Cell, error) {
	var c Cell
	flags, err := d.u8()
	if err != nil {
		return c, err
	}
	fgKind := ColorKind(flags & 0x03)
	bgKind := ColorKind((flags >> 2) & 0x03)
	ulKind := ColorKind((flags >> 4) & 0x03)
	hasStyle := (flags & (1 << 6)) != 0
	blank := (flags & (1 << 7)) != 0

	if blank {
		c.Content = " "
		c.Width = 1
	} else {
		n, err := d.u16()
		if err != nil {
			return c, err
		}
		if err := d.need(int(n)); err != nil {
			return c, err
		}
		if n == 1 && d.buf[d.pos] < 128 {
			c.Content = asciiStrings[d.buf[d.pos]]
		} else {
			c.Content = string(d.buf[d.pos : d.pos+int(n)])
		}
		d.pos += int(n)
		w, err := d.u8()
		if err != nil {
			return c, err
		}
		c.Width = w
	}

	if hasStyle {
		ul, err := d.u8()
		if err != nil {
			return c, err
		}
		attrs, err := d.u8()
		if err != nil {
			return c, err
		}
		c.ULStyle = ul
		c.Attrs = attrs
	}

	if c.Fg, err = d.colorPayload(fgKind); err != nil {
		return c, err
	}
	if c.Bg, err = d.colorPayload(bgKind); err != nil {
		return c, err
	}
	if c.ULColor, err = d.colorPayload(ulKind); err != nil {
		return c, err
	}
	return c, nil
}

// --- Message encode/decode helpers ---

func EncodeNewSession(r NewSessionReq) []byte {
	var e encoder
	e.str(r.Name)
	e.u16(r.Cols)
	e.u16(r.Rows)
	e.str(r.Dir)
	e.strSlice(r.Env)
	return e.buf
}

func DecodeNewSession(b []byte) (NewSessionReq, error) {
	d := decoder{buf: b}
	var r NewSessionReq
	var err error
	if r.Name, err = d.str(); err != nil {
		return r, err
	}
	if r.Cols, err = d.u16(); err != nil {
		return r, err
	}
	if r.Rows, err = d.u16(); err != nil {
		return r, err
	}
	if r.Dir, err = d.str(); err != nil {
		return r, err
	}
	if r.Env, err = d.strSlice(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeAttach(r AttachReq) []byte {
	var e encoder
	e.str(r.Name)
	e.u16(r.Cols)
	e.u16(r.Rows)
	return e.buf
}

func DecodeAttach(b []byte) (AttachReq, error) {
	d := decoder{buf: b}
	var r AttachReq
	var err error
	if r.Name, err = d.str(); err != nil {
		return r, err
	}
	if r.Cols, err = d.u16(); err != nil {
		return r, err
	}
	if r.Rows, err = d.u16(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeKey(r KeyReq) []byte {
	var e encoder
	e.i32(r.Key)
	e.str(r.Str)
	e.u8(r.Mod)
	return e.buf
}

func DecodeKey(b []byte) (KeyReq, error) {
	d := decoder{buf: b}
	var r KeyReq
	var err error
	if r.Key, err = d.i32(); err != nil {
		return r, err
	}
	if r.Str, err = d.str(); err != nil {
		return r, err
	}
	if r.Mod, err = d.u8(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeResize(r ResizeReq) []byte {
	var e encoder
	e.u16(r.Cols)
	e.u16(r.Rows)
	return e.buf
}

func DecodeResize(b []byte) (ResizeReq, error) {
	d := decoder{buf: b}
	var r ResizeReq
	var err error
	if r.Cols, err = d.u16(); err != nil {
		return r, err
	}
	if r.Rows, err = d.u16(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeString(s string) []byte {
	var e encoder
	e.str(s)
	return e.buf
}

func DecodeString(b []byte) (string, error) {
	d := decoder{buf: b}
	return d.str()
}

func EncodeSessionList(list []SessionInfo) []byte {
	var e encoder
	e.u16(uint16(len(list)))
	for _, s := range list {
		e.str(s.Name)
		e.u16(s.Windows)
		e.u16(s.Clients)
		e.u16(s.Width)
		e.u16(s.Height)
		e.u32(uint32(s.CreatedUnix >> 32))
		e.u32(uint32(s.CreatedUnix))
	}
	return e.buf
}

func DecodeSessionList(b []byte) ([]SessionInfo, error) {
	d := decoder{buf: b}
	n, err := d.u16()
	if err != nil {
		return nil, err
	}
	out := make([]SessionInfo, n)
	for i := range out {
		if out[i].Name, err = d.str(); err != nil {
			return nil, err
		}
		if out[i].Windows, err = d.u16(); err != nil {
			return nil, err
		}
		if out[i].Clients, err = d.u16(); err != nil {
			return nil, err
		}
		if out[i].Width, err = d.u16(); err != nil {
			return nil, err
		}
		if out[i].Height, err = d.u16(); err != nil {
			return nil, err
		}
		hi, err := d.u32()
		if err != nil {
			return nil, err
		}
		lo, err := d.u32()
		if err != nil {
			return nil, err
		}
		out[i].CreatedUnix = int64(uint64(hi)<<32 | uint64(lo))
	}
	return out, nil
}

func EncodeMouse(r MouseReq) []byte {
	var e encoder
	e.i16(r.X)
	e.i16(r.Y)
	e.u16(r.Buttons)
	e.u8(r.Mod)
	return e.buf
}

func DecodeMouse(b []byte) (MouseReq, error) {
	d := decoder{buf: b}
	var r MouseReq
	var err error
	if r.X, err = d.i16(); err != nil {
		return r, err
	}
	if r.Y, err = d.i16(); err != nil {
		return r, err
	}
	if r.Buttons, err = d.u16(); err != nil {
		return r, err
	}
	if r.Mod, err = d.u8(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeRenameSession(r RenameSessionReq) []byte {
	var e encoder
	e.str(r.OldName)
	e.str(r.NewName)
	return e.buf
}

func DecodeRenameSession(b []byte) (RenameSessionReq, error) {
	d := decoder{buf: b}
	var r RenameSessionReq
	var err error
	if r.OldName, err = d.str(); err != nil {
		return r, err
	}
	if r.NewName, err = d.str(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeSendKeys(r SendKeysReq) []byte {
	var e encoder
	e.str(r.Target)
	e.strSlice(r.Keys)
	return e.buf
}

func DecodeSendKeys(b []byte) (SendKeysReq, error) {
	d := decoder{buf: b}
	var r SendKeysReq
	var err error
	if r.Target, err = d.str(); err != nil {
		return r, err
	}
	if r.Keys, err = d.strSlice(); err != nil {
		return r, err
	}
	return r, nil
}

func EncodeSplitWindow(r SplitWindowReq) []byte {
	var e encoder
	e.str(r.Target)
	e.u8(r.Axis)
	return e.buf
}

func DecodeSplitWindow(b []byte) (SplitWindowReq, error) {
	d := decoder{buf: b}
	var r SplitWindowReq
	var err error
	if r.Target, err = d.str(); err != nil {
		return r, err
	}
	if r.Axis, err = d.u8(); err != nil {
		return r, err
	}
	return r, nil
}

// EncodeFrame encodes f into a newly allocated byte slice.
func EncodeFrame(f Frame) []byte {
	est := 16 + len(f.Rows)*(4+int(f.Width)*2)
	return EncodeFrameInto(make([]byte, 0, est), f)
}

// EncodeFrameInto appends the binary representation of f onto dst and returns the extended slice.
// Reusing dst across frames eliminates encoding allocations.
func EncodeFrameInto(dst []byte, f Frame) []byte {
	e := encoder{buf: dst}
	e.u16(f.Width)
	e.u16(f.Height)
	e.i16(f.CursorX)
	e.i16(f.CursorY)
	e.bool(f.CursorHidden)
	e.u8(f.CursorStyle)
	e.bool(f.CursorBlink)
	e.u16(uint16(len(f.Rows)))
	for _, row := range f.Rows {
		e.u16(row.Y)
		e.u16(uint16(len(row.Cells)))
		for _, c := range row.Cells {
			e.cell(c)
		}
	}
	return e.buf
}

func DecodeFrame(b []byte) (Frame, error) {
	d := decoder{buf: b}
	var f Frame
	var err error
	if f.Width, err = d.u16(); err != nil {
		return f, err
	}
	if f.Height, err = d.u16(); err != nil {
		return f, err
	}
	if f.CursorX, err = d.i16(); err != nil {
		return f, err
	}
	if f.CursorY, err = d.i16(); err != nil {
		return f, err
	}
	if f.CursorHidden, err = d.bool(); err != nil {
		return f, err
	}
	if f.CursorStyle, err = d.u8(); err != nil {
		return f, err
	}
	if f.CursorBlink, err = d.bool(); err != nil {
		return f, err
	}
	rowCount, err := d.u16()
	if err != nil {
		return f, err
	}
	f.Rows = make([]RowData, rowCount)
	for i := range f.Rows {
		y, err := d.u16()
		if err != nil {
			return f, err
		}
		cellCount, err := d.u16()
		if err != nil {
			return f, err
		}
		cells := make([]Cell, cellCount)
		for j := range cells {
			if cells[j], err = d.cell(); err != nil {
				return f, err
			}
		}
		f.Rows[i] = RowData{Y: y, Cells: cells}
	}
	return f, nil
}
