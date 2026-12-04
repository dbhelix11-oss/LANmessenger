package stripmeta

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func testImage() *image.RGBA {
	im := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			im.Set(x, y, color.RGBA{uint8(x * 6), uint8(y * 8), uint8(x + y), 255})
		}
	}
	return im
}

func segment(marker byte, payload []byte) []byte {
	s := []byte{0xFF, marker, 0, 0}
	binary.BigEndian.PutUint16(s[2:], uint16(len(payload)+2))
	return append(s, payload...)
}

// exifWith builds a TIFF block with an orientation tag and a GPS-looking ASCII payload.
func exifWith(orientation int, secret string) []byte {
	var b bytes.Buffer
	b.WriteString("Exif\x00\x00MM")
	binary.Write(&b, binary.BigEndian, uint16(42))
	binary.Write(&b, binary.BigEndian, uint32(8))
	binary.Write(&b, binary.BigEndian, uint16(1))
	binary.Write(&b, binary.BigEndian, uint16(0x0112))
	binary.Write(&b, binary.BigEndian, uint16(3))
	binary.Write(&b, binary.BigEndian, uint32(1))
	binary.Write(&b, binary.BigEndian, uint16(orientation))
	binary.Write(&b, binary.BigEndian, uint16(0))
	binary.Write(&b, binary.BigEndian, uint32(0))
	b.WriteString(secret)
	return b.Bytes()
}

func TestJPEG(t *testing.T) {
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, testImage(), nil); err != nil {
		t.Fatal(err)
	}
	p := plain.Bytes()
	// SOI + dirty segments + rest of the file + trailing junk after EOI.
	dirty := append([]byte{}, p[:2]...)
	dirty = append(dirty, segment(0xE1, exifWith(6, "GPS 51.5N 0.12W iPhone 15"))...)
	dirty = append(dirty, segment(0xE1, []byte("http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta>Alice Smith</x:xmpmeta>"))...)
	dirty = append(dirty, segment(0xED, []byte("Photoshop 3.0\x00IPTC Alice"))...)
	dirty = append(dirty, segment(0xFE, []byte("shot at home"))...)
	dirty = append(dirty, p[2:]...)
	dirty = append(dirty, []byte("TRAILER-WITH-SECRET")...)

	out, f, removed, err := Clean(dirty)
	if err != nil || f != JPEG || !removed {
		t.Fatalf("Clean: f=%s removed=%v err=%v", f, removed, err)
	}
	for _, s := range []string{"GPS", "iPhone", "Alice", "xmpmeta", "shot at home", "TRAILER", "Photoshop"} {
		if bytes.Contains(out, []byte(s)) {
			t.Fatalf("output still contains %q", s)
		}
	}
	if o := exifOrientation(findExif(out)); o != 6 {
		t.Fatalf("orientation lost: %d", o)
	}
	a, err1 := jpeg.Decode(bytes.NewReader(p))
	b, err2 := jpeg.Decode(bytes.NewReader(out))
	if err1 != nil || err2 != nil {
		t.Fatalf("decode: %v %v", err1, err2)
	}
	if !bytes.Equal(a.(*image.YCbCr).Y, b.(*image.YCbCr).Y) {
		t.Fatal("picture data changed")
	}
	// Cleaning twice changes nothing more.
	again, _, removed2, _ := Clean(out)
	if removed2 || !bytes.Equal(again, out) {
		t.Fatal("second clean not a no-op")
	}
	if _, _, _, err := Clean(dirty[:len(dirty)/2]); err == nil {
		t.Log("truncated file accepted (decoder would reject it)")
	}
}

func findExif(b []byte) []byte {
	i := bytes.Index(b, []byte("Exif\x00\x00"))
	if i < 0 {
		return nil
	}
	return b[i+6:]
}

func TestPNG(t *testing.T) {
	var plain bytes.Buffer
	png.Encode(&plain, testImage())
	p := plain.Bytes()
	chunk := func(typ string, data []byte) []byte {
		var b bytes.Buffer
		binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(typ)
		b.Write(data)
		b.Write([]byte{0, 0, 0, 0}) // CRC not checked by this package
		return b.Bytes()
	}
	dirty := append([]byte{}, p[:33]...) // signature + IHDR
	dirty = append(dirty, chunk("tEXt", []byte("Author\x00Alice"))...)
	dirty = append(dirty, chunk("eXIf", []byte("GPS secret"))...)
	dirty = append(dirty, chunk("tIME", make([]byte, 7))...)
	dirty = append(dirty, p[33:]...)
	dirty = append(dirty, []byte("TRAILER")...)
	out, f, removed, err := Clean(dirty)
	if err != nil || f != PNG || !removed {
		t.Fatalf("Clean: %v %v %v", f, removed, err)
	}
	for _, s := range []string{"Alice", "GPS", "tIME", "TRAILER"} {
		if bytes.Contains(out, []byte(s)) {
			t.Fatalf("still contains %q", s)
		}
	}
	if !bytes.Equal(out, p) {
		t.Fatal("clean PNG differs from the original encoding")
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatal(err)
	}
}

func TestGIF(t *testing.T) {
	var plain bytes.Buffer
	pal := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black, color.White})
	gif.Encode(&plain, pal, nil)
	p := plain.Bytes()
	// Insert a comment extension after the logical screen descriptor + global table.
	gct := 3 * (1 << (uint(p[10]&7) + 1))
	at := 13 + gct
	comment := append([]byte{0x21, 0xFE, 5}, []byte("Alice")...)
	comment = append(comment, 0)
	dirty := append(append(append([]byte{}, p[:at]...), comment...), p[at:]...)
	out, f, removed, err := Clean(dirty)
	if err != nil || f != GIF || !removed {
		t.Fatalf("Clean: %v %v %v", f, removed, err)
	}
	if bytes.Contains(out, []byte("Alice")) {
		t.Fatal("comment survived")
	}
	if _, err := gif.Decode(bytes.NewReader(out)); err != nil {
		t.Fatal(err)
	}
}

func TestWebP(t *testing.T) {
	chunk := func(tag string, data []byte) []byte {
		b := []byte(tag)
		n := make([]byte, 4)
		binary.LittleEndian.PutUint32(n, uint32(len(data)))
		b = append(append(b, n...), data...)
		if len(data)%2 == 1 {
			b = append(b, 0)
		}
		return b
	}
	vp8x := make([]byte, 10)
	vp8x[0] = 0x0C | 0x10 // EXIF + XMP + alpha flags
	body := []byte("WEBP")
	body = append(body, chunk("VP8X", vp8x)...)
	body = append(body, chunk("EXIF", []byte("GPS secret"))...)
	body = append(body, chunk("VP8L", []byte{1, 2, 3, 4, 5})...)
	body = append(body, chunk("XMP ", []byte("Alice"))...)
	file := append([]byte("RIFF\x00\x00\x00\x00"), body...)
	binary.LittleEndian.PutUint32(file[4:], uint32(len(body)))
	out, f, removed, err := Clean(file)
	if err != nil || f != WebP || !removed {
		t.Fatalf("Clean: %v %v %v", f, removed, err)
	}
	if bytes.Contains(out, []byte("secret")) || bytes.Contains(out, []byte("Alice")) {
		t.Fatal("metadata survived")
	}
	if int(binary.LittleEndian.Uint32(out[4:]))+8 != len(out) {
		t.Fatal("RIFF size not fixed up")
	}
	if out[20]&0x0C != 0 || out[20]&0x10 == 0 {
		t.Fatalf("VP8X flags wrong: %#x", out[20])
	}
	if !bytes.Contains(out, []byte{1, 2, 3, 4, 5}) {
		t.Fatal("picture data lost")
	}
}

func TestUnsupported(t *testing.T) {
	if _, _, _, err := Clean([]byte("%PDF-1.7 ...")); err != ErrUnsupported {
		t.Fatalf("err = %v", err)
	}
}
