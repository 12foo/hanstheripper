package makemkv

import (
	"fmt"

	"hanstheripper/internal/domain"
)

// IndexMap returns the MakeMKV title index for each source file name.
//
// MakeMKV's title index is not stable: it shifts when the minimum title
// length setting changes, and it can differ between runs. The source file
// name (the playlist name on Blu-ray, the PGC identifier on DVD) is stable
// for the same disc. The analysis run stores its report with the title, so
// the rip stage resolves the index from that report by source file name and
// reads the disc only when the report is missing.
//
// A source file name that appears twice makes the mapping ambiguous, because
// there is then no way to tell which index should be ripped. That is an
// error rather than a guess.
func IndexMap(info domain.DiscInfo) (map[string]int, error) {
	index := make(map[string]int, len(info.Titles))
	for _, title := range info.Titles {
		if title.SourceFileName == "" {
			return nil, fmt.Errorf("makemkv: title %d has no source file name", title.Index)
		}
		if previous, exists := index[title.SourceFileName]; exists {
			return nil, fmt.Errorf(
				"makemkv: duplicate source file name %q on title indices %d and %d",
				title.SourceFileName, previous, title.Index,
			)
		}
		index[title.SourceFileName] = title.Index
	}
	return index, nil
}
