package screen

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func testXWD(width, height int, pixels []byte) []byte {
	var h [25]uint32
	h[0] = 100 // header_size
	h[1] = 7   // file_version
	h[2] = 2   // ZPixmap
	h[3] = 24  // depth
	h[4] = uint32(width)
	h[5] = uint32(height)
	h[7] = 0 // LSBFirst
	h[11] = 32
	h[12] = uint32(width * 4)
	h[13] = 4 // TrueColor
	h[14] = 0xff0000
	h[15] = 0xff00
	h[16] = 0xff
	h[18] = 8
	h[19] = 0
	h[20] = uint32(width)
	h[21] = uint32(height)
	buf := bytes.NewBuffer(nil)
	for _, v := range h {
		_ = binary.Write(buf, binary.BigEndian, v)
	}
	buf.Write(pixels)
	return buf.Bytes()
}

func TestDecodeXWDMapsBGRXToRGBA(t *testing.T) {
	pixels := []byte{
		0x10, 0x20, 0x30, 0x00, // B=10,G=20,R=30
		0x40, 0x50, 0x60, 0xff, // B=40,G=50,R=60
	}
	img, err := decodeXWD(testXWD(2, 1, pixels))
	if err != nil {
		t.Fatalf("decodeXWD: %v", err)
	}
	if img.Bounds().Dx() != 2 || img.Bounds().Dy() != 1 {
		t.Fatalf("bounds = %v, want 2x1", img.Bounds())
	}
	if got := img.RGBAAt(0, 0); got.R != 0x30 || got.G != 0x20 || got.B != 0x10 || got.A != 0xff {
		t.Fatalf("pixel(0,0) = %+v, want R=30 G=20 B=10 A=ff", got)
	}
	if got := img.RGBAAt(1, 0); got.R != 0x60 || got.G != 0x50 || got.B != 0x40 || got.A != 0xff {
		t.Fatalf("pixel(1,0) = %+v, want R=60 G=50 B=40 A=ff", got)
	}
}

func TestDecodeXWDRejectsUnsupportedOrTruncated(t *testing.T) {
	good := testXWD(1, 1, []byte{1, 2, 3, 0})
	if _, err := decodeXWD(good[:80]); err == nil {
		t.Fatal("expected error for short buffer")
	}
	bad := append([]byte(nil), good...)
	bad[15] = 0 // depth = 0 (uint32 big-endian at bytes 12..15)
	if _, err := decodeXWD(bad); err == nil {
		t.Fatal("expected error for unsupported depth")
	}
	if _, err := decodeXWD(good[:len(good)-1]); err == nil {
		t.Fatal("expected error for truncated pixel data")
	}
}
