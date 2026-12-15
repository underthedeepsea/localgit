package main

import (
	"bytes"
	"html"
	"strings"
	"testing"
)

func TestReleaseHeading(t *testing.T) {
	title := "Orbit v0.4.0 · 更新"
	doc := releaseDocument(title, "## Orbit v0.4.0\n\n正文\n\n### 安装", "", repoRequest{}, "release")
	if doc.TitleID != "release-heading-orbit-v040" || len(doc.Headings) != 1 || len(doc.Blocks) != 2 || doc.Blocks[0].Kind != "p" {
		t.Fatalf("duplicate heading not merged: %+v", doc)
	}
	for _, notes := range []string{"## Orbit v0.4\n\n正文", "## **Orbit v0.4.0**\n\n正文", "## Orbit v0.4.0"} {
		if d := releaseDocument(title, notes, "", repoRequest{}, "release"); d.TitleID != "" {
			t.Errorf("unrelated heading merged: %s", notes)
		}
	}
}

func TestMarkdownBody(t *testing.T) {
	oid := strings.Repeat("a", 40)
	render := func(content string) string {
		t.Helper()
		doc := renderDocument(content, "/repos/a/project", repoRequest{revision: oid, path: "docs/README.md"}, "readme")
		var output bytes.Buffer
		if err := pages.ExecuteTemplate(&output, "markdown-body", doc); err != nil {
			t.Fatal(err)
		}
		return output.String()
	}
	table := "|平台|说明|\n|:--|--:|\n|macOS|**Apple** `M1`|\n|Linux|a\\|b|"
	cases := []struct {
		name, content string
		want          []string
	}{
		{"headings", "# 开始\n\n## 开始\n\n[跳转](#开始-1)", []string{`id="readme-heading-开始"`, `id="readme-heading-开始-1"`, "#readme-heading-%E5%BC%80%E5%A7%8B-1"}},
		{"table", table, []string{"<table>", "<thead><tr>", `<td class="align-right">`, "<strong>Apple</strong> <code>M1</code>", "a|b"}},
		{"nested tasks", "- [x] done\n  - [ ] **nested**\n- ~~old~~", []string{"disabled checked", "<strong>nested</strong>", "<del>old</del>", "<ul><li>"}},
		{"fence", "~~~go\n\tfmt.Println(\"<&>\")\n~~~", []string{`data-lang="go"`, "\tfmt.Println(", "&lt;&amp;&gt;", "复制代码"}},
		{"note", "> [!NOTE]\n> Read **this**.\n\n---", []string{`data-note="NOTE"`, "<strong>this</strong>", "<hr>"}},
		{"links", "[**本地**](../main.go#L3) [next](guide.md#intro) ![photo](img.png)\n\n[site][external]\n\n[external]: https://example.com", []string{"path=main.go&amp;rev=" + oid + "#L3", "<strong>本地</strong></a>", "docs%2Fguide.md", "readme-heading-intro", "docs%2Fimg.png", "view=doc-image", "https://example.com"}},
		{"breaks", "_emphasis_  \nnext &amp; end", []string{"<em>emphasis</em><br>next &amp; end"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := render(tc.content)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in %s", want, out)
				}
			}
		})
	}
	unsafe := render("<script>bad()</script>\n\n![external](https://example.org/file.png) [outside](../../other.md) [bad](javascript:alert(1)) [encoded](javascript&#58;alert) [link](//other.net) ![svg](test.svg)\n\n<img src=x onerror=bad()>")
	for _, reject := range []string{"<script", "<img", "<svg", "javascript:", "example.org", "other.net", "outside</a>", "ZgotmplZ"} {
		if strings.Contains(unsafe, reject) {
			t.Errorf("unsafe output %s", unsafe)
		}
	}
	if !strings.Contains(unsafe, html.EscapeString("<script>bad()</script>")) {
		t.Fatal("literal HTML was lost")
	}
}
