package capability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestChineseRetrievalPrecisionRecall(t *testing.T) {
	// Frozen action/object pairs: a single relevant operation per query. These
	// assertions measure retrieval, not whether an LLM executes the tool correctly.
	objects := []string{"文档", "表格", "日历", "任务", "邮件", "仓库", "图片", "订单", "合同", "项目"}
	actions := []string{"创建", "读取", "删除"}
	caps := []Capability{}
	for i, object := range objects {
		for j, action := range actions {
			caps = append(caps, Capability{ID: fmt.Sprintf("p.op%d_%d", i, j), Description: action + object + "内容"})
		}
	}
	index := NewSearchIndex(caps, nil)
	top1, recall := 0, 0
	for i, object := range objects {
		for j, action := range actions {
			query := action + object
			want := fmt.Sprintf("p.op%d_%d", i, j)
			got := index.Search(query)
			if len(got) > 0 && got[0].ID == want {
				top1++
			}
			for k, c := range got {
				if k < 5 && c.ID == want {
					recall++
					break
				}
			}
		}
	}
	if top1 != 30 || recall != 30 {
		t.Fatalf("top1=%d/30 recall@5=%d/30", top1, recall)
	}
	// Each query shares at most a single bigram with its distractor. No corpus-
	// dependent relaxation: 人工智能 must not match a catalog of 智能手机 alone.
	negatives := [][2]string{{"人工智能", "智能手机"}, {"开发票", "开发文档"}, {"删除文档", "读取文档"}, {"创建订单", "读取订单"}, {"下载图片", "上传图片"}, {"任务状态", "仓库状态"}, {"日历事件", "日历权限"}, {"邮件附件", "邮件地址"}, {"查询合同", "签署合同"}, {"项目管理", "用户管理"}, {"文", "文档内容"}, {"单", "订单内容"}, {"图", "图片内容"}, {"天气预报", "删除文档"}, {"支付账单", "读取邮件"}}
	for _, pair := range negatives {
		if got := NewSearchIndex([]Capability{{ID: "p.distractor", Description: pair[1]}}, nil).Search(pair[0]); len(got) != 0 {
			t.Errorf("%q incorrectly matches %q: %v", pair[0], pair[1], searchIDs(got))
		}
	}
	t.Logf("frozen lexical fixture: Top1=%d/30 Recall@5=%d/30 hard-negative rejection=%d/%d", top1, recall, len(negatives), len(negatives))
}

func TestChineseMixedAndExact(t *testing.T) {
	caps := []Capability{{ID: "docs.read", Description: "读取GitHub仓库文档"}, {ID: "docs.delete", Description: "删除文档"}}
	index := NewSearchIndex(caps, nil)
	for _, q := range []string{"读取文档", "GitHub仓库", "docs.read", "read"} {
		got := index.Search(q)
		if len(got) == 0 || got[0].ID != "docs.read" {
			t.Errorf("%q: %v", q, searchIDs(got))
		}
	}
	if got := searchTokens("读取GitHub文档"); !reflect.DeepEqual(got, []string{"读取", "git", "hub", "文档"}) {
		t.Fatal(got)
	}
}

func TestSearchAliasSemanticsAndBounds(t *testing.T) {
	caps := []Capability{{ID: "p.find", Description: "issue lookup"}, {ID: "p.third", Description: "ticket unrelated"}}
	aliases := map[string][]string{"工单": {"issue"}, "issue": {"ticket"}}
	index, err := NewSearchIndexWithAliases(caps, nil, aliases)
	if err != nil {
		t.Fatal(err)
	}
	aliases["工单"][0] = "ticket" // index must own its snapshot
	got := index.Search("工单")
	if len(got) != 1 || got[0].ID != "p.find" {
		t.Fatal(searchIDs(got))
	}
	if len(NewSearchIndex(caps, nil).Search("工单")) != 0 {
		t.Fatal("implicit translation")
	}
	if aliasMatches("reissue", "issue") || !aliasMatches("find issue now", "issue") {
		t.Fatal("alias word boundary")
	}
	if len(index.Search("不存在")) != 0 {
		t.Fatal("unrelated alias")
	}
	primary, han := index.queryFeatures("工单")
	if primary["ticket"] != 0 || primary["issue"] != .6 || len(han) != 1 {
		t.Fatal(primary, han)
	}
	invalid := []map[string][]string{{"": {"issue"}}, {"a": {}}, {"a": {"x", "X"}}, {"A": {"x"}, "a": {"y"}}, {"a\n": {"x"}}, {"a": {strings.Repeat("字", 65)}}, {"a": {"1", "2", "3", "4", "5"}}}
	many := map[string][]string{}
	for i := 0; i < 129; i++ {
		many[fmt.Sprint(i)] = []string{"target"}
	}
	invalid = append(invalid, many)
	total := map[string][]string{}
	for i := 0; i < 100; i++ {
		total[fmt.Sprint(i)] = []string{strings.Repeat("字", 64)}
	}
	invalid = append(invalid, total)
	for _, m := range invalid {
		if ValidateSearchAliases(m) == nil {
			t.Fatal("accepted invalid aliases")
		}
	}
	expansion := map[string][]string{}
	query := ""
	for i := 0; i < 100; i++ {
		s := fmt.Sprintf("s%d", i)
		query += s + " "
		expansion[s] = []string{fmt.Sprintf("target%d", i)}
	}
	bounded, _ := NewSearchIndexWithAliases(nil, nil, expansion)
	p, h := bounded.queryFeatures(query)
	added := 0
	for _, weight := range p {
		if weight < 1 {
			added++
		}
	}
	for _, weight := range h {
		if weight < 1 {
			added++
		}
	}
	if added > 64 {
		t.Fatal(added)
	}
	huge := NewSearchIndex([]Capability{{ID: "p.a", Description: strings.Repeat("人工智能文档处理", 10000)}}, nil)
	if len(huge.docs[0].han) > maxHanFeatures {
		t.Fatal("unbounded index")
	}
}

func TestSearchAliasesConfigAndRuntime(t *testing.T) {
	raw := `{"search_aliases":{"工单":["document"]},"providers":{"test":{"type":"http","url":"https://example.com","description":"document lookup"}}}`
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	r := New(cfg, 1<<20)
	defer r.Close()
	r.providers["test"] = &rankedFixture{}
	for _, req := range []Request{{Action: "search", Query: "工单"}, {Action: "search", Query: "工单", ProvidersOnly: true}} {
		data, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if reflect.ValueOf(data).Len() == 0 {
			t.Fatalf("alias not wired for %+v", req)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, raw) }))
	defer server.Close()
	if _, err := LoadConfig(server.URL); err == nil {
		t.Fatal("remote aliases accepted")
	}
}
