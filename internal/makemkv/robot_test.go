package makemkv

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
)

// readFixture returns the recorded info output of a DVD. The disc is a
// television disc with a play-all title, which is the case the mapping rules
// care about.
func readFixture(t *testing.T) []string {
	t.Helper()

	file, err := os.Open(filepath.Join("testdata", "dvd_info.txt"))
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()

	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return lines
}

func TestParseInfoNamesAndTitleCount(t *testing.T) {
	info, err := ParseInfo(readFixture(t))
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	if info.Name != "DVDVOLUME" {
		t.Fatalf("Name = %q, want DVDVOLUME", info.Name)
	}
	if len(info.Titles) != 4 {
		t.Fatalf("got %d titles, want 4", len(info.Titles))
	}
	for i, title := range info.Titles {
		if title.Index != i {
			t.Fatalf("title %d has index %d", i, title.Index)
		}
	}
}

func TestParseInfoTitleFields(t *testing.T) {
	info, err := ParseInfo(readFixture(t))
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}

	tests := []struct {
		index      int
		source     string
		duration   time.Duration
		chapters   int
		sizeBytes  int64
		segmentMap []string
	}{
		{0, "C1", 55*time.Minute + 12*time.Second, 5, 1942081536, []string{"1-5"}},
		{1, "C2", 55*time.Minute + 10*time.Second, 5, 1900480512, []string{"1-5"}},
		{2, "B1", 110*time.Minute + 22*time.Second, 10, 3842562048, []string{"1-5", "6-10"}},
		{3, "A1", 80 * time.Second, 5, 72419328, []string{"1", "2", "3", "4", "5"}},
	}
	for _, test := range tests {
		title := info.Titles[test.index]
		if title.SourceFileName != test.source {
			t.Errorf("title %d source file name = %q, want %q", test.index, title.SourceFileName, test.source)
		}
		if title.Duration != test.duration {
			t.Errorf("title %d duration = %v, want %v", test.index, title.Duration, test.duration)
		}
		if title.Chapters != test.chapters {
			t.Errorf("title %d chapters = %d, want %d", test.index, title.Chapters, test.chapters)
		}
		if title.SizeBytes != test.sizeBytes {
			t.Errorf("title %d size = %d, want %d", test.index, title.SizeBytes, test.sizeBytes)
		}
		if len(title.SegmentMap) != len(test.segmentMap) {
			t.Errorf("title %d segment map = %v, want %v", test.index, title.SegmentMap, test.segmentMap)
			continue
		}
		for i := range test.segmentMap {
			if title.SegmentMap[i] != test.segmentMap[i] {
				t.Errorf("title %d segment map = %v, want %v", test.index, title.SegmentMap, test.segmentMap)
				break
			}
		}
	}
}

func TestParseInfoTracks(t *testing.T) {
	info, err := ParseInfo(readFixture(t))
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}

	for _, title := range info.Titles {
		if len(title.Tracks) != 2 {
			t.Fatalf("title %d has %d tracks, want video and audio: %+v",
				title.Index, len(title.Tracks), title.Tracks)
		}

		video := title.Tracks[0]
		if video.Kind != domain.TrackVideo {
			t.Errorf("title %d track 0 kind = %q, want video", title.Index, video.Kind)
		}
		if video.Codec != "V_MPEG2" {
			t.Errorf("title %d video codec = %q, want V_MPEG2", title.Index, video.Codec)
		}

		audio := title.Tracks[1]
		if audio.Kind != domain.TrackAudio {
			t.Errorf("title %d track 1 kind = %q, want audio", title.Index, audio.Kind)
		}
		if audio.Codec != "A_AC3" {
			t.Errorf("title %d audio codec = %q, want A_AC3", title.Index, audio.Codec)
		}
		if audio.Language != "ger" {
			t.Errorf("title %d audio language = %q, want ger", title.Index, audio.Language)
		}
		if audio.Channels != 2 {
			t.Errorf("title %d audio channels = %d, want 2", title.Index, audio.Channels)
		}
		if !audio.Default {
			t.Errorf("title %d audio track is not marked default", title.Index)
		}
	}
}

func TestParseInfoIndexMap(t *testing.T) {
	info, err := ParseInfo(readFixture(t))
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	index, err := IndexMap(info)
	if err != nil {
		t.Fatalf("IndexMap: %v", err)
	}
	if index["B1"] != 2 {
		t.Fatalf("index of B1 = %d, want 2", index["B1"])
	}
}

// TestParseInfoNamesAnglesApart covers a multi-angle DVD. MakeMKV reports one
// title per angle under the same source file id, and the source file name is
// what every later stage keys a title on, so the parse has to tell the angles
// apart. The angle itself is what says which copy a player shows by default.
func TestParseInfoNamesAnglesApart(t *testing.T) {
	info, err := ParseInfo([]string{
		`TINFO:0,9,0,"0:24:00"`,
		`TINFO:0,15,0,"1"`,
		`TINFO:0,26,0,"1,2,4-6"`,
		`TINFO:0,49,0,"D1"`,
		`TINFO:1,9,0,"0:24:00"`,
		`TINFO:1,15,0,"2"`,
		`TINFO:1,26,0,"1,3,4-6"`,
		`TINFO:1,49,0,"D1"`,
		`TINFO:2,9,0,"0:00:05"`,
		`TINFO:2,49,0,"A1"`,
	})
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}

	want := []struct {
		source string
		angle  int
	}{
		{"D1#1", 1},
		{"D1#2", 2},
		// A name that occurs once keeps its name, so discs without angles are
		// not renamed.
		{"A1", 0},
	}
	for i, expected := range want {
		if got := info.Titles[i].SourceFileName; got != expected.source {
			t.Errorf("title %d source = %q, want %q", i, got, expected.source)
		}
		if got := info.Titles[i].Angle; got != expected.angle {
			t.Errorf("title %d angle = %d, want %d", i, got, expected.angle)
		}
	}

	// The names are unique now, so the rip stage can resolve the index of an
	// angle instead of refusing the disc.
	index, err := IndexMap(info)
	if err != nil {
		t.Fatalf("IndexMap: %v", err)
	}
	if index["D1#2"] != 1 {
		t.Errorf("index of D1#2 = %d, want 1", index["D1#2"])
	}
}

func TestSplitRobotLineKeepsQuotedCommas(t *testing.T) {
	kind, fields, err := splitRobotLine(`TINFO:2,30,0,"10 chapter(s) , 3.5 GB (B1)"`)
	if err != nil {
		t.Fatalf("splitRobotLine: %v", err)
	}
	if kind != "TINFO" {
		t.Fatalf("kind = %q", kind)
	}
	if len(fields) != 4 {
		t.Fatalf("got %d fields, want 4: %q", len(fields), fields)
	}
	if fields[3] != "10 chapter(s) , 3.5 GB (B1)" {
		t.Fatalf("value = %q", fields[3])
	}
}

func TestSplitRobotLineUnescapesQuotes(t *testing.T) {
	_, fields, err := splitRobotLine(`MSG:1005,0,1,"He said \"hello\", twice","%1","He said \"hello\", twice"`)
	if err != nil {
		t.Fatalf("splitRobotLine: %v", err)
	}
	if len(fields) != 6 {
		t.Fatalf("got %d fields, want 6: %q", len(fields), fields)
	}
	if fields[3] != `He said "hello", twice` {
		t.Fatalf("value = %q", fields[1])
	}
}

func TestParseRobotDuration(t *testing.T) {
	tests := map[string]time.Duration{
		"0:01:20": 80 * time.Second,
		"1:50:22": 110*time.Minute + 22*time.Second,
		"55:12":   55*time.Minute + 12*time.Second,
	}
	for input, want := range tests {
		got, err := parseRobotDuration(input)
		if err != nil {
			t.Errorf("parseRobotDuration(%q): %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("parseRobotDuration(%q) = %v, want %v", input, got, want)
		}
	}
	if _, err := parseRobotDuration("soon"); err == nil {
		t.Error("parseRobotDuration accepted a non-duration")
	}
}

func TestDriverInfoParsesToolOutput(t *testing.T) {
	dir := t.TempDir()
	fixture, err := filepath.Abs(filepath.Join("testdata", "dvd_info.txt"))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}

	// The fake prints the recorded output and fails when it is not called the
	// way the driver is supposed to call it.
	script := fakeBinary(t, dir, "makemkvcon", `
if [ "$1" != "-r" ] || [ "$2" != "--minlength=0" ] || [ "$3" != "info" ] || [ "$4" != "dev:/dev/sr0" ]; then
	echo "unexpected arguments: $*" >&2
	exit 64
fi
if [ "$HOME" != "`+dir+`" ]; then
	echo "HOME is $HOME" >&2
	exit 65
fi
cat `+fixture+`
`)

	driver := New(execx.ExecRunner{}, Options{Binary: script, Home: dir})
	info, err := driver.Info(context.Background(), "/dev/sr0", nil)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if len(info.Titles) != 4 || info.Name != "DVDVOLUME" {
		t.Fatalf("Info = %+v", info)
	}
}

func TestDriverInfoReportsNonZeroExit(t *testing.T) {
	script := fakeBinary(t, t.TempDir(), "makemkvcon", `echo 'MSG:2003,0,3,"failed","%1","failed"' >&2; exit 1`)

	driver := New(execx.ExecRunner{}, Options{Binary: script})
	_, err := driver.Info(context.Background(), "/dev/sr0", nil)
	if err == nil {
		t.Fatal("Info accepted a non-zero exit")
	}
	if !strings.Contains(err.Error(), "status 1") {
		t.Fatalf("error does not name the exit status: %v", err)
	}
}
