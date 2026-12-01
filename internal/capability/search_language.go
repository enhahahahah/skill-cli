package capability

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxHanFeatures = 2048

// Secondary Han features are bounded and separate from the original English
// BM25 statistics. No universal single-character index or dictionary is used.
func hanFeatures(text string, maxRunes, maxFeatures int) []string {
	out := []string{}
	seen := map[string]bool{}
	var previous rune
	count := 0
	for _, r := range text {
		count++
		if count > maxRunes || len(out) >= maxFeatures {
			break
		}
		if !unicode.Is(unicode.Han, r) {
			previous = 0
			continue
		}
		if previous != 0 {
			key := string([]rune{previous, r})
			if !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
		previous = r
	}
	return out
}

func ValidateSearchAliases(aliases map[string][]string) error {
	bad := func() error {
		return NewFault("CONFIG_ERROR", "invalid or oversized search_aliases", "Use at most 128 source phrases, 1-4 distinct targets each, 64 runes per term and 16 KiB total; aliases are inert local search metadata.", nil)
	}
	if len(aliases) > 128 {
		return bad()
	}
	total := 0
	seen := map[string]bool{}
	valid := func(s string) bool {
		if s == "" || s != strings.TrimSpace(s) || utf8.RuneCountInString(s) > 64 {
			return false
		}
		for _, r := range s {
			if unicode.IsControl(r) {
				return false
			}
		}
		return true
	}
	for source, targets := range aliases {
		if !valid(source) || len(targets) < 1 || len(targets) > 4 {
			return bad()
		}
		key := strings.ToLower(source)
		if seen[key] {
			return bad()
		}
		seen[key] = true
		total += len(source)
		targetSeen := map[string]bool{}
		for _, target := range targets {
			if !valid(target) {
				return bad()
			}
			key = strings.ToLower(target)
			if targetSeen[key] {
				return bad()
			}
			targetSeen[key] = true
			total += len(target)
		}
		if total > 16<<10 {
			return bad()
		}
	}
	return nil
}

func aliasMatches(query, source string) bool {
	query = strings.ToLower(query)
	source = strings.ToLower(source)
	if strings.ContainsFunc(source, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return strings.Contains(query, source)
	}
	// Word boundaries prevent aliases such as issue matching reissue. Matching
	// literal phrases also avoids treating punctuation as executable syntax.
	for start := 0; start <= len(query)-len(source); {
		i := strings.Index(query[start:], source)
		if i < 0 {
			return false
		}
		i += start
		before := i == 0 || !letterOrDigitAtEnd(query[:i])
		end := i + len(source)
		after := end == len(query) || !letterOrDigitAtStart(query[end:])
		if before && after {
			return true
		}
		start = i + 1
	}
	return false
}
func letterOrDigitAtEnd(s string) bool {
	last, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsLetter(last) || unicode.IsDigit(last)
}
func letterOrDigitAtStart(s string) bool {
	for _, r := range s {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	return false
}

func (index *SearchIndex) queryFeatures(query string) (map[string]float64, map[string]float64) {
	primary := map[string]float64{}
	han := map[string]float64{}
	for _, word := range searchTokens(query) {
		primary[word] = 1
	}
	for _, word := range hanFeatures(query, 128, 64) {
		han[word] = 1
	}
	keys := make([]string, 0, len(index.aliases))
	for key := range index.aliases {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	expansions := 0
	for _, source := range keys {
		if !aliasMatches(query, source) {
			continue
		}
		for _, target := range index.aliases[source] {
			for _, word := range searchTokens(target) {
				if expansions >= 64 {
					break
				}
				if primary[word] == 0 {
					primary[word] = .6
					expansions++
				}
			}
			for _, word := range hanFeatures(target, 64, 64) {
				if expansions >= 64 {
					break
				}
				if han[word] == 0 {
					han[word] = .6
					expansions++
				}
			}
		}
	}
	return primary, han
}
