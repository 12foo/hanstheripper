package mapping

import (
	"testing"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
)

func audioTargets() []config.AudioTarget {
	return []config.AudioTarget{
		{Codec: "aac", Channels: 2, Bitrate: "192k", Title: "Stereo"},
		{Codec: "ac3", Channels: 6, Bitrate: "640k", Default: true, Title: "5.1"},
	}
}

func audioMedia(tracks ...domain.Track) domain.Media {
	media := domain.Media{Tracks: []domain.Track{{Kind: domain.TrackVideo, Codec: "h264", Width: 1920, Height: 1080}}}
	for _, track := range tracks {
		track.Kind = domain.TrackAudio
		media.Tracks = append(media.Tracks, track)
	}
	return media
}

func TestAudioPicksTheNativeMixForEachTarget(t *testing.T) {
	media := audioMedia(
		domain.Track{Language: "ger", Channels: 6, Codec: "ac3"},
		domain.Track{Language: "eng", Channels: 6, Codec: "dts"},
		domain.Track{Language: "eng", Channels: 2, Codec: "ac3"},
	)

	tracks, warnings, err := Audio(media, []string{"eng"}, audioTargets())
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %+v", warnings)
	}
	if len(tracks) != 2 {
		t.Fatalf("got %d tracks, want 2", len(tracks))
	}

	stereo, surround := tracks[0], tracks[1]
	if stereo.Codec != "aac" || stereo.Channels != 2 || stereo.Default {
		t.Errorf("stereo track = %+v", stereo)
	}
	// The stereo target takes the native 2.0 track, which is the third audio
	// track of the input, and the surround target takes the 5.1 track.
	if stereo.Source != 2 || surround.Source != 1 {
		t.Errorf("sources = %d and %d, want 2 (2.0) and 1 (5.1)", stereo.Source, surround.Source)
	}
	if surround.Codec != "ac3" || surround.Channels != 6 || !surround.Default {
		t.Errorf("surround track = %+v", surround)
	}
	if stereo.Language != "eng" || surround.Language != "eng" {
		t.Errorf("languages = %q and %q", stereo.Language, surround.Language)
	}
}

func TestAudioDownmixesTheWidestTrack(t *testing.T) {
	media := audioMedia(
		domain.Track{Language: "eng", Channels: 2, Codec: "ac3"},
		domain.Track{Language: "eng", Channels: 8, Codec: "truehd", Lossless: true},
	)

	tracks, warnings, err := Audio(media, []string{"eng"}, []config.AudioTarget{
		{Codec: "aac", Channels: 6, Bitrate: "320k", Default: true, Title: "5.1"},
	})
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("downmixing a wider source warned: %+v", warnings)
	}
	if len(tracks) != 1 || tracks[0].Source != 1 || tracks[0].Channels != 6 {
		t.Errorf("tracks = %+v, want the 8-channel source downmixed to 6", tracks)
	}
}

func TestAudioKeepsTheSourceLayoutWhenTheTargetAsksForMore(t *testing.T) {
	media := audioMedia(domain.Track{Language: "eng", Channels: 1, Codec: "ac3"})

	tracks, warnings, err := Audio(media, []string{"eng"}, audioTargets())
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 2 {
		t.Fatalf("got %d tracks, want 2", len(tracks))
	}
	for _, track := range tracks {
		if track.Channels != 1 {
			t.Errorf("track %+v invents channels", track)
		}
	}
	if len(warnings) != 2 {
		t.Fatalf("got %d warnings, want one per target: %+v", len(warnings), warnings)
	}
	if warnings[0].Title != "eng" {
		t.Errorf("warning title = %q, want the language", warnings[0].Title)
	}
}

func TestAudioPrefersTheLosslessTie(t *testing.T) {
	media := audioMedia(
		domain.Track{Language: "eng", Channels: 8, Codec: "truehd", Lossless: true},
		domain.Track{Language: "eng", Channels: 8, Codec: "dts", Lossless: true},
		domain.Track{Language: "eng", Channels: 8, Codec: "ac3"},
	)

	tracks, _, err := Audio(media, []string{"eng"}, []config.AudioTarget{
		{Codec: "ac3", Channels: 8, Bitrate: "640k", Default: true},
	})
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 1 || tracks[0].Source != 0 {
		t.Errorf("tracks = %+v, want the first lossless source", tracks)
	}
}

func TestAudioProducesEveryLanguageInTheConfiguredOrder(t *testing.T) {
	media := audioMedia(
		domain.Track{Language: "ger", Channels: 6, Codec: "dts"},
		domain.Track{Language: "eng", Channels: 6, Codec: "ac3"},
	)

	tracks, _, err := Audio(media, []string{"eng", "ger"}, audioTargets())
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 4 {
		t.Fatalf("got %d tracks, want 2 languages times 2 targets", len(tracks))
	}
	for i, want := range []string{"eng", "eng", "ger", "ger"} {
		if tracks[i].Language != want {
			t.Errorf("track %d is %q, want %q", i, tracks[i].Language, want)
		}
	}
	if tracks[0].Codec != "aac" || tracks[1].Codec != "ac3" {
		t.Errorf("targets are not in configuration order: %+v", tracks)
	}
}

func TestAudioMarksOnlyThePreferredLanguageAsDefault(t *testing.T) {
	media := audioMedia(
		domain.Track{Language: "ger", Channels: 6, Codec: "dts"},
		domain.Track{Language: "eng", Channels: 6, Codec: "ac3"},
	)

	tracks, _, err := Audio(media, []string{"eng", "ger"}, audioTargets())
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 4 {
		t.Fatalf("got %d tracks, want 2 languages times 2 targets", len(tracks))
	}

	// The default target is the AC-3 5.1 target, so the one default track is
	// the second track of the preferred language, eng.
	defaults := 0
	for i, track := range tracks {
		if track.Default {
			defaults++
		}
		if want := i == 1; track.Default != want {
			t.Errorf("track %d (%s %s) default = %v, want %v",
				i, track.Language, track.Codec, track.Default, want)
		}
	}
	if defaults != 1 {
		t.Errorf("got %d default tracks, want exactly one", defaults)
	}
}

func TestAudioGivesTheDefaultToTheNextLanguageWhenThePreferredOneIsMissing(t *testing.T) {
	media := audioMedia(domain.Track{Language: "ger", Channels: 6, Codec: "ac3"})

	tracks, _, err := Audio(media, []string{"eng", "ger"}, audioTargets())
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 2 {
		t.Fatalf("got %d tracks, want the two ger targets", len(tracks))
	}
	for i, track := range tracks {
		if want := i == 1; track.Default != want {
			t.Errorf("track %d (%s) default = %v, want %v", i, track.Codec, track.Default, want)
		}
	}
}

func TestAudioMatchesTheCanonicalLanguageCode(t *testing.T) {
	// A disc may report the terminology variant, while the configuration is
	// canonicalized to the bibliographic one.
	media := audioMedia(domain.Track{Language: "deu", Channels: 2, Codec: "ac3"})

	tracks, _, err := Audio(media, []string{"ger"}, []config.AudioTarget{
		{Codec: "aac", Channels: 2, Bitrate: "192k", Default: true},
	})
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 1 || tracks[0].Language != "ger" {
		t.Errorf("tracks = %+v, want one ger track", tracks)
	}
}

func TestAudioWarnsAboutALanguageTheDiscDoesNotCarry(t *testing.T) {
	media := audioMedia(
		domain.Track{Language: "eng", Channels: 2, Codec: "ac3"},
		domain.Track{Language: "eng", Channels: 6, Codec: "ac3"},
	)

	tracks, warnings, err := Audio(media, []string{"eng", "ger"}, audioTargets())
	if err != nil {
		t.Fatalf("Audio: %v", err)
	}
	if len(tracks) != 2 {
		t.Errorf("got %d tracks, want only the two eng targets", len(tracks))
	}
	if len(warnings) != 1 || warnings[0].Title != "ger" {
		t.Errorf("warnings = %+v, want one about ger", warnings)
	}
}

func TestAudioFailsWithoutAnyProducibleTrack(t *testing.T) {
	media := audioMedia(domain.Track{Language: "fre", Channels: 2, Codec: "ac3"})

	if _, _, err := Audio(media, []string{"eng"}, audioTargets()); err == nil {
		t.Fatal("Audio produced no track and reported no error")
	}
	if _, _, err := Audio(domain.Media{}, []string{"eng"}, nil); err == nil {
		t.Fatal("Audio accepted an empty target list")
	}
	if _, _, err := Audio(media, nil, audioTargets()); err == nil {
		t.Fatal("Audio accepted an empty language list")
	}
}
