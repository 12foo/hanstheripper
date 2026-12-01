package config

import "testing"

func TestStoreReplacesTheConfiguration(t *testing.T) {
	first := Default()
	first.TMDBAPIKey = "first"
	store := NewStore(first)

	if got := store.Current().TMDBAPIKey; got != "first" {
		t.Fatalf("Current key = %q, want first", got)
	}

	second := first
	second.TMDBAPIKey = "second"
	store.Set(second)

	if got := store.Current().TMDBAPIKey; got != "second" {
		t.Fatalf("Current key = %q, want second", got)
	}
}
