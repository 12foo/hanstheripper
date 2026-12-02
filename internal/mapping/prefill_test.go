package mapping

import (
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

func title(name string, minutes float64, segments ...string) domain.TitleInfo {
	return domain.TitleInfo{
		SourceFileName: name,
		Duration:       time.Duration(minutes * float64(time.Minute)),
		SegmentMap:     segments,
	}
}

// angledTitle is a title with the angle MakeMKV reports for one copy of a
// multi-angle program.
func angledTitle(name string, minutes float64, angle int, segments ...string) domain.TitleInfo {
	info := title(name, minutes, segments...)
	info.Angle = angle
	return info
}

func roles(decision Decision) map[string]string {
	got := make(map[string]string, len(decision.Titles))
	for _, title := range decision.Titles {
		switch title.Role {
		case domain.RoleEpisode:
			got[title.SourceFileName] = "episode " + itoa(title.Episode)
		default:
			got[title.SourceFileName] = string(title.Role)
		}
	}
	return got
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

func TestPrefillMovie(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 4, "1"),
		title("C2", 96, "2"),
		title("C3", 12, "3"),
	}}

	decision := Prefill(disc, domain.KindMovie, testConfig(), 0)

	if decision.Kind != domain.KindMovie {
		t.Errorf("kind = %q, want movie", decision.Kind)
	}
	got := roles(decision)
	if got["C2"] != "main" {
		t.Errorf("C2 = %q, want the main feature", got["C2"])
	}
	if got["C1"] != "ignore" || got["C3"] != "ignore" {
		t.Errorf("roles = %v, want C1 and C3 ignored", got)
	}
}

func TestPrefillMovieTieGoesToTheFirstSourceName(t *testing.T) {
	// Titles arrive in MakeMKV's order, which is not stable across runs. The
	// suggestion must not change between two scans of the same disc.
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C9", 90, "1"),
		title("C2", 90, "2"),
	}}

	decision := Prefill(disc, domain.KindMovie, testConfig(), 0)
	if got := roles(decision); got["C2"] != "main" {
		t.Errorf("roles = %v, want C2 to be the main feature", got)
	}
}

func TestPrefillTV(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C4", 90, "1", "2"),       // play-all of C1 and C3
		title("C2", 45, "1"),            // duplicate of C1, later in source order
		title("C1", 45, "1"),            // episode
		title("C3", 45, "2"),            // episode
		title("C5", 3, "1"),             // under the minimum title length
		title("C6", 135, "1", "2", "3"), // play-all of C1 and C3
	}}

	decision := Prefill(disc, domain.KindTV, testConfig(), 0)

	if decision.Kind != domain.KindTV {
		t.Errorf("kind = %q, want tv", decision.Kind)
	}
	if decision.Season != 1 {
		t.Errorf("season = %d, want 1", decision.Season)
	}

	want := map[string]string{
		"C1": "episode 1",
		"C3": "episode 2",
		"C2": "ignore",
		"C4": "ignore",
		"C5": "ignore",
		"C6": "ignore",
	}
	got := roles(decision)
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

// TestPrefillTVKeepsEpisodesThatShareCellNumbers covers a DVD whose episodes
// are separate title sets, so every episode reports the same cell numbers and
// one of them is missing the last cell. The exact play-all test cannot match
// the play-all across title sets, so the superset and duplicate fallbacks must
// not mistake the episodes for a play-all or for copies of each other.
func TestPrefillTVKeepsEpisodesThatShareCellNumbers(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 95.67, "1", "2", "4-6", "7", "9", "10", "11", "13-15", "16", "18",
			"19", "20", "22-24", "25", "27", "28", "29", "31-33", "34", "36"),
		title("D1", 23.87, "1", "2", "4-6", "7", "9", "10"),
		title("D2", 23.68, "1", "2", "4-6", "7", "9", "10"),
		title("D3", 24.07, "1", "2", "4-6", "7", "9", "10"),
		title("D4", 24.05, "1", "2", "4-6", "7", "9"),
	}}

	got := roles(Prefill(disc, domain.KindTV, testConfig(), 0))
	want := map[string]string{
		"D1": "episode 1",
		"D2": "episode 2",
		"D3": "episode 3",
		"D4": "episode 4",
		"C1": "ignore",
	}
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

// TestPrefillTVDropsARealDuplicate covers the other side of the duplicate
// rule: two titles with the same segments and the same duration are one copy
// of the same content, and only the first is kept.
func TestPrefillTVDropsARealDuplicate(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 45, "1", "2"),
		title("C2", 45, "1", "2"),
		title("C3", 44, "3"),
	}}

	got := roles(Prefill(disc, domain.KindTV, testConfig(), 0))
	want := map[string]string{
		"C1": "episode 1",
		"C3": "episode 2",
		"C2": "ignore",
	}
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

// TestPrefillTVUsesThePlayAllOrder covers what the play-all is for: the source
// file name order of the episodes is not the order the disc plays them in, and
// the titles the play-all does not contain are extras rather than episodes.
func TestPrefillTVUsesThePlayAllOrder(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 20, "3", "4"),
		title("C2", 21, "1", "2"),
		title("C9", 41, "1", "2", "3", "4"),
		title("EX1", 45, "7", "8"),
	}}

	got := roles(Prefill(disc, domain.KindTV, testConfig(), 0))
	want := map[string]string{
		"C2":  "episode 1",
		"C1":  "episode 2",
		"C9":  "ignore",
		"EX1": "ignore",
	}
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

// TestPrefillTVIgnoresTheSecondAngle covers the suggestion the operator sees
// on a two-angle disc: the first angle becomes the episode list, in the order
// the first angle's play-all plays it, and the other copies are extras.
func TestPrefillTVIgnoresTheSecondAngle(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		angledTitle("C1#1", 40, 1, "1", "2", "3", "4"),
		angledTitle("C1#2", 40, 2, "1", "2", "3", "4"),
		angledTitle("D1#1", 20, 1, "1", "2"),
		angledTitle("D1#2", 20, 2, "1", "2"),
		angledTitle("D2#1", 20, 1, "3", "4"),
		angledTitle("D2#2", 20, 2, "3", "4"),
	}}

	got := roles(Prefill(disc, domain.KindTV, testConfig(), 0))
	want := map[string]string{
		"D1#1": "episode 1",
		"D2#1": "episode 2",
		"C1#1": "ignore",
		"C1#2": "ignore",
		"D1#2": "ignore",
		"D2#2": "ignore",
	}
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

// TestPrefillTVUsesTheChosenAngle covers the angle switch in the review form:
// the operator asks for the second angle and the episode list comes from that
// copy, while the first angle's titles are suggested as ignored.
func TestPrefillTVUsesTheChosenAngle(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		angledTitle("C1#1", 40, 1, "1", "2", "3", "4"),
		angledTitle("C1#2", 40, 2, "1", "2", "3", "4"),
		angledTitle("D1#1", 20, 1, "1", "2"),
		angledTitle("D1#2", 20, 2, "1", "2"),
		angledTitle("D2#1", 20, 1, "3", "4"),
		angledTitle("D2#2", 20, 2, "3", "4"),
	}}

	got := roles(Prefill(disc, domain.KindTV, testConfig(), 2))
	want := map[string]string{
		"D1#2": "episode 1",
		"D2#2": "episode 2",
		"C1#1": "ignore",
		"C1#2": "ignore",
		"D1#1": "ignore",
		"D2#1": "ignore",
	}
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

// TestPrefillTVWithoutSegmentMaps covers a report that carries no segment maps:
// every long enough title becomes an episode in source name order, and no
// title is discarded as a play-all or a duplicate.
func TestPrefillTVWithoutSegmentMaps(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C3", 45),
		title("C1", 44),
		title("C2", 46),
	}}

	got := roles(Prefill(disc, domain.KindTV, testConfig(), 0))
	want := map[string]string{"C1": "episode 1", "C2": "episode 2", "C3": "episode 3"}
	for name, role := range want {
		if got[name] != role {
			t.Errorf("%s = %q, want %q", name, got[name], role)
		}
	}
}

func TestPrefillTVMinimumLengthZeroKeepsEverything(t *testing.T) {
	cfg := testConfig()
	cfg.MinTitleSeconds = 0

	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 1, "1"),
		title("C2", 45, "2"),
	}}

	got := roles(Prefill(disc, domain.KindTV, cfg, 0))
	if got["C1"] != "episode 1" || got["C2"] != "episode 2" {
		t.Errorf("roles = %v, want both titles numbered", got)
	}
}

func TestPrefillEmptyDisc(t *testing.T) {
	for _, kind := range []domain.Kind{domain.KindMovie, domain.KindTV} {
		decision := Prefill(domain.DiscInfo{}, kind, testConfig(), 0)
		if len(decision.Titles) != 0 {
			t.Errorf("%s: got %d titles for an empty disc", kind, len(decision.Titles))
		}
		if decision.Kind != kind {
			t.Errorf("kind = %q, want %q", decision.Kind, kind)
		}
	}
}

func TestStreamSelection(t *testing.T) {
	cfg := testConfig()
	cfg.AudioLangs = []string{"eng", "ger"}

	tests := []struct {
		name       string
		tracks     []domain.Track
		wantKept   []bool
		wantReason domain.NeedsReason
	}{
		{
			name: "preferred languages are kept, others dropped",
			tracks: []domain.Track{
				{Kind: domain.TrackVideo, Codec: "V_MPEG2"},
				{Kind: domain.TrackAudio, Language: "ger", Channels: 2},
				{Kind: domain.TrackAudio, Language: "fre", Channels: 2},
				{Kind: domain.TrackSubtitle, Language: "ger"},
				{Kind: domain.TrackSubtitle, Language: "fre"},
				{Kind: domain.TrackSubtitle, Language: "fre", Forced: true},
			},
			wantKept:   []bool{true, true, false, true, false, true},
			wantReason: domain.ReasonNone,
		},
		{
			name: "a disc in another language keeps its untagged track",
			tracks: []domain.Track{
				{Kind: domain.TrackVideo},
				{Kind: domain.TrackAudio, Language: ""},
				{Kind: domain.TrackAudio, Language: "fre"},
			},
			wantKept:   []bool{true, true, false},
			wantReason: domain.ReasonNone,
		},
		{
			name: "a disc with no selectable audio needs a decision",
			tracks: []domain.Track{
				{Kind: domain.TrackVideo},
				{Kind: domain.TrackAudio, Language: "fre"},
				{Kind: domain.TrackAudio, Language: "ita"},
			},
			wantKept:   []bool{true, false, false},
			wantReason: domain.ReasonStreamSelection,
		},
		{
			name:       "a title without streams needs a decision",
			tracks:     nil,
			wantKept:   []bool{},
			wantReason: domain.ReasonStreamSelection,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			kept, reason, err := StreamSelection(test.tracks, cfg)
			if err != nil {
				t.Fatalf("StreamSelection: %v", err)
			}
			if reason != test.wantReason {
				t.Errorf("reason = %q, want %q", reason, test.wantReason)
			}
			if len(kept) != len(test.wantKept) {
				t.Fatalf("kept = %v, want %v", kept, test.wantKept)
			}
			for i := range kept {
				if kept[i] != test.wantKept[i] {
					t.Errorf("track %d kept = %v, want %v", i, kept[i], test.wantKept[i])
				}
			}
		})
	}
}
