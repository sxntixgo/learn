package profiles

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	// registers the "webp" image format with image/{Decode,DecodeConfig}, like
	// sharp does on the Node side; Encode below is the encoder.
	"github.com/gen2brain/webp"
	"golang.org/x/image/draw"
)

// Avatar pipeline, mirroring api/src/profile/avatar.ts step for step: sniff
// the magic bytes, read the header, refuse in exactly Node's order with
// exactly its wording (avatar.test.ts asserts each), apply EXIF orientation,
// cover-resize to 256×256 from the centre and re-encode as WebP q82.

const (
	maxAvatarBytes  = 2 << 20 // MAX_AVATAR_BYTES — 2 MiB
	maxAvatarPixels = 50_000_000
	avatarEdgePx    = 256
	// sharp's default effort is 4; libwebp calls the same knob "method".
	// webp.Options has no Effort field, so Method: 4 is the matching setting.
	webpQuality = 82
	webpMethod  = 4

	acceptedUploadTypesList = "image/jpeg, image/png, image/webp"
)

// Refusals that map to a status rather than a generic 400 (routes.ts:
// too-large and too-many-pixels answer 413).
type ErrAvatarTooLarge struct{ N int }

func (e ErrAvatarTooLarge) Error() string {
	return fmt.Sprintf("Image is %d bytes; the limit is %d.", e.N, maxAvatarBytes)
}

type ErrAvatarTooManyPixels struct{ W, H, Pixels int }

func (e ErrAvatarTooManyPixels) Error() string {
	return fmt.Sprintf("Image is %d\u00d7%d (%d pixels); the limit is %d.", e.W, e.H, e.Pixels, maxAvatarPixels)
}

// SniffType returns the bare format name the first bytes claim — "jpeg",
// "png", "webp" — or "". Claims, not proves; ProcessAvatar cross-checks. The
// len < 12 guard and the byte tests are avatar.ts's verbatim.
func SniffType(b []byte) string {
	if len(b) < 12 {
		return ""
	}
	switch {
	case b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return "jpeg"
	case b[0] == 0x89 && b[1] == 0x50 && b[2] == 0x4e && b[3] == 0x47 &&
		b[4] == 0x0d && b[5] == 0x0a && b[6] == 0x1a && b[7] == 0x0a:
		return "png"
	case string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp"
	}
	return ""
}

func headerErr(err error) error {
	return errors.New("Could not read the image header: " + err.Error())
}

// ProcessAvatar returns (data, contentType, etag) or an error whose message is
// the refusal text. Never panics for bad input: a malformed upload is an
// ordinary outcome, like Node's { ok: false } result.
func ProcessAvatar(data []byte) ([]byte, string, string, error) {
	if len(data) > maxAvatarBytes {
		return nil, "", "", ErrAvatarTooLarge{len(data)}
	}

	sniffed := SniffType(data)
	if sniffed == "" {
		return nil, "", "", errors.New("Only " + acceptedUploadTypesList + " are accepted.")
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", headerErr(err)
	}
	if format != sniffed {
		label := format
		if label == "" {
			label = "nothing"
		}
		return nil, "", "", fmt.Errorf("Image claims to be %s but decodes as %s.", sniffed, label)
	}

	width, height := cfg.Width, cfg.Height
	if width == 0 || height == 0 {
		return nil, "", "", errors.New("The image header carries no dimensions.")
	}
	if width*height > maxAvatarPixels {
		return nil, "", "", ErrAvatarTooManyPixels{width, height, width * height}
	}

	in, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", headerErr(err)
	}

	// sharp's .rotate() applies the EXIF orientation at decode and its encoder
	// strips it on output — "applied then stripped", one code path here too.
	in = applyOrientation(in, exifOrientation(data, sniffed))

	out := coverResize(in, avatarEdgePx, avatarEdgePx)
	var buf bytes.Buffer
	if err := webp.Encode(&buf, out, webp.Options{Quality: webpQuality, Method: webpMethod}); err != nil {
		return nil, "", "", errors.New("Could not re-encode the image: " + strings.TrimSuffix(err.Error(), "."))
	}
	enc := buf.Bytes()

	sum := sha256.Sum256(enc)
	return enc, "image/webp", hex.EncodeToString(sum[:]), nil
}

// coverResize mirrors sharp resize({fit:'cover', position:'centre'}): scale so
// the short side fills the box, then crop the overflow evenly.
func coverResize(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	sx, sy := b.Dx(), b.Dy()
	if sx <= 0 || sy <= 0 {
		return image.NewRGBA(image.Rect(0, 0, w, h))
	}
	scale := float64(w) / float64(sx)
	if f := float64(h) / float64(sy); f > scale {
		scale = f
	}
	tw := int(math.Round(float64(sx) * scale))
	th := int(math.Round(float64(sy) * scale))

	scaled := image.NewRGBA(image.Rect(0, 0, tw, th))
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), src, b, draw.Over, nil)

	cropX, cropY := (tw-w)/2, (th-h)/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.Set(x, y, scaled.At(min(cropX+x, tw-1), min(cropY+y, th-1)))
		}
	}
	return dst
}

// exifOrientation reads the orientation this port must apply itself. Go's jpeg
// decoder ignores EXIF entirely, so that value is applied by hand; webp comes
// through gen2brain (whose decode honours its EXIF chunk like sharp) and png
// has no orientation to speak of.
func exifOrientation(data []byte, format string) int {
	if format == "jpeg" {
		return jpegEXIFOrientation(data)
	}
	return 1
}
