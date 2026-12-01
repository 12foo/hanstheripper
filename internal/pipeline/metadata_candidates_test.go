package pipeline

import (
	"testing"

	"hanstheripper/internal/domain"
)

func TestParseCandidate(t *testing.T) {
	cases := []struct {
		label  string
		name   string
		year   int
		season int
		ok     bool
	}{
		{label: "The Matrix (1999)", name: "The Matrix", year: 1999, ok: true},
		{label: "2001: A Space Odyssey (1968)", name: "2001: A Space Odyssey", year: 1968, ok: true},
		{label: "1917 (2019)", name: "1917", year: 2019, ok: true},
		{label: "A Show Season 2 Disc 1", name: "A Show", season: 2, ok: true},
		{label: "Breaking Bad S2", name: "Breaking Bad", season: 2, ok: true},
		{label: "2. Staffel einer Serie", name: "einer Serie", season: 2, ok: true},
		{label: "The Matrix 1999", name: "The Matrix", year: 1999, ok: true},
		{label: "DVDVOLUME", ok: false},
		{label: "NEW", ok: false},
		{label: "2024-01-01", ok: false},
		{label: "1917", ok: false},
	}

	for _, test := range cases {
		got, ok := parseCandidate("label", test.label)
		if ok != test.ok {
			t.Errorf("%q: ok = %v, want %v", test.label, ok, test.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.Name != test.name || got.Year != test.year || got.Season != test.season {
			t.Errorf("%q: got name=%q year=%d season=%d, want name=%q year=%d season=%d",
				test.label, got.Name, got.Year, got.Season, test.name, test.year, test.season)
		}
	}
}

func TestMetadataCandidatesPreferTheDiscNameAndRemoveDuplicates(t *testing.T) {
	ident := discIdentity{
		format:   domain.FormatBluRay,
		discName: "The Matrix (1999)",
		label:    "The Matrix (1999)",
	}
	info := domain.DiscInfo{Name: "The Matrix (1999)"}

	candidates := metadataCandidates(ident, info)
	if len(candidates) != 1 {
		t.Fatalf("got %d candidates: %+v", len(candidates), candidates)
	}
	if candidates[0].Source != "disc name" {
		t.Errorf("source = %q, want the disc name first", candidates[0].Source)
	}
}
