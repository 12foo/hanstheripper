package lang

import (
	"reflect"
	"testing"
)

func TestCanonical(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"eng", "eng"},
		{"ENG", "eng"},
		{" ger ", "ger"},
		{"deu", "ger"},
		{"DEU", "ger"},
		{"fre", "fre"},
		{"fra", "fre"},
		{"nld", "dut"},
		{"", ""},
		{"und", "und"},
	}
	for _, tt := range tests {
		if got := Canonical(tt.in); got != tt.want {
			t.Errorf("Canonical(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestCanonicalAll(t *testing.T) {
	got := CanonicalAll([]string{"eng", "deu", "ger", "", "FRA", "fra", "fre"})
	want := []string{"eng", "ger", "fre"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CanonicalAll = %v, want %v", got, want)
	}
}
