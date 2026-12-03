package resources

import (
	"encoding/json"
	"testing"
)

func TestNormalizeOwnsNestedInput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rejected bool
	}{{"valid", false}, {"rejected", true}} {
		t.Run(tc.name, func(t *testing.T) {
			in := example()
			in.Items[0].Variants[0].Body = "<p>guide</p>"
			in.Items[0].Variants[0].Fields = []Field{{ID: "paper", Label: "Paper", Type: "select", Options: []string{"A4"}}}
			if tc.rejected {
				in.Items[0].Variants[0].Fields[0].Type = "incorrect"
			}
			before, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			result, err := Normalize(in)
			if (err != nil) != tc.rejected {
				t.Fatalf("unexpected validation result: %v", err)
			}
			if !tc.rejected {
				if result.Items[0].Selection != "all" {
					t.Fatalf("missing normalized default: %q", result.Items[0].Selection)
				}
				result.Items[0].Variants[0].Fields[0].Options[0] = "Letter"
			}
			after, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Errorf("Normalize changed the caller's resource selection, defaults, or nested options")
			}
		})
	}
}
