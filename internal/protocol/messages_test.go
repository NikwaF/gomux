package protocol

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

func TestFrameWireRoundTrip(t *testing.T) {
	orig := Frame{
		Width:        4,
		Height:       2,
		CursorX:      2,
		CursorY:      1,
		CursorHidden: false,
		CursorStyle:  2,
		CursorBlink:  true,
		Rows: []RowData{
			{
				Y: 0,
				Cells: []Cell{
					{Content: "A", Width: 1, Fg: CellColor{Kind: ColorRGB, R: 1, G: 2, B: 3}, Bg: CellColor{Kind: ColorPalette, Index: 4}, Attrs: 0x05},
					{Content: " ", Width: 1},
					{Content: "界", Width: 2, Fg: CellColor{Kind: ColorPalette, Index: 6}},
					{Content: "", Width: 0},
				},
			},
			{
				Y: 1,
				Cells: []Cell{
					{Content: " ", Width: 1, Bg: CellColor{Kind: ColorPalette, Index: 2}},
					{Content: "│", Width: 1, Fg: CellColor{Kind: ColorPalette, Index: 8}},
					{Content: "x", Width: 1, ULStyle: 3, ULColor: CellColor{Kind: ColorRGB, R: 255, G: 0, B: 0}},
					{Content: " ", Width: 1},
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := WriteMessage(&buf, MsgFrameSnapshot, EncodeFrame(orig)); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	mt, payload, err := ReadMessage(&buf)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if mt != MsgFrameSnapshot {
		t.Fatalf("type = %v, want %v", mt, MsgFrameSnapshot)
	}
	got, err := DecodeFrame(payload)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if !reflect.DeepEqual(got, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, orig)
	}
}

func TestControlMessagesRoundTrip(t *testing.T) {
	ns := NewSessionReq{Name: "work", Cols: 120, Rows: 40, Dir: "/tmp", Env: []string{"A=1", "B=2"}}
	gotNS, err := DecodeNewSession(EncodeNewSession(ns))
	if err != nil || !reflect.DeepEqual(gotNS, ns) {
		t.Fatalf("NewSession round-trip: (%+v, %v)", gotNS, err)
	}

	at := AttachReq{Name: "work", Cols: 80, Rows: 24}
	gotAT, err := DecodeAttach(EncodeAttach(at))
	if err != nil || gotAT != at {
		t.Fatalf("Attach round-trip: (%+v, %v)", gotAT, err)
	}

	kr := KeyReq{Key: 256, Str: "a", Mod: 2}
	gotKR, err := DecodeKey(EncodeKey(kr))
	if err != nil || gotKR != kr {
		t.Fatalf("Key round-trip: (%+v, %v)", gotKR, err)
	}

	list := []SessionInfo{
		{Name: "0", Windows: 2, Clients: 1, Width: 120, Height: 40, CreatedUnix: 1700000000},
		{Name: "dev", Windows: 3, Clients: 0, Width: 80, Height: 24, CreatedUnix: 1700000100},
	}
	gotList, err := DecodeSessionList(EncodeSessionList(list))
	if err != nil || !reflect.DeepEqual(gotList, list) {
		t.Fatalf("SessionList round-trip: (%+v, %v)", gotList, err)
	}

	mr := MouseReq{X: 42, Y: 10, Buttons: 0x0100, Mod: 2} // WheelUp fits uint16
	gotMR, err := DecodeMouse(EncodeMouse(mr))
	if err != nil || gotMR != mr {
		t.Fatalf("Mouse round-trip: (%+v, %v)", gotMR, err)
	}

	sk := SendKeysReq{Target: "dev", Keys: []string{"ls -la", "Enter"}}
	gotSK, err := DecodeSendKeys(EncodeSendKeys(sk))
	if err != nil || !reflect.DeepEqual(gotSK, sk) {
		t.Fatalf("SendKeys round-trip: (%+v, %v)", gotSK, err)
	}

	rn := RenameSessionReq{OldName: "0", NewName: "main"}
	gotRN, err := DecodeRenameSession(EncodeRenameSession(rn))
	if err != nil || gotRN != rn {
		t.Fatalf("RenameSession round-trip: (%+v, %v)", gotRN, err)
	}

	sw := SplitWindowReq{Target: "main", Axis: 1}
	gotSW, err := DecodeSplitWindow(EncodeSplitWindow(sw))
	if err != nil || gotSW != sw {
		t.Fatalf("SplitWindow round-trip: (%+v, %v)", gotSW, err)
	}

	if _, err := DecodeFrame([]byte{0x00}); !errors.Is(err, ErrTruncated) {
		t.Fatalf("expected ErrTruncated, got %v", err)
	}
}
