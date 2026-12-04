// Package stripmeta removes personal metadata (camera and phone model, GPS position,
// timestamps, software, author comments, embedded thumbnails) from pictures, without
// re-encoding them: the picture data is copied byte for byte, only the metadata
// blocks are left out. Standard library only; nothing leaves the machine.
//
// Supported: JPEG, PNG, WebP, GIF (recognised by their first bytes, not the file name).
// Everything else is reported as [ErrUnsupported] so the caller can say the file may
// still carry metadata (PDF, Office documents, audio, video and HEIC are not handled).
//
// JPEG keeps one tiny piece of EXIF on purpose: the Orientation flag, because phone
// photos are stored sideways and rely on it to display upright. It carries no
// personal information.
package stripmeta

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrUnsupported means the data is not a picture format this package cleans.
var ErrUnsupported = errors.New("stripmeta: not a supported picture format")

// Format names a recognised picture format.
type Format string

const (
	JPEG Format = "jpeg"
	PNG  Format = "png"
	WebP Format = "webp"
	GIF  Format = "gif"
)

// Detect recognises a supported picture by its first bytes.
func Detect(b []byte) (Format, bool) {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return JPEG, true
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return PNG, true
	case len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return WebP, true
	case bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a")):
		return GIF, true
	}
	return "", false
}

// Clean returns data without its metadata, the format it was recognised as, and
// whether anything was actually removed. Damaged data is an error, never passed through.
func Clean(data []byte) (out []byte, f Format, removed bool, err error) {
	f, ok := Detect(data)
	if !ok {
		return nil, "", false, ErrUnsupported
	}
	switch f {
	case JPEG:
		out, err = cleanJPEG(data)
	case PNG:
		out, err = cleanPNG(data)
	case WebP:
		out, err = cleanWebP(data)
	case GIF:
		out, err = cleanGIF(data)
	}
	if err != nil {
		return nil, f, false, fmt.Errorf("stripmeta: %s: %w", f, err)
	}
	return out, f, !bytes.Equal(out, data), nil
}

var errTruncated = errors.New("truncated or damaged file")

// ---- JPEG ---------------------------------------------------------------

func cleanJPEG(d []byte) ([]byte, error) {
	out := make([]byte, 0, len(d))
	out = append(out, 0xFF, 0xD8)
	i := 2
	orientation := 0
	var kept []byte // segments to keep, written after the orientation segment
	for {
		if i+1 >= len(d) {
			return nil, errTruncated
		}
		if d[i] != 0xFF {
			return nil, errors.New("bad marker")
		}
		m := d[i+1]
		if m == 0xFF { // fill byte
			i++
			continue
		}
		if m == 0xD9 { // EOI: anything after it is dropped
			break
		}
		if m == 0x01 || (m >= 0xD0 && m <= 0xD7) { // standalone markers
			kept = append(kept, 0xFF, m)
			i += 2
			continue
		}
		if i+3 >= len(d) {
			return nil, errTruncated
		}
		segLen := int(binary.BigEndian.Uint16(d[i+2:]))
		if segLen < 2 || i+2+segLen > len(d) {
			return nil, errTruncated
		}
		seg := d[i : i+2+segLen]
		payload := d[i+4 : i+2+segLen]
		switch {
		case m == 0xE1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")):
			if o := exifOrientation(payload[6:]); o > 0 && orientation == 0 {
				orientation = o
			}
		case m == 0xE0 && bytes.HasPrefix(payload, []byte("JFIF\x00")) && len(payload) > 14 && (payload[12] != 0 || payload[13] != 0):
			// a JFIF header carrying an embedded thumbnail: keep the header, drop the thumbnail
			h := append([]byte{}, d[i:i+4+14]...)
			binary.BigEndian.PutUint16(h[2:], 16)
			h[4+12], h[4+13] = 0, 0
			kept = append(kept, h...)
		case m == 0xE0, m == 0xEE: // JFIF header, Adobe colour transform: no personal data
			kept = append(kept, seg...)
		case m == 0xE2 && bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00")): // colour profile
			kept = append(kept, seg...)
		case m >= 0xE0 && m <= 0xEF, m == 0xFE:
			// other APPn (XMP, IPTC, MPF, vendor blocks) and comments: dropped
		default: // frame, tables, scan header
			kept = append(kept, seg...)
		}
		i += 2 + segLen
		if m == 0xDA { // start of scan: entropy-coded data follows, up to the next real marker
			j := i
			for j+1 < len(d) {
				if d[j] == 0xFF && d[j+1] != 0x00 && !(d[j+1] >= 0xD0 && d[j+1] <= 0xD7) && d[j+1] != 0xFF {
					break
				}
				j++
			}
			if j+1 >= len(d) {
				return nil, errTruncated
			}
			kept = append(kept, d[i:j]...)
			i = j
		}
	}
	if orientation > 1 {
		out = append(out, orientationSegment(orientation)...)
	}
	out = append(out, kept...)
	out = append(out, 0xFF, 0xD9)
	return out, nil
}

// exifOrientation reads the Orientation tag (1..8) from a TIFF block, or 0.
func exifOrientation(t []byte) int {
	if len(t) < 8 {
		return 0
	}
	var bo binary.ByteOrder
	switch string(t[0:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 0
	}
	if bo.Uint16(t[2:]) != 42 {
		return 0
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 0
	}
	n := int(bo.Uint16(t[off:]))
	for k := 0; k < n; k++ {
		e := off + 2 + k*12
		if e+12 > len(t) {
			return 0
		}
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
		}
	}
	return 0
}

// orientationSegment builds an APP1 segment holding only the Orientation tag.
func orientationSegment(o int) []byte {
	var b bytes.Buffer
	b.WriteString("Exif\x00\x00")
	b.WriteString("MM")
	_ = binary.Write(&b, binary.BigEndian, uint16(42))
	_ = binary.Write(&b, binary.BigEndian, uint32(8))
	_ = binary.Write(&b, binary.BigEndian, uint16(1)) // one entry
	_ = binary.Write(&b, binary.BigEndian, uint16(0x0112))
	_ = binary.Write(&b, binary.BigEndian, uint16(3)) // SHORT
	_ = binary.Write(&b, binary.BigEndian, uint32(1))
	_ = binary.Write(&b, binary.BigEndian, uint16(o))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // no next IFD
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(b.Len()+2))
	return append(seg, b.Bytes()...)
}

// ---- PNG ----------------------------------------------------------------

var pngKeep = map[string]bool{
	"IHDR": true, "PLTE": true, "IDAT": true, "IEND": true, "tRNS": true, "gAMA": true, "cHRM": true,
	"sRGB": true, "iCCP": true, "sBIT": true, "bKGD": true, "hIST": true, "pHYs": true,
	"acTL": true, "fcTL": true, "fdAT": true, // animated PNG
}

func cleanPNG(d []byte) ([]byte, error) {
	out := append([]byte{}, d[:8]...)
	i := 8
	for {
		if i+12 > len(d) {
			return nil, errTruncated
		}
		n := int(binary.BigEndian.Uint32(d[i:]))
		if n < 0 || i+12+n > len(d) {
			return nil, errTruncated
		}
		typ := string(d[i+4 : i+8])
		if pngKeep[typ] {
			out = append(out, d[i:i+12+n]...)
		}
		i += 12 + n
		if typ == "IEND" {
			return out, nil // anything after IEND is dropped
		}
	}
}

// ---- WebP ---------------------------------------------------------------

func cleanWebP(d []byte) ([]byte, error) {
	if len(d) < 12 {
		return nil, errTruncated
	}
	riffEnd := 8 + int(binary.LittleEndian.Uint32(d[4:]))
	if riffEnd > len(d) || riffEnd < 12 {
		return nil, errTruncated
	}
	out := append([]byte{}, d[:12]...)
	i := 12
	for i+8 <= riffEnd {
		tag := string(d[i : i+4])
		n := int(binary.LittleEndian.Uint32(d[i+4:]))
		end := i + 8 + n + n%2
		if i+8+n > riffEnd {
			return nil, errTruncated
		}
		if end > riffEnd {
			end = riffEnd
		}
		switch tag {
		case "EXIF", "XMP ":
			// dropped
		case "VP8X":
			c := append([]byte{}, d[i:end]...)
			if len(c) > 8 {
				c[8] &^= 0x08 | 0x04 // flags: no EXIF, no XMP
			}
			out = append(out, c...)
		default:
			out = append(out, d[i:end]...)
		}
		i = end
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out, nil
}

// ---- GIF ----------------------------------------------------------------

func cleanGIF(d []byte) ([]byte, error) {
	if len(d) < 13 {
		return nil, errTruncated
	}
	out := append([]byte{}, d[:13]...)
	i := 13
	if d[10]&0x80 != 0 { // global colour table
		n := 3 * (1 << (uint(d[10]&7) + 1))
		if i+n > len(d) {
			return nil, errTruncated
		}
		out = append(out, d[i:i+n]...)
		i += n
	}
	skipBlocks := func(j int) (int, error) { // sub-blocks up to and including the 0 terminator
		for {
			if j >= len(d) {
				return 0, errTruncated
			}
			n := int(d[j])
			j += 1 + n
			if n == 0 {
				return j, nil
			}
		}
	}
	for {
		if i >= len(d) {
			return nil, errTruncated
		}
		switch d[i] {
		case 0x3B: // trailer
			return append(out, 0x3B), nil
		case 0x21: // extension
			if i+2 > len(d) {
				return nil, errTruncated
			}
			label := d[i+1]
			end, err := skipBlocks(i + 2)
			if err != nil {
				return nil, err
			}
			keep := label == 0xF9 // graphic control (animation timing)
			if label == 0xFF && i+14 <= len(d) && d[i+2] == 11 && string(d[i+3:i+14]) == "NETSCAPE2.0" {
				keep = true // loop count
			}
			if keep {
				out = append(out, d[i:end]...)
			}
			i = end
		case 0x2C: // image descriptor
			if i+10 > len(d) {
				return nil, errTruncated
			}
			start := i
			flags := d[i+9]
			i += 10
			if flags&0x80 != 0 {
				n := 3 * (1 << (uint(flags&7) + 1))
				i += n
			}
			i++ // LZW minimum code size
			end, err := skipBlocks(i)
			if err != nil {
				return nil, err
			}
			out = append(out, d[start:end]...)
			i = end
		default:
			return nil, errors.New("bad block")
		}
	}
}
