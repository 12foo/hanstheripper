// Package selection turns the configured language lists into the MakeMKV
// selection rule and decides, track by track, what that rule keeps.
//
// The two answers come from one value on purpose. A rule string that says one
// thing while the pipeline believes another would produce a rip that does not
// match what the interface showed, and the operator never chooses single
// streams to correct it. Both the string and the per-track decision are
// therefore generated from the same lists.
//
// The policy is the one the design states: video and unknown stream kinds are
// always kept, audio is kept in the configured languages, subtitles are kept
// in the configured languages, untagged tracks of either kind are always
// kept, and forced subtitles are always kept regardless of language.
package selection

import (
	"fmt"
	"strings"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/lang"
)

// Rule is the selection policy for one disc. The zero value keeps only
// untagged tracks and forced subtitles.
type Rule struct {
	audio    []string
	subtitle []string
}

// New builds a Rule from the configured language lists. Codes are
// canonicalized to the ISO 639-2/B form that discs report, so "de" and "deu"
// in the configuration match a stream tagged "ger".
func New(audioLangs, subtitleLangs []string) Rule {
	return Rule{
		audio:    lang.CanonicalAll(audioLangs),
		subtitle: lang.CanonicalAll(subtitleLangs),
	}
}

// AudioLangs returns the canonicalized audio languages the rule keeps.
func (r Rule) AudioLangs() []string { return r.audio }

// SubtitleLangs returns the canonicalized subtitle languages the rule keeps.
func (r Rule) SubtitleLangs() []string { return r.subtitle }

// Keeps reports whether the rule keeps one track.
//
// MakeMKV reports an empty language for a stream that carries no language
// tag. Such a track counts as untagged and is kept, because a stream the disc
// did not label cannot be judged by its language.
func (r Rule) Keeps(track domain.Track) bool {
	switch track.Kind {
	case domain.TrackAudio:
		return r.keepsAudio(track)
	case domain.TrackSubtitle:
		return r.keepsSubtitle(track)
	default:
		// Video and anything the parser does not recognize: the rule starts
		// from "+sel:all" and no later clause removes these.
		return true
	}
}

func (r Rule) keepsAudio(track domain.Track) bool {
	if untagged(track.Language) {
		return true
	}
	return contains(r.audio, lang.Canonical(track.Language))
}

func (r Rule) keepsSubtitle(track domain.Track) bool {
	if track.Forced {
		return true
	}
	if untagged(track.Language) {
		return true
	}
	return contains(r.subtitle, lang.Canonical(track.Language))
}

// untagged reports whether a stream carries no language at all. "und" is a
// language that the disc set explicitly, so it is not untagged; a disc that
// tags its only audio as "und" therefore ends up in review, where the operator
// can decide whether to add that code to the language list.
func untagged(code string) bool { return strings.TrimSpace(code) == "" }

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// String returns the app_DefaultSelectionString value for this rule.
//
// The clauses select everything first and then remove what the policy does not
// want, with the protection clauses last. MakeMKV applies the clauses in
// order, so the last clause that matches a track decides it; removing before
// protecting is what keeps untagged tracks and forced subtitles. If MakeMKV
// turned out to apply them in the other order, the result would keep too much
// rather than too little, which is the direction the pipeline can tolerate.
func (r Rule) String() string {
	audio := "-sel:audio"
	if len(r.audio) > 0 {
		audio += fmt.Sprintf("&!%s", anyOf(r.audio))
	}
	audio += "&!(nolang)"

	clauses := []string{"+sel:all", audio, "+sel:audio&(nolang)"}

	subtitles := "-sel:sub&!(forced)"
	if len(r.subtitle) > 0 {
		subtitles += fmt.Sprintf("&!%s", anyOf(r.subtitle))
	}
	subtitles += "&!(nolang)"
	clauses = append(clauses, subtitles, "+sel:sub&(forced)", "+sel:sub&(nolang)")

	return strings.Join(clauses, ",")
}

// anyOf renders a language list as a MakeMKV match group, for example
// "(eng|ger)". The caller guards against an empty list, because "()" would
// match nothing and read as if the rule had a language list.
func anyOf(langs []string) string {
	return "(" + strings.Join(langs, "|") + ")"
}
