package pngmeta

import (
	"bytes"
	"gf-lt/models"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestReadMeta(t *testing.T) {
	cases := []struct {
		Filename string
	}{
		{
			Filename: "../sysprompts/llama.png",
		},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("test_%d", i), func(t *testing.T) {
			// Call the readMeta function
			pembed, err := extractChar(tc.Filename)
			if err != nil {
				t.Errorf("Expected no error, but got %v", err)
			}
			v, err := pembed.GetDecodedValue()
			if err != nil {
				t.Errorf("Expected no error, but got %v\n", err)
			}
			fmt.Printf("%+v\n", v.Simplify("Adam", tc.Filename))
		})
	}
}

// Test helper: Create a simple PNG image with test shapes
func createTestImage(t *testing.T) string {
	img := image.NewRGBA(image.Rect(0, 0, 200, 200))
	// Fill background with white
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, color.White)
		}
	}
	// Draw a red square
	for y := 50; y < 150; y++ {
		for x := 50; x < 150; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	// Draw a blue circle
	center := image.Point{100, 100}
	radius := 40
	for y := center.Y - radius; y <= center.Y+radius; y++ {
		for x := center.X - radius; x <= center.X+radius; x++ {
			dx := x - center.X
			dy := y - center.Y
			if dx*dx+dy*dy <= radius*radius {
				img.Set(x, y, color.RGBA{B: 255, A: 255})
			}
		}
	}
	// Create temp file
	tmpDir := t.TempDir()
	fpath := filepath.Join(tmpDir, "test-image.png")
	f, err := os.Create(fpath)
	if err != nil {
		t.Fatalf("Error creating temp file: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("Error encoding PNG: %v", err)
	}
	return fpath
}

func TestWriteToPng(t *testing.T) {
	// Create test image
	srcPath := createTestImage(t)
	dstPath := filepath.Join(filepath.Dir(srcPath), "output.png")
	// dstPath := "test.png"
	// Create test metadata
	metadata := &models.CharCardSpec{
		Description: "Test image containing a red square and blue circle on white background",
	}
	// Embed metadata
	if err := WriteToPng(metadata, srcPath, dstPath); err != nil {
		t.Fatalf("WriteToPng failed: %v", err)
	}
	// Verify output file exists
	if _, err := os.Stat(dstPath); os.IsNotExist(err) {
		t.Fatalf("Output file not created: %v", err)
	}
	// Read and verify metadata
	t.Run("VerifyMetadata", func(t *testing.T) {
		data, err := os.ReadFile(dstPath)
		if err != nil {
			t.Fatalf("Error reading output file: %v", err)
		}
		// Verify PNG header
		if string(data[:8]) != pngHeader {
			t.Errorf("Invalid PNG header")
		}
		// Extract metadata
		embedded := extractMetadata(t, data)
		if embedded.Description != metadata.Description {
			t.Errorf("Metadata mismatch\nWant: %q\nGot:  %q",
				metadata.Description, embedded.Description)
		}
	})
	// Optional: Add cleanup if needed
	// t.Cleanup(func() {
	// 	os.Remove(dstPath)
	// })
}

// Helper to extract embedded metadata from PNG bytes
func extractMetadata(t *testing.T, data []byte) *models.CharCardSpec {
	r := bytes.NewReader(data[8:]) // Skip PNG header
	for {
		var length uint32
		if err := binary.Read(r, binary.BigEndian, &length); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("Error reading chunk length: %v", err)
		}
		chunkType := make([]byte, 4)
		if _, err := r.Read(chunkType); err != nil {
			t.Fatalf("Error reading chunk type: %v", err)
		}
		// Read chunk data
		chunkData := make([]byte, length)
		if _, err := r.Read(chunkData); err != nil {
			t.Fatalf("Error reading chunk data: %v", err)
		}
		// Read and discard CRC
		if _, err := r.Read(make([]byte, 4)); err != nil {
			t.Fatalf("Error reading CRC: %v", err)
		}
		if string(chunkType) == embType {
			parts := bytes.SplitN(chunkData, []byte{0}, 2)
			if len(parts) != 2 {
				t.Fatalf("Invalid tEXt chunk format")
			}
			decoded, err := base64.StdEncoding.DecodeString(string(parts[1]))
			if err != nil {
				t.Fatalf("Base64 decode error: %v", err)
			}
			var result models.CharCardSpec
			if err := json.Unmarshal(decoded, &result); err != nil {
				t.Fatalf("JSON unmarshal error: %v", err)
			}
			return &result
		}
	}
	t.Fatal("Metadata not found in PNG")
	return nil
}

func readTextChunk(t *testing.T, r io.ReadSeeker) *models.CharCardSpec {
	var length uint32
	binary.Read(r, binary.BigEndian, &length)
	chunkType := make([]byte, 4)
	r.Read(chunkType)
	data := make([]byte, length)
	r.Read(data)
	// Read CRC (but skip validation for test purposes)
	crc := make([]byte, 4)
	r.Read(crc)
	parts := bytes.SplitN(data, []byte{0}, 2) // Split key-value pair
	if len(parts) != 2 {
		t.Fatalf("Invalid tEXt chunk format")
	}
	// key := string(parts[0])
	value := parts[1]
	decoded, err := base64.StdEncoding.DecodeString(string(value))
	if err != nil {
		t.Fatalf("Base64 decode error: %v; value: %s", err, string(value))
	}
	var result models.CharCardSpec
	if err := json.Unmarshal(decoded, &result); err != nil {
		t.Fatalf("JSON unmarshal error: %v", err)
	}
	return &result
}

// writeJSONCard writes a card file whose recorded "filepath" is the relative
// path a card created in the checkout carries ("sysprompts/foo.json").
func writeJSONCard(t *testing.T, dir, name string, recorded string) string {
	t.Helper()
	card := models.CharCard{
		Role:       "Test Char",
		SysPrompt:  "You are {{char}} talking to {{user}}.",
		FirstMsg:   "Hi {{user}}!",
		FilePath:   recorded,
		Characters: []string{"Test Char", "user"},
	}
	data, err := json.MarshalIndent(card, "", "  ")
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	fpath := filepath.Join(dir, name)
	if err := os.WriteFile(fpath, data, 0o644); err != nil {
		t.Fatalf("write card: %v", err)
	}
	return fpath
}

// TestReadCardJsonUsesReadPathNotRecorded covers the card_path landmine: a card
// loaded from SysDir must point at the file it was actually read from, not at
// the relative "filepath" stored inside it, which resolves against the process
// CWD and breaks rewrite/reload/image once gf-lt runs from another directory.
func TestReadCardJsonUsesReadPathNotRecorded(t *testing.T) {
	dir := t.TempDir()
	fpath := writeJSONCard(t, dir, "foo.json", "sysprompts/foo.json")

	got, err := ReadCardJson(fpath, "user")
	if err != nil {
		t.Fatalf("ReadCardJson: %v", err)
	}
	if got.FilePath != fpath {
		t.Errorf("FilePath = %q, want the path read from (%q)", got.FilePath, fpath)
	}
	if !filepath.IsAbs(got.FilePath) {
		t.Errorf("FilePath = %q, want absolute", got.FilePath)
	}
	// Placeholders are still substituted in the in-memory prompt.
	if got.SysPrompt != "You are Test Char talking to user." {
		t.Errorf("SysPrompt = %q", got.SysPrompt)
	}
}

// TestReadCardJsonKeepsIDStable covers the other half of the same trade-off:
// chats reference cards by ID, and IDs were derived from the recorded path, so
// the derivation must not change when FilePath is corrected.
func TestReadCardJsonKeepsIDStable(t *testing.T) {
	dir := t.TempDir()
	fpath := writeJSONCard(t, dir, "foo.json", "sysprompts/foo.json")

	got, err := ReadCardJson(fpath, "user")
	if err != nil {
		t.Fatalf("ReadCardJson: %v", err)
	}
	want := models.ComputeCardID("Test Char", "sysprompts/foo.json")
	if got.ID != want {
		t.Errorf("ID = %q, want %q (computed from the recorded path)", got.ID, want)
	}
	// A card without a recorded path falls back to the file it came from.
	other := writeJSONCard(t, dir, "bar.json", "")
	got2, err := ReadCardJson(other, "user")
	if err != nil {
		t.Fatalf("ReadCardJson: %v", err)
	}
	if want := models.ComputeCardID("Test Char", other); got2.ID != want {
		t.Errorf("ID = %q, want %q (computed from the read path)", got2.ID, want)
	}
}

// TestReadCardFilePicksReaderByExtension: a JSON card must not be handed to the
// PNG reader first (that logged "not png" for every JSON card on reload).
func TestReadCardFilePicksReaderByExtension(t *testing.T) {
	dir := t.TempDir()
	fpath := writeJSONCard(t, dir, "foo.json", "sysprompts/foo.json")
	got, err := ReadCardFile(fpath, "user")
	if err != nil {
		t.Fatalf("ReadCardFile(json): %v", err)
	}
	if got.Role != "Test Char" {
		t.Errorf("Role = %q", got.Role)
	}
	// Upper-case extension too.
	upper := writeJSONCard(t, dir, "bar.JSON", "")
	if _, err := ReadCardFile(upper, "user"); err != nil {
		t.Errorf("ReadCardFile(.JSON): %v", err)
	}
}
