package profiles

import (
	"encoding/binary"
	"image"
	"image/color"
)

// A minimal EXIF orientation reader. Go's image/jpeg decodes pixels and throws
// the APP1 block away; sharp applies orientation on .rotate(). Reading tag 0x0112
// here lets one applyOrientation() be the single place "applied then stripped"
// happens — the encoder output carries no EXIF, so stripping is automatic.

func jpegEXIFOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xff {
			return 1
		}
		marker := data[i+1]
		if marker == 0xda || marker == 0xd9 { // start of scan / end: no EXIF found
			return 1
		}
		// standalone markers without a length byte
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) || marker == 0xff {
			i += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(data) {
			return 1
		}
		if marker == 0xe1 {
			if o := exifOrientationInAPP1(data[i+4 : i+2+segLen]); o != 0 {
				return o
			}
		}
		i += 2 + segLen
	}
	return 1
}

func exifOrientationInAPP1(seg []byte) int {
	if len(seg) < 6 || string(seg[:4]) != "Exif" || seg[4] != 0 || seg[5] != 0 {
		return 0
	}
	tiff := seg[6:]
	if len(tiff) < 8 {
		return 0
	}
	var bo binary.ByteOrder = binary.BigEndian
	if string(tiff[:2]) == "II" {
		bo = binary.LittleEndian
	} else if string(tiff[:2]) != "MM" {
		return 0
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	return orientationInIFD(tiff, ifdOff, bo)
}

func orientationInIFD(tiff []byte, off int, bo binary.ByteOrder) int {
	if off < 0 || off+2 > len(tiff) {
		return 0
	}
	n := int(bo.Uint16(tiff[off : off+2]))
	for k := 0; k < n; k++ {
		e := off + 2 + k*12
		if e+12 > len(tiff) {
			return 0
		}
		// entry: tag(2) type(2) count(4) value/offset(4). Orientation is a
		// SHORT stored inline in the first two bytes of the value field.
		if bo.Uint16(tiff[e:e+2]) == 0x0112 && bo.Uint16(tiff[e+2:e+4]) == 3 {
			return int(bo.Uint16(tiff[e+8 : e+10]))
		}
	}
	return 0
}

// applyOrientation returns the image as EXIF says it should be displayed.
// Orientation 1 (or an unknown value) is a no-op.
func applyOrientation(src image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	at := func(x, y int) color.Color { return src.At(b.Min.X+x, b.Min.Y+y) }

	// Where each pixel of the upright picture is in the stored one.
	mapped := func(x, y int) (int, int) {
		switch orientation {
		case 2:
			return w - 1 - x, y
		case 3:
			return w - 1 - x, h - 1 - y
		case 4:
			return x, h - 1 - y
		case 5:
			return y, x
		case 6:
			return y, h - 1 - x
		case 7:
			return w - 1 - y, h - 1 - x
		default: // 8
			return w - 1 - y, x
		}
	}

	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			sx, sy := mapped(x, y)
			dst.Set(x, y, at(sx, sy))
		}
	}
	return dst
}
