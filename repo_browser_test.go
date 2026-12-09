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
	for i := 1; i <= dirPageSize+1; i++ {
		write(fmt.Sprintf("many/file-%03d", i), "page")
	}
	run("add", "--all")
	run("commit", "-qm", "First snapshot")
	first := run("rev-parse", "HEAD")
	run("branch", "feature/docs")
	hexBranch := strings.Repeat("f", 64)
	run("branch", hexBranch)
	write(document, newCode)
	write("binary.bin", "hello\x00changed")
	write("文档/猫", "unicode path content\n")
	if err := os.Chmod(filepath.Join(dir, "mode.sh"), 0755); err != nil {
		t.Fatal(err)
	}
	run("mv", "before name.txt", "renamed & final.txt")
	run("add", "--all")
	run("commit", "-qm", "Change the guide", "-m", "Explain <em>the change</em>.")
	changed := run("rev-parse", "HEAD")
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

	get(base, http.StatusOK, "docs", "binary.bin", "提交历史", "克隆", "Preview Author", current[:8], "dev")
	get((repoRequest{branch: "feature/docs"}).url(base), http.StatusOK, first[:8], "feature/docs")
	get((repoRequest{branch: hexBranch}).url(base), http.StatusOK, first[:8], hexBranch)
	get((repoRequest{revision: hexBranch}).url(base), http.StatusNotFound)
	newFile := get((repoRequest{revision: current, path: document}).url(base), http.StatusOK,
		"Current version", "代码路径", "快照", "复制代码", "复制路径")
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
	get((repoRequest{history: true, revision: current}).url(base), http.StatusOK, "提交历史", "Preview Author", current[:8], "下一页")
	get((repoRequest{history: true, revision: current, page: 2}).url(base), http.StatusOK, "First snapshot", first[:8], "上一页",
		"href=\""+base+"?rev="+first+"\"", "rev="+first+"&amp;view=commit")
	commitBody := get((repoRequest{commit: true, revision: changed}).url(base), http.StatusOK, "Change the guide", "变更文件",
		"Explain &lt;em&gt;the change&lt;/em&gt;.", first[:8], "[guide] &#43;#%.md", "浏览快照",
		"class=\"diff-added\"", "class=\"diff-removed\"", "&#43;&#43; looks like a patch header",
		"Old version &lt;em&gt;never HTML&lt;/em&gt;", "二进制文件发生变化", "文件模式发生变化，内容相同",
		"before name.txt", "renamed &amp; final.txt", "重命名", "文件内容未改变", "文档/猫", "unicode path content",
		"id=\"commit-sha\">"+changed+"</code>", "复制 SHA", "复制补丁")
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
