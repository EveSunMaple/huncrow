package lsp

import (
	"context"
	"errors"
)

const documentSymbolMethod = "textDocument/documentSymbol"

// ErrUnsupported reports that a server lacks the requested feature.
var ErrUnsupported = errors.New("lsp: request not supported by the server")

// DocumentSymbols requests the symbols of an open document. text is the
// document snapshot the offsets refer to; callers compare it with their
// buffer and drop stale results. It returns ErrUnsupported when the
// document's server does not provide document symbols.
func (m *Manager) DocumentSymbols(ctx context.Context, path string) (symbols []DocumentSymbol, text string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	path = m.documentPath(path)
	raw, text, enc, err := m.documentRequest(ctx, path, documentSymbolMethod, documentRequestOptions{})
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if err != nil {
		return nil, "", err
	}
	symbols, err = decodeDocumentSymbolsWith(ctx, raw, path, text, enc, m.uriPath)
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	return symbols, text, err
}
