package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

// Test against the browser fixture after v1 has moved away from its release.
func checkSourceArchives(t *testing.T, a *app, root string, member, stranger *http.Cookie, versions, release, tag, document, oldCode string) {
	t.Helper()
	versions = html.UnescapeString(versions)
	snapshot := html.UnescapeString(webRequest(t, a, "GET", root+"?rev="+release, nil, member).Body.String())
	for _, tc := range []struct{ ext, mime string }{
		{"zip", "application/zip"}, {"tar.gz", "application/gzip"}, {"tar.xz", "application/x-xz"},
	} {
		t.Run("download-"+tc.ext, func(t *testing.T) {
			getURL := func(oid string) string {
				return root + "?" + url.Values{"view": {"archive"}, "rev": {oid}, "format": {tc.ext}}.Encode()
			}
			link := getURL(release)
			if !strings.Contains(snapshot, link) || !strings.Contains(versions, link) || !strings.Contains(versions, getURL(tag)) {
				t.Fatal("missing snapshot, release or updated tag archive link")
			}
			if got := webRequest(t, a, "GET", link, nil, stranger); got.Code != 404 || got.Header().Get("Content-Disposition") != "" {
				t.Fatal("unauthorized user could download private repository")
			}
			res := webRequest(t, a, "GET", link, nil, member)
			if res.Code != 200 || res.Header().Get("Content-Type") != tc.mime || res.Header().Get("Content-Disposition") != `attachment; filename="example-`+release[:8]+"."+tc.ext+`"` {
				t.Fatalf("unexpected status or headers: %d %v", res.Code, res.Header())
			}
			files := readSourceArchive(t, tc.ext, res.Body.Bytes(), release)
			if files["example/"+document] != oldCode || files["example/binary.bin"] != "hello\x00world" {
				t.Fatal("wrong snapshot or modified file contents")
			}
			if _, ok := files["example/readme.MD"]; ok {
				t.Fatal("release followed moved tag")
			}
			for name := range files {
				if !strings.HasPrefix(name, "example/") || strings.Contains(name, "/.git/") {
					t.Fatalf("unexpected path %q", name)
				}
			}
		})
	}
	for _, format := range []string{"rar", "--help", "zip&format=xz", "zip&rev=" + tag} {
		r := webRequest(t, a, "GET", root+"?view=archive&rev="+release+"&format="+format, nil, member)
		if r.Code != 400 || r.Header().Get("Content-Disposition") != "" {
			t.Fatalf("accepted %s", format)
		}
	}
	if res := webRequest(t, a, "GET", root+"?view=archive&rev=HEAD&format=zip", nil, member); res.Code != 404 {
		t.Fatal("unpinned archive")
	}
}

func readSourceArchive(t *testing.T, ext string, raw []byte, oid string) map[string]string {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{}
	data := bytes.NewReader(raw)
	if ext == "zip" {
		z, err := zip.NewReader(data, int64(len(raw)))
		must(err)
		if z.Comment != oid {
			t.Fatalf("ZIP commit %q, want %s", z.Comment, oid)
		}
		for _, f := range z.File {
			in, err := f.Open()
			must(err)
			b, err := io.ReadAll(in)
			must(err)
			must(in.Close())
			files[f.Name] = string(b)
		}
		return files
	}
	var in io.Reader
	if ext == "tar.gz" {
		gz, err := gzip.NewReader(data)
		must(err)
		defer gz.Close()
		in = gz
	} else {
		x, err := xz.NewReader(data)
		must(err)
		in = x
	}
	tr := tar.NewReader(in)
	var commit string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		must(err)
		if h.Typeflag == tar.TypeXGlobalHeader {
			commit = h.PAXRecords["comment"]
			continue
		}
		b, err := io.ReadAll(tr)
		must(err)
		files[h.Name] = string(b)
	}
	_, err := io.Copy(io.Discard, in) // Also validate the compression trailer.
	must(err)
	if commit != oid {
		t.Fatalf("TAR commit %q, want %s", commit, oid)
	}
	return files
}

func TestArchiveAliases(t *testing.T) {
	for query, ext := range map[string]string{"": "tar.gz", "gz": "tar.gz", "xz": "tar.xz", "ZIP": "zip"} {
		f, ok := parseArchiveFormat(url.Values{"rev": {"revision"}, "format": {query}})
		if !ok || f.extension != ext {
			t.Fatalf("unexpected format %q", query)
		}
	}
}

func TestArchiveFailureAndCapacity(t *testing.T) {
	// A missing executable simulates Git failing before it starts writing.
	git := gitTools{git: t.TempDir() + "/missing-git"}
	a := newApp(nil, git, "127.0.0.1:8080", log.New(io.Discard, "", 0))
	download := func(format archiveFormat) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.writeArchive(w, context.Background(), repository{git: git}, "example", strings.Repeat("a", 40), format)
		if w.Header().Get("Content-Disposition") != "" {
			t.Fatal("error served as a download")
		}
		return w
	}
	for _, f := range archiveFormats {
		if w := download(f); w.Code != http.StatusInternalServerError || len(a.xzDownloads) != 0 {
			t.Fatalf("%s: unexpected response or leaked slot after Git failure: %d", f.extension, w.Code)
		}
	}
	for len(a.xzDownloads) < cap(a.xzDownloads) {
		a.xzDownloads <- struct{}{}
	}
	for _, f := range archiveFormats {
		w := download(f)
		if f.extension == "tar.xz" {
			if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
				t.Fatal("busy XZ compressor did not provide a retry response")
			}
		} else if w.Code != http.StatusInternalServerError {
			t.Fatalf("XZ capacity affected %s", f.extension)
		}
	}
}
