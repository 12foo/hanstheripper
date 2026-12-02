package makemkv

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/domain"
)

// Robot-mode parsing.
//
// makemkvcon -r prints one record per line, for example
//
//	CINFO:1,6206,"DVD disc"
//	TINFO:0,9,0,"0:55:12"
//	SINFO:0,1,1,6202,"Audio"
//
// The first field is the record kind, the rest are the values the kind
// defines. String values are quoted and may contain commas; a backslash
// escapes the next character. Only the records the pipeline uses are kept;
// everything else (DRV, MSG, AVMS) is ignored here, because the raw output
// belongs in the log file, not in the parsed result.

// ParseInfo turns the output of an info run into a DiscInfo. It ignores
// records it does not know, so a newer MakeMKV that adds a record kind does
// not break the parse.
func ParseInfo(lines []string) (domain.DiscInfo, error) {
	var (
		info   domain.DiscInfo
		titles = map[int]*domain.TitleInfo{}
		order  []int
	)

	title := func(index int) *domain.TitleInfo {
		if existing, ok := titles[index]; ok {
			return existing
		}
		added := &domain.TitleInfo{Index: index}
		titles[index] = added
		order = append(order, index)
		return added
	}

	for _, line := range lines {
		kind, fields, err := splitRobotLine(line)
		if err != nil {
			return domain.DiscInfo{}, err
		}

		switch kind {
		case "CINFO":
			if len(fields) < 3 {
				continue
			}
			code, err := strconv.Atoi(fields[0])
			if err != nil {
				continue
			}
			value := fields[2]
			switch code {
			case 2:
				if value != "" {
					info.Name = value
				}
			case 30:
				if info.Name == "" {
					info.Name = value
				}
			}

		case "TINFO":
			if len(fields) < 4 {
				continue
			}
			index, err := strconv.Atoi(fields[0])
			if err != nil {
				continue
			}
			code, err := strconv.Atoi(fields[1])
			if err != nil {
				continue
			}
			applyTitleInfo(title(index), code, fields[3])

		case "SINFO":
			if len(fields) < 5 {
				continue
			}
			index, err := strconv.Atoi(fields[0])
			if err != nil {
				continue
			}
			code, err := strconv.Atoi(fields[2])
			if err != nil {
				continue
			}
			applyStreamInfo(title(index), code, fields[4])
		}
	}

	for _, index := range order {
		info.Titles = append(info.Titles, *titles[index])
	}
	disambiguateAngles(info.Titles)
	return info, nil
}

// disambiguateAngles makes the source file name of a program's angles unique.
// MakeMKV reports every angle of a multi-angle title as its own title, all
// under the same source file id, and keeps the angle only in the output file
// name, which shifts when the minimum title length changes. The source file
// name is the identifier the rest of the pipeline keys a title on, so the
// angle is appended: "C1#1", "C1#2". A name that occurs once keeps its name,
// so discs without angles are not renamed. A repeated name without an angle
// stays a duplicate, and makemkv.IndexMap then refuses to rip the disc instead
// of guessing which copy is meant.
func disambiguateAngles(titles []domain.TitleInfo) {
	counts := make(map[string]int, len(titles))
	for _, title := range titles {
		counts[title.SourceFileName]++
	}
	for i := range titles {
		if counts[titles[i].SourceFileName] < 2 || titles[i].Angle < 1 {
			continue
		}
		titles[i].SourceFileName = titles[i].SourceFileName + "#" + strconv.Itoa(titles[i].Angle)
	}
}

// TINFO codes, as makemkvcon reports them. The code numbers are MakeMKV's
// public robot interface, not ours, so they are named here instead of being
// spread through the parse function.
const (
	tinfoName           = 2
	tinfoChapterCount   = 8
	tinfoDuration       = 9
	tinfoSizeBytes      = 11
	tinfoAngle          = 15
	tinfoSourceFileName = 16
	tinfoSegmentMap     = 26
	tinfoOutputFileName = 27
	tinfoSourceFileID   = 49
)

// SINFO codes.
const (
	sinfoKind        = 1
	sinfoName        = 2
	sinfoLanguage    = 3
	sinfoCodec       = 5
	sinfoChannels    = 14
	sinfoDescription = 30
	sinfoFlags       = 38
	sinfoFlagsText   = 39
)

func applyTitleInfo(title *domain.TitleInfo, code int, value string) {
	switch code {
	case tinfoName:
		title.Name = value
	case tinfoChapterCount:
		if chapters, err := strconv.Atoi(value); err == nil {
			title.Chapters = chapters
		}
	case tinfoAngle:
		if angle, err := strconv.Atoi(value); err == nil {
			title.Angle = angle
		}
	case tinfoDuration:
		if duration, err := parseRobotDuration(value); err == nil {
			title.Duration = duration
		}
	case tinfoSizeBytes:
		if size, err := strconv.ParseInt(value, 10, 64); err == nil {
			title.SizeBytes = size
		}
	case tinfoSegmentMap:
		title.SegmentMap = splitSegmentMap(value)
	case tinfoSourceFileName, tinfoSourceFileID:
		// Both codes carry a source identifier. Which one is present depends
		// on the disc format; the stable name is preferred and the other is
		// only a fallback.
		if title.SourceFileName == "" || code == tinfoSourceFileID {
			title.SourceFileName = value
		}
	case tinfoOutputFileName:
		if title.SourceFileName == "" {
			title.SourceFileName = stripOutputSuffix(value)
		}
	}
}

func applyStreamInfo(title *domain.TitleInfo, code int, value string) {
	// The stream record arrives as a sequence of one code per line, so a
	// partially filled track is normal. The track is appended when its kind
	// is known, which is the first code MakeMKV prints for a stream.
	if code == sinfoKind {
		title.Tracks = append(title.Tracks, domain.Track{Kind: parseTrackKind(value)})
		return
	}
	if len(title.Tracks) == 0 {
		return
	}
	track := &title.Tracks[len(title.Tracks)-1]

	switch code {
	case sinfoName:
		track.Title = value
	case sinfoLanguage:
		track.Language = value
	case sinfoCodec:
		track.Codec = value
		if isLosslessCodec(value) {
			track.Lossless = true
		}
	case sinfoChannels:
		if channels, err := strconv.Atoi(value); err == nil {
			track.Channels = channels
		}
	case sinfoDescription:
		// For an audio or subtitle stream the description is the track name.
		// For video it is the codec ("Mpeg2"), which is not a name.
		if track.Title == "" && track.Kind != domain.TrackVideo {
			track.Title = value
		}
	case sinfoFlags:
		if strings.ContainsAny(value, "d") {
			track.Default = true
		}
		if strings.ContainsAny(value, "f") {
			track.Forced = true
		}
	case sinfoFlagsText:
		switch value {
		case "Default":
			track.Default = true
		case "Forced":
			track.Forced = true
		}
	}
}

func parseTrackKind(value string) domain.TrackKind {
	switch strings.ToLower(value) {
	case "video":
		return domain.TrackVideo
	case "audio":
		return domain.TrackAudio
	case "subtitles", "subtitle":
		return domain.TrackSubtitle
	default:
		// An unknown kind is kept as-is rather than dropped: the interface
		// shows it, and a scan is not supposed to hide streams.
		return domain.TrackKind(strings.ToLower(value))
	}
}

// isLosslessCodec reports whether a MakeMKV codec id names a lossless audio
// codec. The list is deliberately short: a wrong "lossless" badge is worse
// than none, and the track is re-encoded anyway.
func isLosslessCodec(codec string) bool {
	upper := strings.ToUpper(codec)
	for _, marker := range []string{"TRUEHD", "MLP", "FLAC", "LPCM", "PCM", "DTS-HD", "DTSHD"} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// parseRobotDuration reads the h:mm:ss and mm:ss forms that MakeMKV uses.
func parseRobotDuration(value string) (time.Duration, error) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("makemkv: duration %q is not h:mm:ss or mm:ss", value)
	}

	var total time.Duration
	for _, part := range parts {
		number, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || number < 0 {
			return 0, fmt.Errorf("makemkv: duration %q is not a number", value)
		}
		total = total*60 + time.Duration(number)*time.Second
	}
	return total, nil
}

// splitSegmentMap turns "1-5,6-10" into ["1-5", "6-10"]. A Blu-ray playlist
// reports its segments the same way, one .m2ts name per entry.
func splitSegmentMap(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}

	parts := strings.Split(value, ",")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			segments = append(segments, part)
		}
	}
	return segments
}

// stripOutputSuffix turns MakeMKV's chosen output name ("B1_t02.mkv") into
// the source part ("B1"). It is only a last resort, used when the disc
// reported neither of the source file name codes.
func stripOutputSuffix(value string) string {
	name := strings.TrimSuffix(value, ".mkv")
	if marker := strings.LastIndex(name, "_t"); marker > 0 {
		name = name[:marker]
	}
	return name
}

// splitRobotLine splits one robot-mode record into its kind and its fields.
// Commas inside quotes do not separate fields, and a backslash escapes the
// next character.
func splitRobotLine(line string) (kind string, fields []string, err error) {
	line = strings.TrimRight(line, "\r")
	if line == "" {
		return "", nil, nil
	}

	colon := strings.IndexByte(line, ':')
	if colon < 0 {
		return "", nil, nil
	}
	kind = line[:colon]

	rest := line[colon+1:]
	var (
		fieldsList []string
		builder    strings.Builder
		quoted     bool
		escaped    bool
	)
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if quoted {
			switch {
			case escaped:
				builder.WriteByte(ch)
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				quoted = false
			default:
				builder.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '"':
			quoted = true
		case ',':
			fieldsList = append(fieldsList, builder.String())
			builder.Reset()
		default:
			builder.WriteByte(ch)
		}
	}
	fieldsList = append(fieldsList, builder.String())
	return kind, fieldsList, nil
}
