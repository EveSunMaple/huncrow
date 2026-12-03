package lsp

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	maxHeaderBytes = 8 << 10
	maxFrameBytes  = 64 << 20
)

func readFrame(r *bufio.Reader, redact func(string) string) ([]byte, error) {
	length, headerBytes := 0, 0
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			if err == io.EOF && (headerBytes > 0 || len(line) > 0) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		headerBytes += len(line)
		header, ok := strings.CutSuffix(string(line), "\r\n")
		if !ok || headerBytes > maxHeaderBytes {
			return nil, fmt.Errorf("invalid LSP frame header")
		}
		if header == "" {
			break
		}
		name, value, ok := strings.Cut(header, ":")
		if !ok || name == "" {
			return nil, fmt.Errorf("invalid LSP frame header")
		}
		if strings.EqualFold(name, "Content-Length") {
			size, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
			if length != 0 || err != nil || size == 0 || size > maxFrameBytes {
				if redact != nil {
					value = redact(value)
				}
				return nil, fmt.Errorf("invalid LSP Content-Length %q", value)
			}
			length = int(size)
		}
	}
	if length == 0 {
		return nil, fmt.Errorf("missing LSP Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return body, nil
}

func checkFirstHeader(r *bufio.Reader) error {
	const header = "Content-Length:"
	// Peek one additional byte at a time so even a banner without a newline
	// is identified as soon as it stops matching the header.
	for size := 1; size <= len(header); size++ {
		prefix, err := r.Peek(size)
		if err != nil {
			if err == io.EOF && len(prefix) != 0 {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		if !strings.EqualFold(string(prefix), header[:size]) {
			return fmt.Errorf("first LSP frame must begin with Content-Length")
		}
	}
	return nil
}

func writeFrame(w *bufio.Writer, body []byte) error {
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	return w.Flush()
}
