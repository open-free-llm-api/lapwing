package adapter

import "testing"

func TestSanitizeGeminiSchemaNormalizesNonObjectArrayItems(t *testing.T) {
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"tuple_field": map[string]interface{}{
				"type": "array",
				"items": []interface{}{
					map[string]interface{}{"type": "integer"},
					map[string]interface{}{"type": "string"},
				},
			},
			"bool_items_field": map[string]interface{}{
				"type":  "array",
				"items": false,
			},
		},
	}

	cleaned := cleanGeminiSchema(schema).(map[string]interface{})
	props := cleaned["properties"].(map[string]interface{})

	tupleItems, ok := props["tuple_field"].(map[string]interface{})["items"].(map[string]interface{})
	if !ok || tupleItems["type"] != "integer" {
		t.Fatalf("expected tuple array items normalized to object schema {type: integer}, got %#v", props["tuple_field"])
	}

	boolItems, ok := props["bool_items_field"].(map[string]interface{})["items"].(map[string]interface{})
	if !ok || boolItems["type"] != "string" {
		t.Fatalf("expected boolean items=false normalized to object schema {type: string}, got %#v", props["bool_items_field"])
	}
}
