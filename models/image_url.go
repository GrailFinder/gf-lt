package models

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"strings"

	"github.com/nfnt/resize"
)

const (
	// maxInlineImageDimension caps the long edge of an image sent to the model.
	// Scene art and screenshots stay readable at this size; anything larger only
	// costs tokens.
	maxInlineImageDimension = 1024
	// maxInlineImageBytes caps the base64 payload, not the raw file. The generic
	// tool-result cap is for text and is far too small for a useful image, so
	// images get their own budget and TruncateToolResult leaves them intact.
	maxInlineImageBytes = 256 * 1024
)

// CreateImageURLFromPath creates a bounded data URL from an image file path.
//
// Small images pass through untouched. Larger images are decoded, downscaled to
// maxInlineImageDimension and re-encoded as JPEG until the base64 payload fits
// maxInlineImageBytes. This keeps view_img/browser screenshots from either
// flooding the context or being cut in half by the text truncator.
func CreateImageURLFromPath(imagePath string) (string, error) {
	data, err := os.ReadFile(imagePath)
	if err != nil {
		return "", err
	}
	mimeType := imageMimeType(imagePath)

	// Fast path: already small enough for the budget, and not oversized.
	if base64.StdEncoding.EncodedLen(len(data)) <= maxInlineImageBytes {
		cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
		if cfgErr != nil || (cfg.Width <= maxInlineImageDimension && cfg.Height <= maxInlineImageDimension) {
			return buildImageDataURL(mimeType, data), nil
		}
	}

	img, _, decodeErr := image.Decode(bytes.NewReader(data))
	if decodeErr != nil {
		// An unsupported codec (for example webp or svg). Keep the original:
		// returning a data URL is better than failing the view, and formats we
		// cannot decode are rare enough that the old path is still useful.
		return buildImageDataURL(mimeType, data), nil
	}

	encoded, err := encodeBoundedImage(img)
	if err != nil {
		return "", err
	}
	return buildImageDataURL("image/jpeg", encoded), nil
}

func encodeBoundedImage(img image.Image) ([]byte, error) {
	target := fitImage(img, maxInlineImageDimension)
	quality := 85

	for attempt := 0; attempt < 12; attempt++ {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, flattenOnWhite(target), &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if base64.StdEncoding.EncodedLen(buf.Len()) <= maxInlineImageBytes {
			return buf.Bytes(), nil
		}
		if quality > 70 {
			quality -= 10
			continue
		}

		bounds := target.Bounds()
		if bounds.Dx() <= 256 || bounds.Dy() <= 256 {
			return nil, fmt.Errorf("image is still larger than %d bytes after resizing", maxInlineImageBytes)
		}
		if bounds.Dx() >= bounds.Dy() {
			target = resize.Resize(uint(bounds.Dx()*3/4), 0, target, resize.Lanczos3)
		} else {
			target = resize.Resize(0, uint(bounds.Dy()*3/4), target, resize.Lanczos3)
		}
		quality = 80
	}
	return nil, fmt.Errorf("could not encode image within %d bytes", maxInlineImageBytes)
}

func fitImage(img image.Image, max int) image.Image {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= max && h <= max {
		return img
	}
	if w >= h {
		return resize.Resize(uint(max), 0, img, resize.Lanczos3)
	}
	return resize.Resize(0, uint(max), img, resize.Lanczos3)
}

// flattenOnWhite avoids black transparency artifacts when PNG/GIF art is
// re-encoded as JPEG.
func flattenOnWhite(img image.Image) image.Image {
	bounds := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Over)
	return dst
}

func buildImageDataURL(mimeType string, data []byte) string {
	return fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(data))
}

func imageMimeType(imagePath string) string {
	switch {
	case strings.HasSuffix(strings.ToLower(imagePath), ".png"):
		return "image/png"
	case strings.HasSuffix(strings.ToLower(imagePath), ".jpg"),
		strings.HasSuffix(strings.ToLower(imagePath), ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(strings.ToLower(imagePath), ".gif"):
		return "image/gif"
	case strings.HasSuffix(strings.ToLower(imagePath), ".webp"):
		return "image/webp"
	default:
		return "image/jpeg"
	}
}
