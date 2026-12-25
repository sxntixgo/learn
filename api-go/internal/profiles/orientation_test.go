package profiles

import (
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

// exifJPEG is the start of a photo as a phone writes it: a JFIF block, then EXIF
// with one entry before the orientation.
func exifJPEG(bo binary.AppendByteOrder, order string, orientation uint16) []byte {
	tiff := append([]byte(order), bo.AppendUint32(bo.AppendUint16(nil, 42), 8)...)
	tiff = bo.AppendUint16(tiff, 2)
	for _, e := range [][2]uint16{{0x010f, 7}, {0x0112, orientation}} {
		tiff = bo.AppendUint32(bo.AppendUint16(bo.AppendUint16(tiff, e[0]), 3), 1)
		tiff = append(bo.AppendUint16(tiff, e[1]), 0, 0)
	}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe0, 0, 4, 'J', 'F', 0xff, 0xe1}
	return append(binary.BigEndian.AppendUint16(out, uint16(len(seg)+2)), seg...)
}

func TestJPEGOrientationIsRead(t *testing.T) {
	for want := uint16(1); want <= 8; want++ {
		if got := jpegEXIFOrientation(exifJPEG(binary.BigEndian, "MM", want)); got != int(want) {
			t.Errorf("big-endian %d read as %d", want, got)
		}
		if got := jpegEXIFOrientation(exifJPEG(binary.LittleEndian, "II", want)); got != int(want) {
			t.Errorf("little-endian %d read as %d", want, got)
		}
	}
	if got := jpegEXIFOrientation(exifJPEG(binary.BigEndian, "??", 6)); got != 1 {
		t.Errorf("an unknown byte order read as %d", got)
	}
	// An upload may be cut or lie at any byte: upright, never a panic.
	photo := exifJPEG(binary.BigEndian, "MM", 6)
	for i := range photo {
		if got := jpegEXIFOrientation(photo[:i]); got != 1 {
			t.Errorf("cut after %d bytes: %d", i, got)
		}
		lying := append([]byte{}, photo...)
		lying[i] = 0xff
		jpegEXIFOrientation(lying)
	}
}

// Each orientation undone on a picture whose pixels are numbered 1 2 3 / 4 5 6.
func TestApplyOrientationTurnsThePictureUpright(t *testing.T) {
	src := image.NewGray(image.Rect(5, 5, 8, 7)) // not at 0,0: bounds must be respected
	for i := range 6 {
		src.SetGray(5+i%3, 5+i/3, color.Gray{Y: uint8(i + 1)})
	}
	for orientation, want := range map[int][][]uint8{
		1: {{1, 2, 3}, {4, 5, 6}}, 2: {{3, 2, 1}, {6, 5, 4}}, 3: {{6, 5, 4}, {3, 2, 1}}, 4: {{4, 5, 6}, {1, 2, 3}},
		5: {{1, 4}, {2, 5}, {3, 6}}, 6: {{4, 1}, {5, 2}, {6, 3}}, 7: {{6, 3}, {5, 2}, {4, 1}}, 8: {{3, 6}, {2, 5}, {1, 4}},
	} {
		got := applyOrientation(src, orientation)
		b := got.Bounds()
		if b.Dx() != len(want[0]) || b.Dy() != len(want) {
			t.Errorf("orientation %d: %v", orientation, b)
			continue
		}
		for y, row := range want {
			for x, v := range row {
				if r, _, _, _ := got.At(b.Min.X+x, b.Min.Y+y).RGBA(); uint8(r>>8) != v {
					t.Errorf("orientation %d at %d,%d: %d, want %d", orientation, x, y, r>>8, v)
				}
			}
		}
	}
}
