package tools

import (
	"encoding/base64"
	"encoding/json"
	"gf-lt/models"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestViewImgReturnsAValidBoundedMultimodalPayload(t *testing.T) {
	dir := t.TempDir()
	prev := GetFSRoot()
	SetFSRoot(dir)
	t.Cleanup(func() { SetFSRoot(prev) })

	path := filepath.Join(dir, "noise.png")
	img := image.NewRGBA(image.Rect(0, 0, 1024, 1024))
	rng := rand.New(rand.NewSource(1))
	for y := 0; y < 1024; y++ {
		for x := 0; x < 1024; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(rng.Intn(256)),
				G: uint8(rng.Intn(256)),
				B: uint8(rng.Intn(256)),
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

	out, err := CallToolWithAgent("view_img", map[string]string{"file": path})
	if err != nil {
		t.Fatalf("view_img failed: %v", err)
	}
	if len(out) <= MaxToolResultBytes {
		t.Fatalf("test image produced only %d bytes; it should exceed the text cap", len(out))
	}
	if !models.IsMultimodalPayload(out) {
		t.Fatalf("view_img output is not a multimodal payload: %.80s", out)
	}
	var resp models.MultimodalToolResp
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("truncated/corrupt multimodal payload: %v", err)
	}
	if len(resp.Parts) != 2 {
		t.Fatalf("expected text+image parts, got %d", len(resp.Parts))
	}
	const prefix = "data:image/jpeg;base64,"
	url := resp.Parts[1]["url"]
	if !strings.HasPrefix(url, prefix) {
		t.Fatalf("image part is not a bounded JPEG: %.40s", url)
	}
	if _, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, prefix)); err != nil {
		t.Fatalf("image part is not valid base64: %v", err)
	}
}
