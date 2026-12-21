package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ulikunitz/xz"
)

type archiveFormat struct {
	extension string
	mediaType string
}

var archiveFormats = []archiveFormat{
	{"zip", "application/zip"},
	{"tar.gz", "application/gzip"},
	{"tar.xz", "application/x-xz"},
}

type archiveLink struct {
	Label, URL string
}

func sourceArchives(root, oid string) []archiveLink {
	if !validOID(oid) {
		return nil
	}
	links := make([]archiveLink, 0, len(archiveFormats))
	for _, format := range archiveFormats {
		link := extraURL(root, "archive", url.Values{"rev": {oid}, "format": {format.extension}})
		links = append(links, archiveLink{strings.ToUpper(format.extension), link})
	}
	return links
}

func parseArchiveFormat(params url.Values) (archiveFormat, bool) {
	if len(params["format"]) > 1 || len(params["rev"]) != 1 {
		return archiveFormat{}, false
	}
	name := strings.ToLower(params.Get("format"))
	switch name {
	case "", "gz": // Older links omitted the format.
		name = "tar.gz"
	case "xz":
		name = "tar.xz"
	}
	for _, format := range archiveFormats {
		if name == format.extension {
			return format, true
		}
	}
	return archiveFormat{}, false
}

// Buffer only the beginning of the response so a failed Git command need
// not produce a successful download with no content.
type archiveResponse struct {
	http.ResponseWriter
	started bool
}

func (w *archiveResponse) Write(p []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(p)
}

func (a *app) writeArchive(w http.ResponseWriter, ctx context.Context, repo repository, name, oid string, format archiveFormat) {
	// LZMA needs substantially more CPU and memory than deflate. Avoid
	// queueing behind a busy compressor while holding the repository gate.
	if format.extension == "tar.xz" {
		select {
		case a.xzDownloads <- struct{}{}:
			defer func() { <-a.xzDownloads }()
		default:
			w.Header().Set("Retry-After", "5")
			http.Error(w, "XZ 压缩繁忙，请稍后重试或选择其他格式。", http.StatusServiceUnavailable)
			return
		}
	}

	out := &archiveResponse{ResponseWriter: w}
	buffer := bufio.NewWriterSize(out, 32<<10)
	var compressor io.WriteCloser
	gitFormat := "tar"
	switch format.extension {
	case "zip":
		gitFormat = "zip"
	case "tar.gz":
		compressor = gzip.NewWriter(buffer)
	case "tar.xz":
		writer, err := (xz.WriterConfig{DictCap: 1 << 20}).NewWriter(buffer)
		if err != nil {
			a.webError(w, err)
			return
		}
		compressor = writer
	}

	// Git reads the immutable tree directly and applies export-ignore and
	// export-subst consistently. No checkout or plaintext archive on disk.
	cmd := repo.git.command(ctx, "--no-replace-objects", "--git-dir="+repo.dir, "archive", "--format="+gitFormat, "--prefix="+name+"/", oid)
	cmd.Stdout = buffer
	if compressor != nil {
		cmd.Stdout = compressor
	}
	w.Header().Set("Content-Type", format.mediaType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.%s"`, name, oid[:8], format.extension))
	err := cmd.Run()
	if err == nil && compressor != nil {
		err = compressor.Close()
	}
	if err == nil {
		err = buffer.Flush()
	}
	if err == nil || ctx.Err() != nil {
		return
	}
	if out.started {
		// Do not send a normal HTTP end-of-stream for a truncated download.
		a.log.Printf("stream Git archive: %v", err)
		panic(http.ErrAbortHandler)
	}
	w.Header().Del("Content-Disposition")
	w.Header().Del("Content-Type")
	a.webError(w, err)
}
