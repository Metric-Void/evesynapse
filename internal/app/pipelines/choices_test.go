package pipelines

import (
	"testing"
)

func TestParseSaveChoicesAcceptsBuyAndMakeValues(t *testing.T) {
	choices, err := parseSaveChoices([]string{
		"92002:buy",
		"92003:make:blueprint:91003",
		"92004:make:reaction:91004",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(choices) != 3 {
		t.Fatalf("choices = %+v", choices)
	}
	if choices[0].ProductID != 92002 || choices[0].Route != nil {
		t.Fatalf("buy choice = %+v", choices[0])
	}
	for i, want := range []struct {
		product, recipe int64
		kind            string
	}{
		{92003, 91003, "blueprint"},
		{92004, 91004, "reaction"},
	} {
		choice := choices[i+1]
		if choice.ProductID != want.product || choice.Route == nil ||
			choice.Route.ProductID != want.product || choice.Route.Kind != want.kind ||
			choice.Route.RecipeID != want.recipe {
			t.Fatalf("make choice %d = %+v", i, choice)
		}
	}
}

func TestParseSaveChoicesRejectsMalformedAndDuplicateValues(t *testing.T) {
	bad := [][]string{
		nil,
		{},
		{""},
		{"0:buy"},
		{"abc:buy"},
		{"92002"},
		{"92002:hold"},
		{"92002:buy:extra"},
		{"92002:make"},
		{"92002:make:blueprint"},
		{"92002:make:blueprint:0"},
		{"92002:make:blueprint:abc"},
		{"92002:make:formula:91002"},
		{"92002:make:blueprint:91002:extra"},
		{"92002:buy", "92002:buy"},
		{"92002:buy", "92002:make:blueprint:91002"},
	}
	for i, raw := range bad {
		if _, err := parseSaveChoices(raw); err == nil {
			t.Fatalf("case %d accepted: %q", i, raw)
		}
	}
	tooMany := make([]string, 2001)
	for i := range tooMany {
		tooMany[i] = "92002:buy"
	}
	if _, err := parseSaveChoices(tooMany); err == nil {
		t.Fatal("accepted more than MaxGrossNodes choices")
	}
}
