package mcp

import "testing"

// generateArgsSchema mirrors what the MCP go-sdk derives from imgen_mcp's
// GenerateArgs struct (string prompt, string size, float cfg_scale, string
// lora, float lora_weight).
var generateArgsSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"prompt":      map[string]any{"type": "string"},
		"size":        map[string]any{"type": "string"},
		"cfg_scale":   map[string]any{"type": "number"},
		"lora":        map[string]any{"type": "string"},
		"lora_weight": map[string]any{"type": "number"},
	},
	"required": []any{"prompt"},
}

var annotateArgsSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"input_path": map[string]any{"type": "string"},
		"boxes": map[string]any{
			"type": "array",
			"items": map[string]any{"type": "object", "properties": map[string]any{
				"min_x": map[string]any{"type": "integer"},
			}},
		},
	},
	"required": []any{"input_path", "boxes"},
}

func TestRetypeMCPArgsNumbers(t *testing.T) {
	args := map[string]string{
		"prompt":      "a cat",
		"cfg_scale":   "1.5",
		"lora_weight": "0.8",
	}
	got := retypeMCPArgs(generateArgsSchema, args, testLogger())
	if got["cfg_scale"] != 1.5 {
		t.Errorf("expected cfg_scale to be float64 1.5, got %#v", got["cfg_scale"])
	}
	if _, ok := got["cfg_scale"].(float64); !ok {
		t.Fatalf("cfg_scale should be numeric, got %T", got["cfg_scale"])
	}
	if got["lora_weight"] != 0.8 {
		t.Errorf("expected lora_weight 0.8, got %#v", got["lora_weight"])
	}
	if got["prompt"] != "a cat" {
		t.Errorf("prompt should stay a string, got %#v", got["prompt"])
	}
}

func TestRetypeMCPArgsEmptyNonStringDropped(t *testing.T) {
	args := map[string]string{"prompt": "a cat", "cfg_scale": "", "lora_weight": ""}
	got := retypeMCPArgs(generateArgsSchema, args, testLogger())
	if _, ok := got["cfg_scale"]; ok {
		t.Errorf("empty cfg_scale should be dropped, got %#v", got["cfg_scale"])
	}
}

func TestRetypeMCPArgsNoSchemaKeepsStrings(t *testing.T) {
	got := retypeMCPArgs(nil, map[string]string{"prompt": "1.5"}, testLogger())
	if got["prompt"] != "1.5" {
		t.Errorf("without schema everything stays a string, got %#v", got["prompt"])
	}
}

func TestRetypeMCPArgsArray(t *testing.T) {
	// Result of the bot.go json.Marshal fix for array args.
	args := map[string]string{
		"input_path": "img.png",
		"boxes":      `[{"min_x":1,"min_y":2,"max_x":3,"max_y":4,"label":"a"}]`,
	}
	got := retypeMCPArgs(annotateArgsSchema, args, testLogger())
	arr, ok := got["boxes"].([]any)
	if !ok {
		t.Fatalf("boxes should be []any, got %T", got["boxes"])
	}
	if len(arr) != 1 {
		t.Fatalf("expected 1 box, got %d", len(arr))
	}
	box := arr[0].(map[string]any)
	if box["min_x"] != float64(1) { // json.Unmarshal yields float64
		t.Errorf("expected min_x 1, got %#v", box["min_x"])
	}
}

func TestRetypeMCPArgsBrokenArrayKeepsString(t *testing.T) {
	args := map[string]string{
		"input_path": "img.png",
		// Go %v dump from the old flatten code — not JSON
		"boxes": `[{min_x:0 min_y:0 max_x:10 max_y:10}]`,
	}
	got := retypeMCPArgs(annotateArgsSchema, args, testLogger())
	if _, ok := got["boxes"].(string); !ok {
		t.Errorf("unparseable boxes should stay a string, got %T", got["boxes"])
	}
}
