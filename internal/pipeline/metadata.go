package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/mapping"
	"hanstheripper/internal/selection"
	"hanstheripper/internal/store"
)

// metadataCandidate is one reading of the disc name that can be searched for.
// The disc name and the volume label are candidates, never facts: a label is
// often generic, and even a specific one can name a box set rather than the
// work on this disc.
type metadataCandidate struct {
	Source string
	Name   string
	Year   int
	Season int
}

// metadataMatch is one resolved TMDB result together with the cached season
// that confirmed it. It exists only while the lookup runs; a show and its
// season are stored only after the mapping is written.
type metadataMatch struct {
	Kind     domain.Kind
	Title    string
	Year     int
	Season   int
	TMDBID   int
	TMDBJSON string
	Show     *domain.Show
	Episodes *domain.Season
}

var (
	// yearInBrackets and yearAtEnd are deliberately narrow. A four-digit
	// number at the start of a label is often part of the title ("2001: A
	// Space Odyssey", "1917") rather than a year, so only a bracketed year or
	// one at the end after a separator is treated as metadata.
	yearInBrackets = regexp.MustCompile(`[\(\[]\s*((?:18|19|20)\d{2})\s*[\)\]]`)
	yearAtEnd      = regexp.MustCompile(`[\s_.-]((?:18|19|20)\d{2})\s*$`)
	// seasonPatterns are tried in order. The number may follow a word
	// ("Season 2", "Staffel 2") or precede it ("2. Staffel").
	seasonPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:season|staffel|serie|series)\s*(\d{1,2})\b`),
		regexp.MustCompile(`(?i)\b(\d{1,2})\.\s*(?:season|staffel|serie)\b`),
		regexp.MustCompile(`(?i)\bs\s*(\d{1,2})\b`),
	}
	// discMarkerPattern removes the parts of a label that say which disc of a
	// set this is, which TMDB does not know about.
	discMarkerPattern = regexp.MustCompile(`(?i)\b(?:disc|disk|dvd|bd|blu-?ray|uhd|cd)\s*\d*\b`)
	bracketPattern    = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	digitOnlyPattern  = regexp.MustCompile(`^[\d\s\-_.]+$`)
	genericLabels     = map[string]bool{
		"":           true,
		"DVD":        true,
		"DVD VIDEO":  true,
		"DVDVOLUME":  true,
		"DVD VOLUME": true,
		"DVDVIDEO":   true,
		"NEW":        true,
		"UNTITLED":   true,
		"NO NAME":    true,
		"VIDEO":      true,
		"VIDEO TS":   true,
		"BDMV":       true,
		"BD ROM":     true,
		"BDROM":      true,
		"BLU RAY":    true,
		"BLURAY":     true,
		"UHD":        true,
		"ISO":        true,
		"UDF":        true,
		"DATA":       true,
		"AUDIO CD":   true,
		"CD ROM":     true,
		"CDROM":      true,
		"NO LABEL":   true,
	}
)

// lookupMetadata searches TMDB for the disc and applies the mapping when the
// metadata confirms the titles. A disc whose name yields no candidate, whose
// lookup fails, or whose titles do not fit the metadata stays in review with
// the manual prefill it had before.
//
// A failure here is not a scan failure. The disc was read successfully, and a
// metadata problem must not send the operator back to the drive.
func (w *analyzer) lookupMetadata(ctx context.Context, disc domain.Disc, info domain.DiscInfo, ident discIdentity, titles []domain.Title, cfg config.Config, logFile *os.File) {
	client := w.app.Metadata()
	if client == nil {
		return
	}
	if cfg.TMDBAPIKey == "" {
		w.app.log.Info("metadata lookup skipped", "disc", disc.ID, "reason", "no TMDB API key")
		return
	}

	candidates := metadataCandidates(ident, info)
	if len(candidates) == 0 {
		w.app.log.Info("metadata lookup skipped", "disc", disc.ID, "reason", "the disc name is generic")
		logMetadata(logFile, "metadata: no searchable candidate in the disc name")
		return
	}

	lookupCtx, cancel := context.WithTimeout(ctx, cfg.InfoTimeout)
	defer cancel()

	// A play-all makes the disc a television disc: a disc that plays several
	// titles one after another in one title is a set of episodes, however the
	// label is written. It is the only structural evidence available here, and
	// it is strong enough to search the show first instead of the movie.
	playAllTV := false
	if playAll, ok := mapping.FindPlayAll(info.Titles, cfg.MinTitleSeconds); ok {
		playAllTV = true
		w.app.log.Info("the disc has a play-all title", "disc", disc.ID,
			"title", playAll.SourceFileName, "episodes", len(playAll.Episodes))
		logMetadata(logFile, "metadata: %s plays %d titles in a row, so the disc is searched as a show first",
			playAll.SourceFileName, len(playAll.Episodes))
	}

	for _, candidate := range candidates {
		if lookupCtx.Err() != nil {
			return
		}
		logMetadata(logFile, "metadata: searching %q (year %d, season %d) from %s",
			candidate.Name, candidate.Year, candidate.Season, candidate.Source)

		// A season marker makes the disc a television disc first, and so does
		// a play-all. Without either, a movie is the better default: a false
		// television match needs several episode runtimes to agree, while a
		// false movie match needs one runtime.
		if candidate.Season > 0 || playAllTV {
			if w.tryShow(lookupCtx, disc, info, titles, cfg, candidate, logFile) {
				return
			}
			if w.tryMovie(lookupCtx, disc, info, titles, cfg, candidate, logFile) {
				return
			}
		} else {
			if w.tryMovie(lookupCtx, disc, info, titles, cfg, candidate, logFile) {
				return
			}
			if w.tryShow(lookupCtx, disc, info, titles, cfg, candidate, logFile) {
				return
			}
		}
	}
}

// movieSearch is one query the movie lookup tries. The year filter is off for
// the last attempt: a disc name without a year, or a year that TMDB does not
// use for the film, must still be able to find the film.
type movieSearch struct {
	name       string
	year       int
	filterYear bool
}

// movieSearches is the order in which a movie disc is searched. The year in
// the disc name is tried first, then the year before it (a disc is often
// released the year after the film), and finally without a year. Every result
// still has to confirm the runtime, so the broader searches add candidates
// without adding automatic mappings.
func movieSearches(candidate metadataCandidate) []movieSearch {
	searches := make([]movieSearch, 0, 3)
	if candidate.Year > 0 {
		searches = append(searches, movieSearch{name: candidate.Name, year: candidate.Year, filterYear: true})
		if candidate.Year > 1 {
			searches = append(searches, movieSearch{name: candidate.Name, year: candidate.Year - 1, filterYear: true})
		}
	}
	return append(searches, movieSearch{name: candidate.Name})
}

// maxMovieDetails bounds the TMDB detail requests one disc may cause. A search
// returns up to twenty hits, and fetching every one of them would cost more
// than the lookup is worth.
const maxMovieDetails = 6

// confirmedMovie is one movie that fits the disc, together with the plan the
// mapping produced for it. It exists only inside tryMovie.
type confirmedMovie struct {
	movie domain.Movie
	plan  mapping.Plan
}

// tryMovie searches for a movie and applies the mapping when exactly one hit
// confirms the disc. It reports whether a mapping was written.
//
// The runtime is the confirmation: a title-only search returns remakes and
// homonyms, and two of them can fit one disc equally well. When more than one
// hit confirms, the disc waits for the operator instead of taking the first.
func (w *analyzer) tryMovie(ctx context.Context, disc domain.Disc, info domain.DiscInfo, titles []domain.Title, cfg config.Config, candidate metadataCandidate, logFile *os.File) bool {
	client := w.app.Metadata()
	seen := make(map[int]bool)
	details := 0

	for _, search := range movieSearches(candidate) {
		if ctx.Err() != nil {
			return false
		}
		hits, err := client.SearchMovie(ctx, search.name, search.year, cfg.DefaultLanguage)
		if err != nil {
			w.app.log.Warn("TMDB movie search failed", "disc", disc.ID,
				"query", search.name, "year", search.year, "error", err)
			logMetadata(logFile, "metadata: movie search %q (year %d) failed: %v", search.name, search.year, err)
			continue
		}

		var confirmed []confirmedMovie
		for i, hit := range hits {
			if i >= 5 || details >= maxMovieDetails {
				break
			}
			if seen[hit.TMDBID] {
				continue
			}
			if search.filterYear && hit.Year != search.year {
				continue
			}
			seen[hit.TMDBID] = true
			details++

			movie, err := client.Movie(ctx, hit.TMDBID, cfg.DefaultLanguage)
			if err != nil {
				w.app.log.Warn("TMDB movie lookup failed", "disc", disc.ID, "tmdb_id", hit.TMDBID, "error", err)
				logMetadata(logFile, "metadata: movie %d failed: %v", hit.TMDBID, err)
				continue
			}

			// The automatic lookup maps the first angle, which is the one a
			// player shows. Choosing another angle is the operator's call.
			plan, err := mapping.Movie(info, movie, cfg, 0)
			if err != nil {
				w.app.log.Warn("movie mapping failed", "disc", disc.ID, "tmdb_id", movie.TMDBID, "error", err)
				logMetadata(logFile, "metadata: movie %d does not fit: %v", movie.TMDBID, err)
				continue
			}
			if plan.Reason != domain.ReasonNone {
				logMetadata(logFile, "metadata: movie %q (%d) did not confirm: %s",
					movie.Title, movie.Year, strings.Join(plan.Notes, "; "))
				continue
			}
			confirmed = append(confirmed, confirmedMovie{movie, plan})
		}

		switch len(confirmed) {
		case 0:
			// Nothing confirmed this search; the next one is broader.
			continue
		case 1:
			match := confirmed[0]
			encoded, _ := json.Marshal(match.movie)
			logMetadata(logFile, "metadata: matched movie %q (%d), TMDB id %d",
				match.movie.Title, match.movie.Year, match.movie.TMDBID)
			return w.applyPlan(ctx, disc, titles, cfg, match.plan, metadataMatch{
				Kind:     domain.KindMovie,
				Title:    match.movie.Title,
				Year:     match.movie.Year,
				TMDBID:   match.movie.TMDBID,
				TMDBJSON: string(encoded),
			}, logFile)
		default:
			names := make([]string, 0, len(confirmed))
			for _, match := range confirmed {
				names = append(names, fmt.Sprintf("%q (%d, TMDB %d)",
					match.movie.Title, match.movie.Year, match.movie.TMDBID))
			}
			w.app.log.Info("movie lookup is ambiguous", "disc", disc.ID, "hits", len(confirmed))
			logMetadata(logFile, "metadata: %d movies confirm the disc equally well (search %q): %s",
				len(confirmed), search.name, strings.Join(names, ", "))
			return false
		}
	}
	return false
}

// tryShow searches for a television show and applies the mapping when the
// candidates fit the season's free episodes in order. A disc without a season
// marker continues the season of the most recently seen disc of the show. It
// reports whether a mapping was written.
func (w *analyzer) tryShow(ctx context.Context, disc domain.Disc, info domain.DiscInfo, titles []domain.Title, cfg config.Config, candidate metadataCandidate, logFile *os.File) bool {
	client := w.app.Metadata()
	hits, err := client.SearchShow(ctx, candidate.Name, cfg.DefaultLanguage)
	if err != nil {
		w.app.log.Warn("TMDB show search failed", "disc", disc.ID, "query", candidate.Name, "error", err)
		logMetadata(logFile, "metadata: show search failed: %v", err)
		return false
	}

	seasonNumber := candidate.Season
	seasonFromLabel := seasonNumber > 0
	if seasonNumber == 0 {
		seasonNumber = 1
	}

	for i, hit := range hits {
		if i >= 5 {
			break
		}
		if candidate.Year > 0 && hit.Year != 0 && absoluteInt(hit.Year-candidate.Year) > 1 {
			continue
		}

		// The disc name says nothing about the season. The disc is most likely
		// the next one of the set the operator is working through, so continue
		// with the season of the most recently seen disc of this show instead
		// of restarting at season one.
		if !seasonFromLabel {
			seasonNumber = 1
			if last, found, err := w.app.deps.Store.LastSeasonByTMDB(ctx, hit.TMDBID); err != nil {
				w.app.log.Warn("could not read the last season of the show",
					"disc", disc.ID, "tmdb_id", hit.TMDBID, "error", err)
			} else if found {
				seasonNumber = last
				logMetadata(logFile, "metadata: no season in the disc name, continuing with season %d of show %d",
					seasonNumber, hit.TMDBID)
			}
		}

		show := domain.Show{TMDBID: hit.TMDBID, Name: hit.Name, Year: hit.Year}
		showID := int64(0)
		if cached, found, err := w.app.deps.Store.ShowByTMDB(ctx, hit.TMDBID); err != nil {
			w.app.log.Warn("could not read the cached show", "disc", disc.ID, "tmdb_id", hit.TMDBID, "error", err)
		} else if found {
			showID = cached.ID
		}

		season := domain.Season{Number: seasonNumber, Language: cfg.DefaultLanguage}
		cached := false
		if showID != 0 {
			season, cached, err = w.app.deps.Store.Season(ctx, showID, seasonNumber, cfg.DefaultLanguage)
			if err != nil {
				w.app.log.Warn("could not read the cached season", "disc", disc.ID, "error", err)
				continue
			}
		}
		if !cached {
			season, err = client.Season(ctx, hit.TMDBID, seasonNumber, cfg.DefaultLanguage)
			if err != nil {
				w.app.log.Warn("TMDB season lookup failed",
					"disc", disc.ID, "tmdb_id", hit.TMDBID, "season", seasonNumber, "error", err)
				logMetadata(logFile, "metadata: season %d of show %d failed: %v", seasonNumber, hit.TMDBID, err)
				continue
			}
		}

		taken, err := w.app.deps.Store.AssignedEpisodes(ctx, hit.TMDBID, seasonNumber, disc.ID)
		if err != nil {
			w.app.log.Warn("could not read assigned episodes", "disc", disc.ID, "error", err)
		}

		plan, err := mapping.TV(info, show, season, cfg, 0, taken, 0)
		if err != nil {
			w.app.log.Warn("television mapping failed", "disc", disc.ID, "tmdb_id", hit.TMDBID, "error", err)
			logMetadata(logFile, "metadata: show %d does not fit: %v", hit.TMDBID, err)
			continue
		}
		if plan.Reason != domain.ReasonNone {
			logMetadata(logFile, "metadata: show %q season %d did not confirm: %s",
				show.Name, seasonNumber, strings.Join(plan.Notes, "; "))
			continue
		}

		encoded, _ := json.Marshal(map[string]any{"show": show, "season": seasonNumber})
		logMetadata(logFile, "metadata: matched show %q (%d) season %d, TMDB id %d",
			show.Name, show.Year, seasonNumber, show.TMDBID)
		return w.applyPlan(ctx, disc, titles, cfg, plan, metadataMatch{
			Kind:     domain.KindTV,
			Title:    show.Name,
			Year:     show.Year,
			Season:   seasonNumber,
			TMDBID:   show.TMDBID,
			TMDBJSON: string(encoded),
			Show:     &show,
			Episodes: &season,
		}, logFile)
	}
	return false
}

// applyPlan writes an automatic mapping. A television show and its season are
// stored only here, after the plan has confirmed the titles, so an
// unsuccessful lookup leaves no metadata behind. The stream selection check
// is the same one the manual endpoint applies, so an automatic decision
// cannot send a title without audio to the rip stage.
func (w *analyzer) applyPlan(ctx context.Context, disc domain.Disc, titles []domain.Title, cfg config.Config, plan mapping.Plan, match metadataMatch, logFile *os.File) bool {

	if w.app.deps.Store == nil {
		return false
	}

	bySource := make(map[string]domain.Title, len(titles))
	for _, row := range titles {
		bySource[row.SourceFileName] = row
	}

	stored := store.DiscMapping{
		Kind:          match.Kind,
		Title:         match.Title,
		Year:          match.Year,
		Season:        match.Season,
		SelectionRule: selection.New(cfg.AudioLangs, cfg.SubtitleLangs).String(),
		State:         domain.DiscReady,
		Reason:        domain.ReasonNone,
		MetadataSet:   true,
		TMDBID:        match.TMDBID,
		TMDBJSON:      match.TMDBJSON,
	}

	if match.Kind == domain.KindTV {
		if match.Show == nil || match.Episodes == nil {
			w.app.log.Error("the television mapping has no show or season", "disc", disc.ID)
			return false
		}
		stored.Show = match.Show
		stored.SeasonInfo = match.Episodes
	}

	for _, assignment := range plan.Assignments {
		row, ok := bySource[assignment.SourceFileName]
		if !ok {
			w.app.log.Error("the automatic plan names a title that is not stored",
				"disc", disc.ID, "title", assignment.SourceFileName)
			return false
		}
		stored.Titles = append(stored.Titles, store.TitleMapping{
			ID:           row.ID,
			Role:         assignment.Role,
			Episode:      assignment.Episode,
			EpisodeTitle: assignment.EpisodeTitle,
			OutPath:      assignment.OutPath,
		})

		if assignment.Role == domain.RoleIgnore || row.Info == nil {
			continue
		}
		if _, reason := mapping.StreamSelection(row.Info.Tracks, cfg); reason != domain.ReasonNone {
			stored.State = domain.DiscNeedsInfo
			stored.Reason = reason
			logMetadata(logFile, "metadata: %s would be ripped without audio", row.SourceFileName)
		}
	}

	if err := w.app.deps.Store.SaveMapping(ctx, disc.ID, stored); err != nil {
		w.app.log.Error("could not store the automatic mapping", "disc", disc.ID, "error", err)
		logMetadata(logFile, "metadata: could not store the mapping: %v", err)
		return false
	}

	w.app.log.Info("disc mapped from metadata",
		"disc", disc.ID, "title", match.Title, "year", match.Year, "season", match.Season,
		"state", stored.State, "reason", stored.Reason)
	w.app.deps.Bus.Publish(event.Event{Type: event.DiscChanged, DiscID: disc.ID, At: time.Now()})
	w.app.Wake()
	return true
}

// discLabel is one name a disc carries and where it came from, which is what
// the analysis log names when it explains a search query.
type discLabel struct {
	source string
	value  string
}

// metadataCandidates turns the names a disc carries into search queries. A
// Blu-ray disc name is tried before the volume label, because it is authored
// text rather than a filesystem constraint. Duplicates are removed, because
// MakeMKV and the mount usually report the same label.
func metadataCandidates(ident discIdentity, info domain.DiscInfo) []metadataCandidate {
	var raws []discLabel
	if ident.format == domain.FormatBluRay && ident.discName != "" {
		raws = append(raws, discLabel{"disc name", ident.discName})
	}
	if info.Name != "" {
		raws = append(raws, discLabel{"MakeMKV label", info.Name})
	}
	if ident.label != "" {
		raws = append(raws, discLabel{"volume label", ident.label})
	}

	seen := make(map[string]bool, len(raws))
	var candidates []metadataCandidate
	for _, raw := range raws {
		candidate, ok := parseCandidate(raw.source, raw.value)
		if !ok {
			continue
		}
		key := strings.ToLower(candidate.Name) + "|" + strconv.Itoa(candidate.Year) + "|" + strconv.Itoa(candidate.Season)
		if seen[key] {
			continue
		}
		seen[key] = true
		candidates = append(candidates, candidate)
		if len(candidates) == 3 {
			break
		}
	}
	return candidates
}

// parseCandidate extracts a searchable title, year, and season from one label.
func parseCandidate(source, raw string) (metadataCandidate, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return metadataCandidate{}, false
	}

	year := 0
	yearMatch := yearInBrackets.FindStringSubmatch(raw)
	if yearMatch == nil {
		yearMatch = yearAtEnd.FindStringSubmatch(raw)
	}
	if yearMatch != nil {
		year, _ = strconv.Atoi(yearMatch[1])
	}

	season := 0
	for _, pattern := range seasonPatterns {
		if match := pattern.FindStringSubmatch(raw); match != nil {
			season, _ = strconv.Atoi(match[1])
			break
		}
	}

	name := raw
	if yearMatch != nil {
		name = strings.Replace(name, yearMatch[0], " ", 1)
	}
	for _, pattern := range seasonPatterns {
		name = pattern.ReplaceAllString(name, " ")
	}
	name = discMarkerPattern.ReplaceAllString(name, " ")
	name = bracketPattern.ReplaceAllString(name, " ")
	name = strings.ReplaceAll(name, "_", " ")
	name = strings.Join(strings.Fields(name), " ")
	name = strings.Trim(name, " -:;,.'\"")

	if isGenericLabel(name, yearMatch != nil) {
		return metadataCandidate{}, false
	}
	return metadataCandidate{Source: source, Name: name, Year: year, Season: season}, true
}

// isGenericLabel reports whether a name says nothing about the work. A label
// that is only a date or a number is treated the same way, unless a year was
// present in the label as well: then the remaining number is a title such as
// "1917".
func isGenericLabel(name string, hasYear bool) bool {
	key := strings.ToUpper(strings.Join(strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(name)), " "))
	if genericLabels[key] {
		return true
	}
	return !hasYear && digitOnlyPattern.MatchString(name)
}

// logMetadata appends one line to the analysis log. A missing log is not an
// error; the same information is in the process log.
func logMetadata(logFile *os.File, format string, args ...any) {
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, "META: "+format+"\n", args...)
}

func absoluteInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
