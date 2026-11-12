package models

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateImageURLFromPathBoundsLargeImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.png")
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1600; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(x % 256),
				G: uint8(y % 256),
				B: uint8((x + y) % 256),
				A: 255,
			})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	url, err := CreateImageURLFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(url, prefix) {
		t.Fatalf("large image should be re-encoded as JPEG, got %.40s", url)
	}
	encoded := strings.TrimPrefix(url, prefix)
	if len(encoded) > maxInlineImageBytes {
		t.Fatalf("base64 payload is %d bytes, want <= %d", len(encoded), maxInlineImageBytes)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("payload is not valid base64: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("payload is not a decodable image: %v", err)
	}
	if cfg.Width > maxInlineImageDimension || cfg.Height > maxInlineImageDimension {
		t.Fatalf("image is %dx%d, want long edge <= %d", cfg.Width, cfg.Height, maxInlineImageDimension)
	}
}

func TestCreateImageURLFromPathPassesSmallImageThrough(t *testing.T) {
	path := filepath.Join(t.TempDir(), "small.png")
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 200, G: 40, B: 10, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	url, err := CreateImageURLFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("small image should keep its format, got %.40s", url)
	}
}
