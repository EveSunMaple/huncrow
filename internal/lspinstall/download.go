package lspinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/netproxy"
)

func installArchive(ctx context.Context, client *http.Client, a asset, staging string, report func(Progress)) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(staging), "download-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close(), os.Remove(file.Name())) }()

	size, err := downloadArchive(ctx, client, a, file, report)
	if err != nil {
		return fmt.Errorf("download archive: %w", err)
	}
	if report != nil {
		report(Progress{Stage: StageVerify})
	}
	if err := verifyArchive(ctx, file, a.sha256); err != nil {
		return fmt.Errorf("verify archive: %w", err)
	}
	if report != nil {
		report(Progress{Stage: StageExtract})
	}
	if err := extractArchive(ctx, file, size, a, staging); err != nil {
		return fmt.Errorf("extract archive: %w", err)
	}
	return ctx.Err()
}

func downloadArchive(ctx context.Context, client *http.Client, a asset, file *os.File, report func(Progress)) (size int64, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Huncrow")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return 0, archiveNetworkError(err)
	}
	defer func() { err = errors.Join(err, archiveNetworkError(resp.Body.Close())) }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total < 0 {
		total = a.size
	}
	counter := &downloadProgress{writer: file, report: report, total: total}
	counter.notify()
	return io.Copy(counter, archiveReader{ctx, archiveNetworkReader{resp.Body}})
}

// HTTP errors can echo data supplied by a proxy, including its credentials.
// Preserve recognizable categories without passing those strings to the UI.
func archiveNetworkError(err error) error {
	if err == nil || err == io.EOF {
		return err
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF} {
		if errors.Is(err, cause) {
			return cause
		}
	}
	if proxyErr, ok := errors.AsType[*netproxy.Error](err); ok {
		return proxyErr
	}
	if networkErr, ok := errors.AsType[net.Error](err); ok && networkErr.Timeout() {
		return context.DeadlineExceeded
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return errors.New("archive host lookup failed")
	}
	return errors.New("HTTP archive transfer failed")
}

type archiveNetworkReader struct{ io.Reader }

func (r archiveNetworkReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	return n, archiveNetworkError(err)
}

type downloadProgress struct {
	writer      io.Writer
	report      func(Progress)
	done, total int64
}

func (p *downloadProgress) Write(data []byte) (int, error) {
	count, err := p.writer.Write(data)
	p.done += int64(count)
	p.notify()
	return count, err
}

func (p *downloadProgress) notify() {
	if p.report != nil {
		p.report(Progress{Stage: StageDownload, Done: p.done, Total: p.total})
	}
}

func verifyArchive(ctx context.Context, file *os.File, digest string) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, archiveReader{ctx, file}); err != nil {
		return err
	}
	if actual := hex.EncodeToString(hash.Sum(nil)); !strings.EqualFold(actual, digest) {
		return fmt.Errorf("%w: expected %s, got %s", ErrChecksum, digest, actual)
	}
	_, err := file.Seek(0, io.SeekStart)
	return err
}
