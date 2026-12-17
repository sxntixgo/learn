package profiles

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func hexSHA(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The refusal texts are wire-visible (avatar.test.ts asserts them verbatim),
// and the byte-order sniffing is what stops a polyglot pretending to be a PNG.

func pngHeaderWithSize(width, height uint32) []byte {
	out := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:], width)
	binary.BigEndian.PutUint32(ihdr[4:], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // color type: truecolor
	chunk := append([]byte("IHDR"), ihdr[:]...)
	out = binary.BigEndian.AppendUint32(out, 13)
	out = append(out, chunk...)
	out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(chunk))
	return out
}

func TestSniffType(t *testing.T) {
	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	jpegMagic := []byte{0xff, 0xd8, 0xff, 0xe0}
	webpMagic := append([]byte("RIFF"), 0, 0, 0, 0, 'W', 'E', 'B', 'P')

	if got := SniffType(append(pngMagic, make([]byte, 16)...)); got != "png" {
		t.Errorf("png: %q", got)
	}
	if got := SniffType(append(jpegMagic, make([]byte, 12)...)); got != "jpeg" {
		t.Errorf("jpeg: %q", got)
	}
	if got := SniffType(webpMagic); got != "webp" {
		t.Errorf("webp: %q", got)
	}
	// GIF — the upload avatar.test.ts expects to be refused — and short input.
	if got := SniffType([]byte("GIF89a1234567")); got != "" {
		t.Errorf("gif: %q", got)
	}
	if got := SniffType(pngMagic[:7]); got != "" {
		t.Errorf("short input: %q", got)
	}
}

func TestProcessAvatarRefusalMessages(t *testing.T) {
	t.Run("oversized body is 413-bound with the byte count in the text", func(t *testing.T) {
		_, _, _, err := ProcessAvatar(make([]byte, maxAvatarBytes+1))
		var tooLarge ErrAvatarTooLarge
		if !errors.As(err, &tooLarge) {
			t.Fatalf("expected ErrAvatarTooLarge, got %v", err)
		}
		want := "Image is 2097153 bytes; the limit is 2097152."
		if err.Error() != want {
			t.Errorf("got %q want %q", err.Error(), want)
		}
	})

	t.Run("unrecognised bytes name the accepted types", func(t *testing.T) {
		_, _, _, err := ProcessAvatar([]byte("GIF89a1234567"))
		if err == nil || err.Error() != "Only image/jpeg, image/png, image/webp are accepted." {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("pixel cap counts from the header alone", func(t *testing.T) {
		// A valid IHDR for 9000x6000 with no image data after it: sharp reads
		// metadata without decoding, and so must we — the refusal happens
		// before any pixel work.
		_, _, _, err := ProcessAvatar(pngHeaderWithSize(9000, 6000))
		var tooMany ErrAvatarTooManyPixels
		if !errors.As(err, &tooMany) {
			t.Fatalf("expected ErrAvatarTooManyPixels, got %v", err)
		}
		want := "Image is 9000×6000 (54000000 pixels); the limit is 50000000."
		if err.Error() != want {
			t.Errorf("got %q want %q", err.Error(), want)
		}
	})

	t.Run("truncated png fails as a header error, not a panic", func(t *testing.T) {
		_, _, _, err := ProcessAvatar(pngHeaderWithSize(4, 4))
		if err == nil || !strings.HasPrefix(err.Error(), "Could not read the image header: ") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestProcessAvatarReencodesToSquareWebp(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 300, 100))
	for y := range 100 {
		for x := range 300 {
			src.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 42, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, src); err != nil {
		t.Fatal(err)
	}

	data, contentType, etag, err := ProcessAvatar(raw.Bytes())
	if err != nil {
		t.Fatalf("ProcessAvatar: %v", err)
	}
	if contentType != "image/webp" {
		t.Errorf("content type %q", contentType)
	}
	if len(etag) != 64 || etag != hexSHA(data) {
		t.Errorf("etag %q is not the sha256 of the payload", etag)
	}
	if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatalf("not a webp container")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode config of output: %v", err)
	}
	if format != "webp" || cfg.Width != 256 || cfg.Height != 256 {
		t.Errorf("output is %s %dx%d, want webp 256x256", format, cfg.Width, cfg.Height)
	}
}
