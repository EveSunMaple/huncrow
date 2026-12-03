package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"
)

// ProbeResult is what a language server reported during a trial initialize handshake.
type ProbeResult struct {
	Executable string
	ServerName string
	Version    string
	Features   []string // Sorted IDs of advertised capabilities.
	Elapsed    time.Duration
}

// ProbeError explains why a command did not complete the handshake.
type ProbeError struct {
	Kind     ProbeErrorKind
	ExitCode int    // -1 when no exit code was observed before cleanup.
	Stderr   string // Trimmed tail of stderr, at most 4 KiB.
	Err      error
}

func (e *ProbeError) Error() string {
	if e.Err == nil {
		return "lsp: probe failed"
	}
	return fmt.Sprintf("lsp: probe: %v", e.Err)
}

func (e *ProbeError) Unwrap() error { return e.Err }

// ProbeErrorKind identifies the stage at which the connection test failed.
type ProbeErrorKind int

const (
	ProbeNotFound    ProbeErrorKind = iota // Command not found.
	ProbeStartFailed                       // Process could not be started.
	ProbeExited                            // Process exited before initialization completed.
	ProbeNotLSP                            // stdout did not contain valid LSP messages.
	ProbeTimeout                           // The context ended before initialization completed.
	ProbeRejected                          // Initialize returned an RPC error.
)

// Probe starts spec's command in root with env, performs initialize /
// initialized / shutdown / exit, and always terminates the process before
// returning. It honors ctx, and callers should pass a deadline.
func Probe(ctx context.Context, env []string, spec ServerSpec, root string) (res ProbeResult, err error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return ProbeResult{}, probeError(ProbeTimeout, err)
	}
	if env == nil {
		env = os.Environ()
	}
	var rootErr error
	if root != "" {
		root, rootErr = filepath.Abs(root)
	}
	host := serverRuntimeFor(runtime.GOOS, root, env)
	env = serverEnv(env, spec.Env)
	executable, err := host.lookCommand(ctx, env, spec.Command)
	if err != nil {
		return ProbeResult{}, probeError(ProbeNotFound, err)
	}
	if len(spec.InitOptions) != 0 && !json.Valid(spec.InitOptions) {
		return ProbeResult{}, probeError(ProbeStartFailed, errors.New("invalid initialization options JSON"))
	}
	var settings map[string]any
	if len(spec.Settings) != 0 {
		settings, err = decodeConfiguration(spec.Settings)
		if err != nil {
			return ProbeResult{}, probeError(ProbeStartFailed, err)
		}
	}
	if rootErr != nil {
		return ProbeResult{}, probeError(ProbeStartFailed, rootErr)
	}
	if root == "" {
		root, err = os.MkdirTemp("", "huncrow-lsp-probe-")
		if err != nil {
			return ProbeResult{}, probeError(ProbeStartFailed, err)
		}
		defer func() {
			if removeErr := os.RemoveAll(root); removeErr != nil {
				err = errors.Join(err, fmt.Errorf("remove probe workspace: %w", removeErr))
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return ProbeResult{}, probeError(ProbeTimeout, err)
	}
	params, err := initializeParamsFor(host.wslDistro, root, spec.InitOptions)
	if err != nil {
		return ProbeResult{}, probeError(ProbeStartFailed, err)
	}
	p, err := startProcess(host.command(root, executable, env, spec), nil)
	if err != nil {
		return ProbeResult{}, probeError(ProbeStartFailed, err)
	}
	res, err = p.probe(ctx, params, settings)
	if err == nil {
		res.Executable, res.Elapsed = executable, time.Since(started)
	}
	return res, err
}

func (p *serverProcess) probe(ctx context.Context, params, settings map[string]any) (_ ProbeResult, err error) {
	rpc := newRPC(p.out, p.in, rpcOptions{probe: true, configuration: func() map[string]any { return settings }})
	defer func() {
		failure, _ := err.(*ProbeError)
		if failure != nil && p.exited.Err() != nil {
			failure.ExitCode = p.cmd.ProcessState.ExitCode()
		}
		closeErr := p.close(context.Background())
		rpc.workers.Wait()
		<-p.stderrDone
		cleanupErr := errors.Join(closeErr, p.stderrErr)
		if failure != nil {
			failure.Stderr = p.tail.String()
			if cleanupErr != nil {
				failure.Err = errors.Join(failure.Err, cleanupErr)
			}
		} else if cleanupErr != nil {
			err = cleanupErr
		}
	}()
	var result struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
		ServerInfo   serverInfo                 `json:"serverInfo"`
	}
	if err := rpc.call(ctx, "initialize", params, &result); err != nil {
		return ProbeResult{}, p.probeFailure(ctx, err)
	}
	if result.Capabilities == nil {
		return ProbeResult{}, probeError(ProbeNotLSP, errors.New("initialize result has no capabilities object"))
	}
	if err := rpc.notify("initialized", struct{}{}); err != nil {
		return ProbeResult{}, p.probeFailure(ctx, err)
	}
	if settings != nil {
		session := serverSession{rpc: rpc}
		if err := session.notifyConfiguration(settings); err != nil {
			return ProbeResult{}, p.probeFailure(ctx, err)
		}
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// A successful initialize is enough to identify the server. Cleanup still
	// terminates processes that do not honor shutdown or exit.
	_ = p.shutdown(shutdownCtx, rpc)
	return ProbeResult{
		ServerName: result.ServerInfo.Name, Version: result.ServerInfo.displayVersion(),
		Features: probeFeatures(result.Capabilities),
	}, nil
}

func probeError(kind ProbeErrorKind, err error) *ProbeError {
	return &ProbeError{Kind: kind, ExitCode: -1, Err: err}
}

func (p *serverProcess) probeFailure(ctx context.Context, err error) *ProbeError {
	var rpcErr *rpcError
	if errors.As(err, &rpcErr) {
		return probeError(ProbeRejected, err)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errWriteLSPFrame) {
		// A process closes its pipes just before Wait reports its exit. Bound
		// this wait in case it deliberately closed stdout while still running.
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-p.exited.Done():
		case <-ctx.Done():
		case <-timer.C:
		}
	} else if !errors.Is(err, ctx.Err()) {
		return probeError(ProbeNotLSP, err)
	}
	if p.exited.Err() != nil {
		return probeError(ProbeExited, p.crashError())
	}
	if ctx.Err() != nil {
		return probeError(ProbeTimeout, ctx.Err())
	}
	return probeError(ProbeNotLSP, err)
}

func probeFeatures(capabilities map[string]json.RawMessage) []string {
	var features []string
	for id, field := range map[string]string{
		"completion":     "completionProvider",
		"hover":          "hoverProvider",
		"definition":     "definitionProvider",
		"references":     "referencesProvider",
		"rename":         "renameProvider",
		"formatting":     "documentFormattingProvider",
		"codeAction":     "codeActionProvider",
		"signatureHelp":  "signatureHelpProvider",
		"documentSymbol": "documentSymbolProvider",
		"semanticTokens": "semanticTokensProvider",
		"inlayHint":      "inlayHintProvider",
		"diagnostics":    "diagnosticProvider",
	} {
		if value := capabilities[field]; len(value) != 0 && (value[0] == '{' || string(value) == "true") {
			features = append(features, id)
		}
	}
	slices.Sort(features)
	return features
}
