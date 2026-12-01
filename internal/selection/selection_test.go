package selection

import (
	"strings"
	"testing"

	"hanstheripper/internal/domain"
)

func track(kind domain.TrackKind, language string, forced bool) domain.Track {
	return domain.Track{Kind: kind, Language: language, Forced: forced}
}

func TestString(t *testing.T) {
	tests := []struct {
		name     string
		audio    []string
		subtitle []string
		want     string
	}{
		{
			name:     "two languages for both kinds",
			audio:    []string{"eng", "ger"},
			subtitle: []string{"eng", "ger"},
			want: "+sel:all," +
				"-sel:audio&!(eng|ger)&!(nolang),+sel:audio&(nolang)," +
				"-sel:sub&!(forced)&!(eng|ger)&!(nolang),+sel:sub&(forced),+sel:sub&(nolang)",
		},
		{
			name:     "terminology codes are canonicalized",
			audio:    []string{"deu"},
			subtitle: []string{"fra"},
			want: "+sel:all," +
				"-sel:audio&!(ger)&!(nolang),+sel:audio&(nolang)," +
				"-sel:sub&!(forced)&!(fre)&!(nolang),+sel:sub&(forced),+sel:sub&(nolang)",
		},
		{
			name:     "no subtitle languages keeps forced and untagged only",
			audio:    []string{"eng"},
			subtitle: nil,
			want: "+sel:all," +
				"-sel:audio&!(eng)&!(nolang),+sel:audio&(nolang)," +
				"-sel:sub&!(forced)&!(nolang),+sel:sub&(forced),+sel:sub&(nolang)",
		},
		{
			name:     "no audio languages removes every tagged audio track",
			audio:    nil,
			subtitle: []string{"eng"},
			want: "+sel:all," +
				"-sel:audio&!(nolang),+sel:audio&(nolang)," +
				"-sel:sub&!(forced)&!(eng)&!(nolang),+sel:sub&(forced),+sel:sub&(nolang)",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := New(test.audio, test.subtitle).String()
			if got != test.want {
				t.Errorf("String()\n got %s\nwant %s", got, test.want)
			}
		})
	}
}

func TestKeeps(t *testing.T) {
	rule := New([]string{"eng", "ger"}, []string{"eng"})

	tests := []struct {
		name  string
		track domain.Track
		want  bool
	}{
		{"video is always kept", track(domain.TrackVideo, "", false), true},
		{"preferred audio is kept", track(domain.TrackAudio, "ger", false), true},
		{"terminology code matches", track(domain.TrackAudio, "deu", false), true},
		{"other audio is dropped", track(domain.TrackAudio, "fre", false), false},
		{"untagged audio is kept", track(domain.TrackAudio, "", false), true},
		{"und is a language, not untagged", track(domain.TrackAudio, "und", false), false},
		{"commentary in a preferred language is kept", track(domain.TrackAudio, "eng", false), true},
		{"preferred subtitle is kept", track(domain.TrackSubtitle, "eng", false), true},
		{"other subtitle is dropped", track(domain.TrackSubtitle, "ger", false), false},
		{"forced subtitle of any language is kept", track(domain.TrackSubtitle, "jpn", true), true},
		{"forced subtitle without a language is kept", track(domain.TrackSubtitle, "", true), true},
		{"untagged subtitle is kept", track(domain.TrackSubtitle, "", false), true},
		{"unknown kind is kept", track(domain.TrackKind("menu"), "fre", false), true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := rule.Keeps(test.track); got != test.want {
				t.Errorf("Keeps(%v %q forced=%v) = %v, want %v",
					test.track.Kind, test.track.Language, test.track.Forced, got, test.want)
			}
		})
	}
}

// TestStringAgreesWithKeeps is the reason both answers live in this package:
// the clauses the string removes must be exactly the tracks that Keeps reports
// as dropped. The check works on the clause text rather than by running
// MakeMKV, so it can only confirm the shape; the fixed expected strings above
// pin that shape down.
func TestStringAgreesWithKeeps(t *testing.T) {
	rule := New([]string{"eng"}, []string{"ger"})
	text := rule.String()

	for _, clause := range strings.Split(text, ",") {
		if !strings.HasPrefix(clause, "-sel:") {
			continue
		}
		// A removal clause must name the protection it respects, so that
		// nothing it removes is a track Keeps would keep.
		if strings.Contains(clause, "audio") && !strings.Contains(clause, "!(nolang)") {
			t.Errorf("audio removal clause %q does not respect untagged tracks", clause)
		}
		if strings.Contains(clause, "sub") && !strings.Contains(clause, "!(forced)") {
			t.Errorf("subtitle removal clause %q does not respect forced subtitles", clause)
		}
	}
}
