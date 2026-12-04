// Package domain holds the types that are shared by the pipeline, the
// drivers, the store, and the API. It depends on no other package in this
// repository.
package domain

import "time"

// Format is the physical format of a disc.
type Format string

const (
	FormatDVD     Format = "dvd"
	FormatBluRay  Format = "bluray"
	FormatUnknown Format = "unknown"
)

// Kind is what a disc contains, as far as metadata lookup has determined.
type Kind string

const (
	KindMovie   Kind = "movie"
	KindTV      Kind = "tv"
	KindUnknown Kind = "unknown"
)

// Role says what a title is used for. A title with RoleIgnore may be ripped
// but is never published; any other role produces one library file.
type Role string

const (
	RoleMain    Role = "main"
	RoleEpisode Role = "episode"
	RoleIgnore  Role = "ignore"
	// RoleUnknown is the role of a title that a scan has recorded but no
	// mapping has decided about yet. Nothing is ripped or published while a
	// title has this role.
	RoleUnknown Role = "unknown"
)

// DiscState is the coarse state shown in the interface. It is derived from
// the title states and stored for cheap listing.
type DiscState string

const (
	DiscAnalyzing DiscState = "analyzing"
	DiscNeedsInfo DiscState = "needs_info"
	DiscReady     DiscState = "ready"
	DiscActive    DiscState = "active"
	DiscDone      DiscState = "done"
	DiscError     DiscState = "error"
)

// NeedsReason names the human decision a disc in state needs_info is waiting
// for.
type NeedsReason string

const (
	ReasonNone            NeedsReason = ""
	ReasonMapping         NeedsReason = "mapping"
	ReasonStreamSelection NeedsReason = "stream_selection"
	ReasonSingleLongTitle NeedsReason = "single_long_title"
)

// RipState is the position of a title in the rip state machine.
type RipState string

const (
	RipPending RipState = "pending"
	RipRunning RipState = "ripping"
	RipDone    RipState = "ripped"
	RipFailed  RipState = "failed"
	RipSkipped RipState = "skipped"
)

// PubState is the position of a title in the publish state machine, which
// covers encoding and publishing.
type PubState string

const (
	PubPending    PubState = "pending"
	PubEncoding   PubState = "encoding"
	PubEncoded    PubState = "encoded"
	PubPublishing PubState = "publishing"
	PubPublished  PubState = "published"
	PubFailed     PubState = "failed"
	PubSkipped    PubState = "skipped"
)

// Stage names the part of the pipeline a progress report belongs to.
type Stage string

const (
	StageRip     Stage = "rip"
	StageEncode  Stage = "encode"
	StagePublish Stage = "publish"
)

// TrackKind is the kind of an elementary stream.
type TrackKind string

const (
	TrackVideo    TrackKind = "video"
	TrackAudio    TrackKind = "audio"
	TrackSubtitle TrackKind = "subtitle"
)

// Track describes one elementary stream as reported by a tool. Which fields
// are filled depends on the tool: the MakeMKV info parser knows language,
// channels and flags but not the packet-level properties an ffprobe run
// reports.
type Track struct {
	Kind     TrackKind
	Codec    string
	Language string
	Title    string
	Channels int
	// Width, Height, FieldOrder, and PixFmt are filled for a video stream
	// and are zero otherwise. The encoder needs the source height to decide
	// whether a format's scaling arguments apply, and it verifies the height
	// of the encoded picture against what it expected. FieldOrder and PixFmt
	// decide whether the picture can be decoded on the GPU and whether it has
	// to be deinterlaced first.
	Width      int
	Height     int
	FieldOrder string
	PixFmt     string
	Lossless   bool
	Forced     bool
	Default    bool
}

// Chapter is one chapter mark of a media file.
type Chapter struct {
	Title string
	Start time.Duration
}

// Media is what ffprobe reports about a file. It is stored after a rip and
// again after an encode, so it describes what actually exists rather than
// what a driver intended.
type Media struct {
	Duration  time.Duration
	SizeBytes int64
	Tracks    []Track
	Chapters  []Chapter
}

// TracksOf returns the tracks of one kind, in the order they appear.
func (m Media) TracksOf(kind TrackKind) []Track {
	var out []Track
	for _, t := range m.Tracks {
		if t.Kind == kind {
			out = append(out, t)
		}
	}
	return out
}

// DiscInfo is one MakeMKV info run for a disc.
type DiscInfo struct {
	// Name is MakeMKV's idea of the disc name, usually the volume label.
	Name string
	// Titles are in MakeMKV's reporting order, not sorted.
	Titles []TitleInfo
}

// TitleInfo is one title (one playlist or PGC) as MakeMKV reports it.
type TitleInfo struct {
	// Index is MakeMKV's title index from the info run that produced this
	// report. It shifts with the MakeMKV version and the minimum title length,
	// so it is not an identifier; SourceFileName is. The rip stage rips by it
	// and verifies the result against the duration below.
	Index int
	// SourceFileName is the playlist name on Blu-ray or the PGC identifier on
	// DVD. It is stable for the same disc.
	SourceFileName string
	// Angle is the angle MakeMKV reports for this title, counting from one,
	// or zero when the title is not part of a multi-angle program. MakeMKV
	// reports one title per angle under the same source file name, so the
	// parse appends the angle of a repeated name to keep it unique.
	Angle int
	// Name is MakeMKV's title name, which is often empty or generic.
	Name      string
	Duration  time.Duration
	SizeBytes int64
	Chapters  int
	// SegmentMap is the list of media segments the playlist references. It is
	// used to detect play-all and duplicate playlists.
	SegmentMap []string
	Tracks     []Track
}

// Trim is a section of a source file.
type Trim struct {
	Start    time.Duration
	Duration time.Duration
}

// End returns the position where the trim ends.
func (t Trim) End() time.Duration { return t.Start + t.Duration }

// Progress is a progress report from one stage for one title.
type Progress struct {
	Stage Stage
	Done  time.Duration
	Total time.Duration
}

// Fraction returns the completed share in the range 0 to 1. A zero or
// negative total reports 0 rather than dividing by zero.
func (p Progress) Fraction() float64 {
	if p.Total <= 0 {
		return 0
	}
	f := float64(p.Done) / float64(p.Total)
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

// Movie is the metadata that the mapping stage needs for a movie disc.
type Movie struct {
	TMDBID  int
	Title   string
	Year    int
	Runtime time.Duration
}

// Show is the metadata that the mapping stage needs for a disc that belongs
// to a show.
type Show struct {
	// ID is the row id of the show record, which links the discs of one show.
	// It is zero for a show that has not been stored yet; TMDBID is the
	// metadata identity.
	ID     int64
	TMDBID int
	Name   string
	Year   int
}

// Season is the episode list for one season of a show. It is stored once per
// (show, season) and reused by every disc of that season, as long as the disc
// wants the same language: a season cached in another language is fetched
// again and replaces the stored list.
type Season struct {
	Number int
	// Language is the language of the episode titles, as the TMDB tag the list
	// was fetched with.
	Language string
	Episodes []Episode
}

// Episode is one episode of a season.
type Episode struct {
	Number  int
	Title   string
	Runtime time.Duration
}

// Disc is one row of the discs table.
type Disc struct {
	ID             string
	Format         Format
	Label          string
	State          DiscState
	Reason         NeedsReason
	Kind           Kind
	Title          string
	Year           int
	TMDBID         int
	ShowID         int64
	Season         int
	SelectionRule  string
	LastSeenAt     time.Time
	AnalyzeAttempt int
	AnalyzeError   string
	AnalyzeLogPath string
	Notes          string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Title is one row of the titles table, with the rip and publish columns of
// the two independent state machines.
type Title struct {
	ID             int64
	DiscID         string
	SourceFileName string
	Duration       time.Duration
	SizeBytes      int64
	Role           Role
	Episode        int
	// EpisodeTitle is the name of an episode. A metadata lookup or the
	// operator fills it; without it the library path simply ends after the
	// episode number.
	EpisodeTitle string
	// Trim is set only on split rows, which share the ripped file of their
	// source title.
	Trim *Trim

	Rip        RipState
	RipAttempt int
	RipError   string
	RipLogPath string
	RipPath    string
	// Info is the MakeMKV report for this title, recorded by a scan. Media is
	// what ffprobe reports about the ripped file, which the encode stage reads
	// again after a publish failure.
	Info  *TitleInfo
	Media *Media

	Pub           PubState
	PubAttempt    int
	PubError      string
	PubLogPath    string
	OutPath       string
	PublishedPath string

	CreatedAt time.Time
	UpdatedAt time.Time
}
