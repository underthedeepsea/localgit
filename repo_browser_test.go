package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryBrowser(t *testing.T) {
	store := testStore(t)
	git, err := findGit()
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(store, git, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	for _, owner := range []string{"alice", "bobby"} {
		if err := store.createRepo(context.Background(), git, owner, "example"); err != nil {
			t.Fatal(err)
		}
	}
	begin := func(user string) *http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		if err := a.sessions.start(w, request(t, a.addr, "/repos"), user); err != nil {
			t.Fatal(err)
		}
		return responseCookie(t, w, sessionCookie)
	}
	session := begin("alice")
	base := "/repos/alice/example"
	get := func(path string, status int, want ...string) string {
		t.Helper()
		response := webRequest(t, a, http.MethodGet, path, nil, session)
		body := response.Body.String()
		if response.Code != status {
			t.Fatalf("%s: status %d, want %d\n%s", path, response.Code, status, body)
		}
		for _, part := range want {
			if !strings.Contains(body, part) {
				t.Fatalf("%s: body does not contain %q\n%s", path, part, body)
			}
		}
		return body
	}
	get(base, http.StatusOK, "暂无可浏览分支", "HEAD:refs/heads/main")

	dir := t.TempDir()
	runOutput := func(args ...string) []byte {
		t.Helper()
		cmd := git.command(context.Background(), append([]string{"-C", dir}, args...)...)
		output, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				t.Fatalf("git %v: %v\n%s", args, err, exit.Stderr)
			}
			t.Fatalf("git %v: %v", args, err)
		}
		return output
	}
	run := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(string(runOutput(args...)))
	}
	run("init", "-q", "-b", "dev")
	run("config", "user.name", "Preview Author")
	run("config", "user.email", "test@example.invalid")
	write := func(path, value string) {
		t.Helper()
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const document = "docs/[guide] +#%.md"
	const oldCode = "Old version <em>never HTML</em>\r\n\r\n\tKeep indentation\r\n"
	const newCode = "\uFEFFCurrent version\r\n\t++ looks like a patch header"
	write(document, oldCode)
	write("binary.bin", "hello\x00world")
	write("oversize.txt", strings.Repeat("x", fileLimit+1))
	write("mode.sh", "echo hello\n")
	write("before name.txt", "unique renamed content\n")
	write("becomes-directory", "old parent marker\n")
	write("becomes-file/child", "old child marker\n")
	if err := os.Symlink("/a-path-outside-the-repository", filepath.Join(dir, "external-link")); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= findResultLimit+1; i++ {
		write(fmt.Sprintf("many/file-%03d", i), "page")
	}
	run("add", "--all")
	run("commit", "-qm", "First snapshot")
	first := run("rev-parse", "HEAD")
	run("branch", "feature/docs")
	hexBranch := strings.Repeat("f", 64)
	run("branch", hexBranch)
	write(document, newCode)
	write("readme.MD", "# Usage for C#\n\n- **Install** the example\n- [open the guide](<./docs/%5Bguide%5D%20%2B%23%25.md#L2>)\n\n"+
		"1. first step\n2. second step\n\n> Keep this note\n\n[Jump](#usage-for-c)\n\n"+
		"![Remote image text](https://images.example.invalid/guide.png)\n\n"+
		"<img src=\"https://images.example.invalid/raw.png\"><script>not executable</script>\n\n"+
		"[Blocked script](javascript:alert%281%29)\n\n"+
		"\x60\x60\x60go\n\tprintln(\"hello\")\n\x60\x60\x60\n")
	write("binary.bin", "hello\x00changed")
	write("文档/猫", "unicode path content\n")
	if err := os.Chmod(filepath.Join(dir, "mode.sh"), 0755); err != nil {
		t.Fatal(err)
	}
	run("mv", "before name.txt", "renamed & final.txt")
	run("add", "--all")
	run("commit", "-qm", "Change the guide", "-m", "Explain <em>the change</em>.")
	changed := run("rev-parse", "HEAD")
	searchBranch := "feature/notes\u200b"
	run("branch", searchBranch)
	run("rm", "-q", "becomes-directory", "becomes-file/child")
	write("becomes-directory/child", "new child marker\n")
	write("becomes-file", "new parent marker\n")
	run("add", "--all")
	run("commit", "-qm", "Replace files and directories")
	replaced := run("rev-parse", "HEAD")
	for i := 1; i < logPageSize; i++ {
		run("commit", "--allow-empty", "-qm", fmt.Sprintf("Commit %02d", i))
	}
	current := run("rev-parse", "HEAD")
	run("branch", "merge-preview")
	run("checkout", "-qb", "merge-topic")
	write("topic.txt", "merge content\n")
	run("add", "topic.txt")
	run("commit", "-qm", "Topic")
	topic := run("rev-parse", "HEAD")
	run("checkout", "-q", "merge-preview")
	run("merge", "-q", "--no-ff", "-m", "Merge topic", "merge-topic")
	merged := run("rev-parse", "HEAD")
	run("push", "--all", store.repoPath("alice", "example"))
	run("tag", "v1", first)
	run("tag", "-a", "v2", current, "-m", "Annotated version")
	run("push", "--tags", store.repoPath("alice", "example"))
	visualURL := base + "?user=alice&version=0&path=" + url.QueryEscape(document) + "&rev=" + changed
	get(visualURL+"&view=journey", 200, first, changed, "Change the guide")
	get(visualURL+"&view=frame&from="+first, 200, "Current version", `"Added":[1,2]`, `"Removed":[1,2,3]`)
	get(visualURL+"&view=frame&from=bad", 404)
	get(base+"?user=alice&version=0&view=frame&path=binary.bin&rev="+first, 200, "二进制")
	get(base+"?user=alice&version=0&view=tip&branch=dev&from="+first, 200, current, document)
	get(base+"?user=bobby&version=0&view=tip", 404)
	get(base+"?user=alice&version=999&view=tip", 409)
	if res := webRequest(t, a, http.MethodGet, visualURL+"&view=frame", nil, begin("bobby")); res.Code != 404 {
		t.Fatalf("file frame requested without membership: %d", res.Code)
	}
	get(base+"?view=history", 200, "三维分支图", "merge-topic", merged, topic, "/static/graph.js")
	tagPage := webRequest(t, a, http.MethodGet, base+"?view=tags", nil, session)
	get(base+"?view=tags", http.StatusOK, "v1", "v2", "附注标签", "轻量标签", "下载源码")
	csrf := responseCookie(t, tagPage, csrfCookie)
	previewForm := url.Values{"csrf": {csrf.Value}, "tag": {"v1"}, "notes": {"## 示例\n\n- **预览**\n- [说明](mode.sh#L1)"}}
	dryRun := webRequest(t, a, http.MethodPost, base+"?view=release-preview", previewForm, session, csrf)
	if dryRun.Code != http.StatusOK || !strings.Contains(dryRun.Body.String(), "<strong>预览</strong>") || !strings.Contains(dryRun.Body.String(), first+"#L1") || dryRun.Header().Get("X-Orbit-Preview") != "markdown" {
		t.Fatalf("release preview %d %s", dryRun.Code, dryRun.Body.String())
	}
	if strings.Contains(get(base+"?view=tags", 200), "draft-heading-") {
		t.Fatal("preview saved a release")
	}
	publish := webRequest(t, a, http.MethodPost, base+"?view=tags",
		url.Values{"csrf": {csrf.Value}, "tag": {"v1"}, "title": {"Initial release"}, "notes": {"<b>Preview notes</b>\n\n## Release notes\n\n**Ready** [file](mode.sh#L1)"}}, session, csrf)
	if publish.Code != http.StatusSeeOther {
		t.Fatalf("publish release: %d %s", publish.Code, publish.Body)
	}
	run("tag", "-f", "v1", current)
	run("push", "--force", store.repoPath("alice", "example"), "refs/tags/v1")
	versions := get(base+"?view=tags", http.StatusOK, "Initial release", first, "&lt;b&gt;Preview notes&lt;/b&gt;", "<strong>Ready</strong>", first+"#L1", "-heading-release-notes")
	checkSourceArchives(t, a, base, session, begin("bobby"), versions, first, current, document, oldCode)
	archive := webRequest(t, a, http.MethodGet, base+"?view=archive&rev="+first, nil, session)
	if archive.Code != http.StatusOK || archive.Header().Get("Content-Type") != "application/gzip" || archive.Body.Len() < 100 {
		t.Fatalf("archive: %d, %d bytes", archive.Code, archive.Body.Len())
	}
	comparison := webRequest(t, a, http.MethodGet, base+"?view=compare&base=branch:feature%2Fdocs&head=tag:v2&file=2", nil, session)
	if comparison.Code != http.StatusSeeOther ||
		!strings.Contains(comparison.Header().Get("Location"), "base="+first+"&file=2&head="+current) {
		t.Fatalf("compare alias did not pin both sides: %d %s", comparison.Code, comparison.Header().Get("Location"))
	}
	get(base+"?view=compare&base="+first+"&head="+current, http.StatusOK, "版本比较", "逐行差异", "复制补丁")
	get(base+"?view=compare&base=tag:missing&head="+current, http.StatusBadRequest, "找不到")

	get(base+"?view=tour", http.StatusOK, "开始连播", "三维分支图", "/static/tour.js", "历史回放", merged)
	pinned := get(base+"?view=tour&rev="+first, http.StatusOK, first, "First snapshot", "tour-new")
	if strings.Contains(pinned, merged) || strings.Contains(pinned, "Change the guide") {
		t.Fatal("the tour projected newer commits into a pinned snapshot")
	}
	get(base+"?view=tour&rev=bad", http.StatusNotFound)
	if res := webRequest(t, a, http.MethodGet, base+"?view=tour", nil, begin("bobby")); res.Code != http.StatusNotFound {
		t.Fatal("tour bypassed repository membership")
	}

	rootPage := get(base, http.StatusOK, "docs", "binary.bin", "提交历史", "克隆", "Preview Author", current[:8], "dev",
		"目录星图", "/static/directory.js", "仓库巡览",
		"class=\"panel readme-pane\"", "Usage for C#", "readme-heading-usage-for-c", "<strong>Install</strong>",
		"<ol><li>first step</li><li>second step</li></ol>", "<blockquote>Keep this note</blockquote>",
		"open the guide</a>", "rev="+current+"#L2", "Remote image text", "&lt;script&gt;not executable&lt;/script&gt;",
		"Blocked script", "println", "查看源文件")
	for _, forbidden := range []string{"<img src=", "<script>not executable", `href="javascript:`, "images.example.invalid/guide.png"} {
		if strings.Contains(rootPage, forbidden) {
			t.Fatalf("README rendered unsafe markup %q", forbidden)
		}
	}
	beforeReadme := get((repoRequest{branch: "feature/docs"}).url(base), http.StatusOK, first[:8], "feature/docs")
	if strings.Contains(beforeReadme, "readme-pane") {
		t.Fatal("README appeared in a snapshot before it was added")
	}
	get((repoRequest{branch: hexBranch}).url(base), http.StatusOK, first[:8], hexBranch)
	get((repoRequest{revision: hexBranch}).url(base), http.StatusNotFound)
	newFile := get((repoRequest{revision: current, path: document}).url(base), http.StatusOK,
		"Current version", "代码路径", "快照", "复制源码", "复制路径", "复制永久链接",
		`id="L1"`, `id="L2"`, `data-line="2" tabindex="-1"`, `data-permalink="/repos/alice/example?path=`)
	assertCopyPayload(t, newFile, "file-code", newCode)
	assertCopyPayload(t, newFile, "file-path", document)
	body := get((repoRequest{revision: first, path: document}).url(base), http.StatusOK,
		"Old version &lt;em&gt;never HTML&lt;/em&gt;", "Keep indentation", "line-number")
	if strings.Contains(body, "<em>never HTML</em>") {
		t.Fatal("file content rendered as HTML")
	}
	assertCopyPayload(t, body, "file-code", oldCode)
	get((repoRequest{revision: current, path: "docs"}).url(base), http.StatusOK,
		"[guide] &#43;#%.md", "path=docs%2F%5Bguide%5D&#43;%2B%23%25.md")
	binaryCode := get((repoRequest{revision: current, path: "binary.bin"}).url(base), http.StatusOK, "文件是二进制", "复制路径")
	largeCode := get((repoRequest{revision: current, path: "oversize.txt"}).url(base), http.StatusOK, "超过 256 KiB", "复制路径")
	for _, page := range []string{binaryCode, largeCode} {
		if strings.Contains(page, `data-copy="file-code"`) {
			t.Fatal("unpreviewable file exposed a code copy button")
		}
	}
	get((repoRequest{revision: current, path: "external-link"}).url(base), http.StatusOK, "符号链接", "/a-path-outside-the-repository")
	get((repoRequest{revision: current, path: "many"}).url(base), http.StatusOK, "下一页", "file-060")
	get((repoRequest{revision: current, path: "many", page: 2}).url(base), http.StatusOK, "上一页", "file-061")
	get((repoRequest{revision: first, find: true, query: "DOCS/[GUIDE]"}).url(base), http.StatusOK,
		"查找文件", "docs/[guide] &#43;#%.md", "path=docs%2F%5Bguide%5D&#43;%2B%23%25.md&amp;rev="+first)
	pinnedBranch := repoRequest{branch: searchBranch, revision: first}
	branchField := `name="branch" value="` + searchBranch + `"`
	get(pinnedBranch.url(base), http.StatusOK, branchField)
	branchSearch := pinnedBranch
	branchSearch.find, branchSearch.query = true, "DOCS/[GUIDE]"
	searchPage := html.UnescapeString(get(branchSearch.url(base), http.StatusOK, branchField, "查看最新"))
	pinnedBranch.path = document
	oldHit := pinnedBranch.url(base)
	latestBranch := (repoRequest{branch: searchBranch}).url(base)
	for _, href := range []string{oldHit, latestBranch} {
		if !strings.Contains(searchPage, `href="`+href+`"`) {
			t.Fatalf("search omitted branch-aware link %q", href)
		}
	}
	sidebar := html.UnescapeString(get(oldHit, http.StatusOK, "Old version", branchField,
		"文件树", "专注阅读", "自动换行", "/static/source.js"))
	sibling := repoRequest{branch: searchBranch, revision: first, path: "before name.txt"}
	if !strings.Contains(sidebar, `href="`+sibling.url(base)+`"`) || strings.Contains(sidebar, "renamed & final.txt") {
		t.Fatal("file tree did not preserve the pinned branch and commit")
	}
	get(latestBranch, http.StatusOK, changed[:8], "Change the guide")
	branchSearch.branch = "deleted-branch"
	if page := get(branchSearch.url(base), http.StatusOK, "docs/[guide]"); strings.Contains(page, `name="branch"`) {
		t.Fatal("deleted branch leaked into the search form")
	}
	get((repoRequest{revision: first, find: true, query: "readme"}).url(base), http.StatusOK, "没有找到")
	get((repoRequest{revision: current, find: true, query: "README"}).url(base), http.StatusOK, "readme.MD")
	get((repoRequest{revision: current, find: true, query: "MANY/FILE-"}).url(base), http.StatusOK, "最多显示 100 个", "file-100")
	get((repoRequest{revision: current, find: true, query: strings.Repeat("查", 70)}).url(base), http.StatusOK, "没有找到")
	get((repoRequest{revision: current, find: true, query: "文档/猫"}).url(base), http.StatusOK, "文档/猫")
	get((repoRequest{history: true, revision: current}).url(base), http.StatusOK, "提交历史", "Preview Author", current[:8], "下一页")
	get((repoRequest{history: true, revision: merged}).url(base), http.StatusOK,
		"本页提交关系图", `data-oid="`+merged+`" data-parents="`+current+" "+topic+`"`, "/static/pulse.js")
	get((repoRequest{history: true, revision: current, page: 2}).url(base), http.StatusOK, "First snapshot", first[:8], "上一页",
		"href=\""+base+"?rev="+first+"\"", "rev="+first+"&amp;view=commit")
	commitBody := get((repoRequest{commit: true, revision: changed}).url(base), http.StatusOK, "Change the guide", "变更文件",
		"Explain &lt;em&gt;the change&lt;/em&gt;.", first[:8], "[guide] &#43;#%.md", "浏览快照",
		"class=\"diff-added\"", "class=\"diff-removed\"", "&#43;&#43; looks like a patch header",
		"Old version &lt;em&gt;never HTML&lt;/em&gt;", "二进制文件发生变化", "文件模式发生变化，内容相同",
		"before name.txt", "renamed &amp; final.txt", "重命名", "文件内容未改变", "文档/猫", "unicode path content",
		"id=\"commit-sha\">"+changed+"</code>", "复制 SHA", "复制补丁", "变更回放", "按变更行定位", "/static/replay.js")
	get((repoRequest{commit: true, revision: first}).url(base), http.StatusOK,
		"初始提交", "新增", "binary.bin", "当前展开前 6 个文件")
	binaryPatch := get((repoRequest{commit: true, revision: changed, file: 1}).url(base), http.StatusOK,
		"返回文件总览", "二进制文件发生变化", "aria-current=\"location\"")
	if strings.Contains(binaryPatch, `data-copy="patch-`) {
		t.Fatal("binary patch exposed a patch copy button")
	}
	get((repoRequest{commit: true, revision: changed, file: 300}).url(base), http.StatusNotFound)
	get((repoRequest{commit: true, revision: merged}).url(base), http.StatusOK,
		"与第一父提交", current[:8], topic[:8], "topic.txt", "merge content")
	bare := repository{git: git, dir: store.repoPath("alice", "example")}
	editedFiles, err := bare.commitChanges(context.Background(), first, changed)
	if err != nil {
		t.Fatal(err)
	}
	for i, change := range editedFiles {
		if change.NewPath == document {
			nativePatch := runOutput("--literal-pathspecs", "diff-tree", "-r", "--no-commit-id", "--no-ext-diff",
				"--no-textconv", "--patch", "--no-color", "-U3", "-M", "-l500", first, changed, "--", document)
			if !strings.Contains(string(nativePatch), "\\ No newline at end of file") {
				t.Fatal("test patch is missing the Git end-of-file marker")
			}
			assertCopyPayload(t, commitBody, fmt.Sprintf("patch-%d", i+1), string(nativePatch))
			break
		}
	}
	replacements, err := bare.commitChanges(context.Background(), changed, replaced)
	if err != nil {
		t.Fatal(err)
	}
	if len(replacements) != 4 {
		t.Fatalf("expected four directory/file replacements: %+v", replacements)
	}
	for i, change := range replacements {
		wanted := map[string]string{
			"becomes-directory": "old parent marker", "becomes-directory/child": "new child marker",
			"becomes-file/child": "old child marker", "becomes-file": "new parent marker",
		}
		name := change.NewPath
		if name == "" {
			name = change.OldPath
		}
		marker := wanted[name]
		body := get((repoRequest{commit: true, revision: replaced, file: i + 1}).url(base), http.StatusOK, marker)
		for name, other := range wanted {
			if other != marker && strings.Contains(body, other) {
				t.Fatalf("unrelated patch for %s leaked into %q", name, marker)
			}
		}
	}
	changes, err := bare.commitChanges(context.Background(), "", first)
	if err != nil {
		t.Fatal(err)
	}
	for i, change := range changes {
		if change.NewPath == "oversize.txt" {
			page := get((repoRequest{commit: true, revision: first, file: i + 1}).url(base), http.StatusOK, "差异超过 192 KiB")
			if strings.Contains(page, `data-copy="patch-`) {
				t.Fatal("oversize patch exposed a patch copy button")
			}
			break
		}
	}

	get((repoRequest{revision: current, path: "../auth.go"}).url(base), http.StatusNotFound)
	get((repoRequest{branch: "absent"}).url(base), http.StatusNotFound)
	get((repoRequest{revision: first[:8]}).url(base), http.StatusNotFound)
	get((repoRequest{revision: first, path: "does-not-exist"}).url(base), http.StatusNotFound)
	other := webRequest(t, a, http.MethodGet, (repoRequest{revision: first, path: document}).url(base), nil, begin("bobby"))
	if other.Code != http.StatusNotFound || strings.Contains(other.Body.String(), "Old version") {
		t.Fatalf("other account could access a private snapshot: %d", other.Code)
	}
	other = webRequest(t, a, http.MethodGet, (repoRequest{commit: true, revision: changed}).url(base), nil, begin("bobby"))
	if other.Code != http.StatusNotFound || strings.Contains(other.Body.String(), "Change the guide") {
		t.Fatalf("other account could access a private commit: %d", other.Code)
	}
	other = webRequest(t, a, http.MethodGet, (repoRequest{revision: current, find: true, query: "README"}).url(base), nil, begin("bobby"))
	if other.Code != http.StatusNotFound || strings.Contains(other.Body.String(), "readme.MD") {
		t.Fatalf("other account could search this private repository: %d", other.Code)
	}
	image := string([]byte{137, 80, 78, 71, 13, 10, 26, 10}) + "test"
	write("photo.png", image)
	write("nested/docs.md", "## Docs\n\n![photo](../photo.png)")
	write("fake.png", "<script>bad()</script>")
	write("jump/entry.go", "package jump\nimport \"study/shell/fib\"\n//line unrelated.go:8000\nfunc entry() {\n fib.Fib()\n other()\n}\n")
	write("jump/helper.go", "package jump\nfunc other() {}\n")
	write("fib/fib.go", "package fib\nfunc Fib() {}\n")
	run("add", "jump", "fib")
	run("add", "photo.png", "fake.png", "nested/docs.md")
	write("main.go", "package main\nfunc main() {}\n")
	run("add", "main.go")
	run("commit", "-qm", "First main")
	initialMain := run("rev-parse", "HEAD")
	write("go.mod", "module study/shell\n")
	write("fib/fib.go", "package fib\n\nfunc Fib() {}\n")
	run("add", "go.mod", "fib/fib.go")
	write("main.go", "package main\n// </script><script>alert(1)</script>\nfunc main() { nothing() }\n")
	run("commit", "-qam", "Updated main")
	run("push", store.repoPath("alice", "example"), "HEAD:refs/heads/tour-preview")
	imagePath := base + "?view=doc-image&rev=" + initialMain + "&path="
	img := webRequest(t, a, http.MethodGet, imagePath+"photo.png", nil, session)
	if img.Code != 200 || img.Header().Get("Content-Type") != "image/png" || img.Body.String() != image {
		t.Fatal("pinned image did not render")
	}
	if res := webRequest(t, a, http.MethodGet, imagePath+"photo.png", nil, begin("bobby")); res.Code != 404 {
		t.Fatal("private image leaked")
	}
	get(imagePath+"fake.png", 404)
	get(imagePath+"../photo.png", 404)
	get(base+"?rev="+initialMain+"&path=nested/docs.md", 200, "预览 Markdown", "view=doc-image", "readme-heading-docs")
	get(base+"?rev="+initialMain+"&path=jump/entry.go", 200, "跳转到代码块", "source-symbols", `"Start":4,"End":7`, `"fib.Fib"`, initialMain+"#L2", `"Candidate":true`, "jump/helper.go")
	currentJump := run("rev-parse", "HEAD")
	get(base+"?rev="+currentJump+"&path=jump/entry.go", 200, currentJump+"#L3", `"Candidate":false`)
	tour := get(base+"?view=tour&branch=tour-preview", 200, "tour-old", "tour-new", "main.go", initialMain[:8], `data-shot="time"`, `data-shot="diff"`)
	if strings.Contains(tour, "</script><script>alert(1)") {
		t.Fatal("tour embedded executable file contents")
	}
}

func assertCopyPayload(t *testing.T, page, target, want string) {
	t.Helper()
	if !strings.Contains(page, `data-copy="`+target+`"`) {
		t.Fatalf("%s is missing a copy button", target)
	}
	_, attribute, found := strings.Cut(page, `id="`+target+`" data-copy-base64="`)
	if !found {
		t.Fatalf("%s is missing its copy payload", target)
	}
	encoded, _, _ := strings.Cut(attribute, `"`)
	payload, err := base64.StdEncoding.DecodeString(html.UnescapeString(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != want {
		t.Fatalf("%s copied %q, want %q", target, payload, want)
	}
}
