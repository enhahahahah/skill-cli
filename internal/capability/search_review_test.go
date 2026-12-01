package capability

import (
	"reflect"
	"strings"
	"testing"
)

func TestReviewSearchAliasesPreserveExactIDsAndDeterministicOrder(t *testing.T) {
	caps := []Capability{
		{ID: "p.read", Description: "读取文档"},
		{ID: "p.remove", Description: "删除文档"},
		{ID: "p.lookup", Description: "lookup document"},
	}
	aliases := map[string][]string{"p.read": {"remove"}, "工单": {"document"}, "文档": {"lookup"}}
	index, err := NewSearchIndexWithAliases(caps, nil, aliases)
	if err != nil {
		t.Fatal(err)
	}
	got := index.Search("p.read")
	if len(got) != 1 || got[0].ID != "p.read" {
		t.Fatal("aliases overrode an exact operation ID", searchIDs(got))
	}
	reversed := append([]Capability(nil), caps...)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	other, err := NewSearchIndexWithAliases(reversed, nil, aliases)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"读取文档", "文档", "工单", "不存在", ""} {
		if !reflect.DeepEqual(searchIDs(index.Search(query)), searchIDs(other.Search(query))) {
			t.Fatalf("input order changed ranking for %q", query)
		}
	}
}

func TestReviewAliasExpansionAndHanFeatureLimits(t *testing.T) {
	// An English alias is a literal bounded phrase, not an executable expression
	// or a match inside a different English word.
	index, err := NewSearchIndexWithAliases([]Capability{{ID: "p.find", Description: "lookup"}}, nil, map[string][]string{"issue": {"lookup"}, "lookup": {"delete"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := index.Search("reissue"); len(got) != 0 {
		t.Fatal("substring activated an English alias", searchIDs(got))
	}
	primary, _ := index.queryFeatures("issue")
	if primary["lookup"] != .6 || primary["delete"] != 0 {
		t.Fatal("recursive or incorrect alias weighting", primary)
	}
	// Generate many unique bigrams to verify the bound rather than repeatedly
	// indexing one short phrase, whose natural deduplication would hide a leak.
	var unique strings.Builder
	for i := rune(0x4e00); i < 0x4e00+6000; i++ {
		unique.WriteRune(i)
	}
	got := hanFeatures(unique.String(), 4096, 2048)
	if len(got) != 2048 {
		t.Fatalf("feature bound: %d", len(got))
	}
	_, han := NewSearchIndex(nil, nil).queryFeatures(unique.String())
	if len(han) != 64 {
		t.Fatalf("query feature bound: %d", len(han))
	}
}
