// Package icon normalizes an uploaded image into the two PNG sizes fnOS uses
// for application icons.
package icon

import (
	"bytes"
	"fmt"
	"image"
	stddraw "image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const (
	// MaxUploadBytes is the largest image the manager accepts from the browser.
	MaxUploadBytes = 2 << 20
	// MaxLocalBytes lets a NAS path carry a larger original; the manager
	// decodes and scales it locally instead of rejecting it.
	MaxLocalBytes = 20 << 20
	// MaxPixels rejects decompression bombs before decoding the full image.
	MaxPixels = 16 << 20
	// MaxLocalPixels is the matching pixel ceiling for a local file.
	MaxLocalPixels = 32 << 20
	// MinSide is the smallest source image for uploads. Anything smaller is
	// upscaled to the icon sizes rather than rejected.
	MinSide = 1
	// MinFaviconSide is the smallest site icon we accept from a fetch; site
	// icons are often 32x32, so they are upscaled instead of rejected.
	MinFaviconSide = 16
)

// Set is the pair of PNG icons embedded in an fpk.
type Set struct {
	Icon64  []byte
	Icon256 []byte
}

// Normalize fits the source into a 256x256 square and produces 256px and 64px
// PNGs. Non-square images are scaled to fit their long edge and centered on a
// transparent square, so the whole picture is kept. It accepts PNG, JPEG, GIF,
// BMP, WebP and ICO, converts everything to PNG, keeps alpha, and scales both
// up and down so any source size works.
func Normalize(data []byte) (Set, error) {
	return normalize(data, MinSide, true, MaxUploadBytes, MaxPixels)
}

// NormalizeLocal is Normalize for an image read from a NAS path: it allows a
// larger source file and pixel count because the operator picked a local file
// rather than uploading bytes through the browser.
func NormalizeLocal(data []byte) (Set, error) {
	return normalize(data, MinSide, true, MaxLocalBytes, MaxLocalPixels)
}

// NormalizeFavicon is Normalize for a site icon fetched from a target: it also
// accepts ICO and allows sources down to 16x16, upscaling them.
func NormalizeFavicon(data []byte) (Set, error) {
	return normalize(data, MinFaviconSide, true, MaxUploadBytes, MaxPixels)
}

func normalize(data []byte, minSide int, allowICO bool, maxBytes, maxPixels int) (Set, error) {
	var zero Set
	if len(data) == 0 {
		return zero, fmt.Errorf("image is empty")
	}
	if len(data) > maxBytes {
		return zero, fmt.Errorf("image is larger than %d bytes", maxBytes)
	}
	src, width, height, err := decodeImage(data, allowICO, maxPixels)
	if err != nil {
		return zero, err
	}
	// ICO frames are routinely 32x32 even when the artwork is fine, so an
	// uploaded .ico is held to the same floor as a fetched site icon.
	if allowICO && isICO(data) {
		minSide = MinFaviconSide
	}
	if width < minSide || height < minSide {
		return zero, fmt.Errorf("image must be at least %dx%d, got %dx%d", minSide, minSide, width, height)
	}
	b := src.Bounds()
	width, height = b.Dx(), b.Dy()
	full := image.NewNRGBA(image.Rect(0, 0, width, height))
	stddraw.Draw(full, full.Bounds(), src, b.Min, stddraw.Src)

	// Fit the long edge to 256 and center the result on a transparent square,
	// so a non-square image keeps the whole picture instead of losing its sides.
	scale := 256.0 / float64(width)
	if height > width {
		scale = 256.0 / float64(height)
	}
	fw := int(math.Round(float64(width) * scale))
	fh := int(math.Round(float64(height) * scale))
	if fw < 1 {
		fw = 1
	}
	if fh < 1 {
		fh = 1
	}
	fit := resample(full, fw, fh)
	if fit == nil {
		return zero, fmt.Errorf("resize image to fit 256x256")
	}
	icon256 := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	offset := image.Pt((256-fw)/2, (256-fh)/2)
	stddraw.Draw(icon256, image.Rectangle{Min: offset, Max: offset.Add(image.Pt(fw, fh))}, fit, image.Point{}, stddraw.Src)
	icon64 := resample(icon256, 64, 64)
	if icon64 == nil {
		return zero, fmt.Errorf("resize image to 64x64")
	}

	out256, err := encodePNG(icon256)
	if err != nil {
		return zero, err
	}
	out64, err := encodePNG(icon64)
	if err != nil {
		return zero, err
	}
	return Set{Icon64: out64, Icon256: out256}, nil
}

func decodeImage(data []byte, allowICO bool, maxPixels int) (image.Image, int, int, error) {
	if allowICO && isICO(data) {
		img, err := decodeICO(data)
		if err != nil {
			return nil, 0, 0, err
		}
		b := img.Bounds()
		return img, b.Dx(), b.Dy(), nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if hint := formatHint(data); hint != "" {
			return nil, 0, 0, fmt.Errorf("not a PNG, JPEG, GIF, BMP, WebP, or ICO image: detected %s", hint)
		}
		return nil, 0, 0, fmt.Errorf("not a PNG, JPEG, GIF, BMP, WebP, or ICO image: %w", err)
	}
	if !supportedFormat(format) {
		return nil, 0, 0, fmt.Errorf("unsupported image format %q; use PNG, JPEG, GIF, BMP, WebP, or ICO", format)
	}
	if int64(cfg.Width)*int64(cfg.Height) > int64(maxPixels) {
		return nil, 0, 0, fmt.Errorf("image has too many pixels (max %d)", maxPixels)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode image: %w", err)
	}
	return src, cfg.Width, cfg.Height, nil
}

// supportedFormat lists the still-image formats the standard library and
// golang.org/x/image register at init; every one of them is converted to PNG.
func supportedFormat(format string) bool {
	switch format {
	case "png", "jpeg", "gif", "bmp", "webp":
		return true
	}
	return false
}

// formatHint names the container we saw when no decoder claimed the bytes, so
// the UI can say "this is an SVG/AVIF" instead of a bare unknown-format error.
func formatHint(data []byte) string {
	switch {
	case isICO(data):
		return "ICO"
	case len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "WebP"
	case bytes.HasPrefix(bytes.TrimSpace(data), []byte("<svg")), bytes.Contains(data[:min(len(data), 512)], []byte("<svg")):
		return "SVG (unsupported)"
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		return "AVIF/HEIC (unsupported)"
	}
	return ""
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("encode icon: %w", err)
	}
	return buf.Bytes(), nil
}
