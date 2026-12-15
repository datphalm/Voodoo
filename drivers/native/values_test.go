package main

import (
	"errors"
	"math"
	"strings"
	"testing"

	sdk "voodoo/sdk/vdp/go"
)

func TestFixtureValues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"score", float64(math.MinInt32), "state -2147483648"},
		{"score", float64(math.MaxInt32), "state 2147483647"},
		{"paused", true, "pause 1"}, {"paused", false, "pause 0"},
		{"scale", 0.25, "scale 0.25"}, {"scale", float64(4), "scale 4"},
		{"scale", 1.125, "scale 1.125"},
	} {
		if got, err := command(tc.name, tc.value); err != nil || got != tc.want {
			t.Errorf("%s %v: %q, %v", tc.name, tc.value, got, err)
		}
	}
	d := new(native)
	for name, values := range map[string][]any{
		"score":   {math.NaN(), math.Inf(1), 2147483648.0, -2147483649.0, 1.5, "1", nil},
		"scale":   {math.NaN(), 0.249, 4.001, "1", nil},
		"paused":  {0.0, "false", nil},
		"missing": {true},
	} {
		for _, v := range values {
			if _, err := d.Write(nil, "fixture", name, v); !errors.Is(err, sdk.Invalid) || d.child != nil {
				t.Errorf("%s %v: %v", name, v, err)
			}
		}
	}
	if _, err := d.Write(nil, "other", "score", 1.0); !errors.Is(err, sdk.Invalid) || d.child != nil {
		t.Fatal(err)
	}
}

func TestScoreRecipeRoundTrip(t *testing.T) {
	for _, score := range []int{math.MinInt32, -1, 0, math.MaxInt32} {
		doc, err := exportRecipe(scoreSignature, score)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{doc, strings.ReplaceAll(doc, "\n", "\r\n")} {
			pattern, n, err := parseRecipe(text)
			if err != nil || pattern != scoreSignature || n != score {
				t.Fatal(n, err)
			}
		}
	}
	if _, err := exportRecipe("", 1); !errors.Is(err, sdk.Invalid) {
		t.Fatal(err)
	}
	for _, v := range []string{"", "-0", "+1", "01", "1.0", "1e2", " 1", "2147483648", "-2147483649", strings.Repeat("1", 1025)} {
		if _, _, err := parseRecipe(recipePrefix + v + recipeSuffix); !errors.Is(err, sdk.Invalid) {
			t.Errorf("accepted %q", v)
		}
	}
	doc, _ := exportRecipe(scoreSignature, 1)
	for _, text := range []string{doc + "\n", strings.Replace(doc, "schema = 3", "schema = 2", 1), strings.TrimSpace(doc)} {
		if _, _, err := parseRecipe(text); !errors.Is(err, sdk.Invalid) {
			t.Error("accepted modified recipe")
		}
	}
}
