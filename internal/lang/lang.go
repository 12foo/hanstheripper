// Package lang normalizes language codes reported by discs and tools.
//
// MakeMKV reports ISO 639-2 codes, but a disc may carry either the
// bibliographic (/B) or the terminology (/T) variant of the same language:
// "ger" or "deu", "fre" or "fra". The rest of the pipeline only ever sees the
// /B variant, so the selection rule and the audio target matching do not have
// to know about both.
package lang

import "strings"

// terminology maps the ISO 639-2/T codes that differ from their /B twin to the
// /B code. Codes that are identical in both variants are not listed.
var terminology = map[string]string{
	"bod": "tib",
	"ces": "cze",
	"cym": "wel",
	"deu": "ger",
	"ell": "gre",
	"eus": "baq",
	"fas": "per",
	"fra": "fre",
	"hye": "arm",
	"isl": "ice",
	"kat": "geo",
	"mkd": "mac",
	"mri": "mao",
	"msa": "may",
	"mya": "bur",
	"nld": "dut",
	"ron": "rum",
	"slk": "slo",
	"sqi": "alb",
	"zho": "chi",
}

// Canonical returns the lower-case ISO 639-2/B code for code. Unknown codes
// are lower-cased and returned unchanged, so an unexpected value passes
// through instead of being silently dropped.
func Canonical(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if b, ok := terminology[c]; ok {
		return b
	}
	return c
}

// CanonicalAll canonicalizes a list, drops empty entries, and removes
// duplicates while keeping the first occurrence's position.
func CanonicalAll(codes []string) []string {
	out := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		c := Canonical(code)
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	return out
}
