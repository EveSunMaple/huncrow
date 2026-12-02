package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/wsl"
)

var restartBackoff = [...]time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

type serverRun struct {
	ctx         context.Context
	stop        context.CancelFunc
	forced      context.Context
	force       context.CancelFunc
	replaced    bool // protected by Manager.mu
	initialized bool
}

type serverSession struct {
	rpc             *rpcClient
	enc             PosEncoding
	sync            textSync
	documentSymbols bool
	wslDistro       string

	progress      []workProgress
	progressTimer *time.Timer
	lastProgress  time.Time
}

type serverCrash struct {
	error
	stderr string
}

func (e *serverCrash) Unwrap() error { return e.error }

func (m *Manager) startLocked(s *server) {
	if m.rootErr != nil {
		m.setStatus(s, Crashed, "", fmt.Errorf("lsp: resolve workspace root: %w", m.rootErr))
		return
	}
	if s.settingsErr != nil {
		m.setStatus(s, Crashed, "", fmt.Errorf("lsp: %s settings: %w", s.spec.Name, s.settingsErr))
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	forced, force := context.WithCancel(m.force)
	run := &serverRun{ctx: ctx, stop: stop, forced: forced, force: force}
	s.run = run
	m.updateStarting(s, 0, nil)
	m.reopenLocked(s)
	m.workers.Go(func() { m.supervise(s, run) })
}

func (m *Manager) updateStarting(s *server, restarts int, err error) {
	countChanged := s.status.Restarts != restarts
	s.status.Restarts = restarts
	if countChanged && s.status.State == Starting && s.status.Err == "" && err == nil {
		m.publishStatus()
		return
	}
	m.setStatus(s, Starting, "", err)
}

func (m *Manager) reopenLocked(s *server) {
	s.pending = make([]documentEvent, 0)
	paths := make([]string, 0)
	for path, doc := range m.docs {
		if doc.server == s {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		doc := m.docs[path]
		doc.history = nil
		s.pending = append(s.pending, openEvent(path, doc))
	}
}

func (m *Manager) supervise(s *server, run *serverRun) {
	defer m.finishRun(s, run)

	wslDistro, wslExe := m.wslConfig()
	var executable string
	var err error
	if wslDistro != "" {
		executable, err = lookWSLCommand(run.ctx, wslExe, wslDistro, s.env, s.spec.Command)
	} else {
		executable, err = lookCommand(s.env, s.spec.Command)
	}
	if err != nil {
		m.mu.Lock()
		if run.ctx.Err() == nil {
			m.setStatus(s, Missing, "", err)
			s.pending = nil
		}
		m.mu.Unlock()
		return
	}
	root := serverRoot(m.root, s.path, s.spec.RootMarkers)
	for attempt := 0; run.ctx.Err() == nil; attempt++ {
		m.mu.Lock()
		check := m.startGuard
		m.mu.Unlock()
		if check != nil {
			if err := check(); err != nil {
				m.mu.Lock()
				m.setStatus(s, Crashed, "", err)
				m.mu.Unlock()
				return
			}
		}
		crashErr, shutdownErr := m.serve(s, run, executable, root)
		if shutdownErr != nil {
			m.mu.Lock()
			m.shutdownErr = errors.Join(m.shutdownErr, fmt.Errorf("lsp: shut down %s: %w", s.spec.Name, shutdownErr))
			m.mu.Unlock()
		}
		if run.ctx.Err() != nil || crashErr == nil {
			return
		}
		if !run.initialized {
			m.mu.Lock()
			if run.ctx.Err() == nil {
				m.setStatus(s, Crashed, "", crashErr)
			}
			m.mu.Unlock()
			return
		}
		if !m.retry(s, run, attempt, crashErr) {
			return
		}
	}
}

func (m *Manager) finishRun(s *server, run *serverRun) {
	run.force()
	run.stop()
	m.mu.Lock()
	defer m.mu.Unlock()
	s.run, s.session, s.pending = nil, nil, nil
	if run.replaced && !m.closing {
		m.startLocked(s)
	}
}

func (m *Manager) retry(s *server, run *serverRun, attempt int, cause error) bool {
	m.mu.Lock()
	s.session, s.pending = nil, nil
	if run.ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	if attempt == len(restartBackoff) {
		m.setStatus(s, Crashed, "", cause)
		m.mu.Unlock()
		return false
	}
	m.setStatus(s, Starting, "", cause)
	m.mu.Unlock()

	timer := time.NewTimer(restartBackoff[attempt])
	defer timer.Stop()
	select {
	case <-run.ctx.Done():
		return false
	case <-timer.C:
		m.mu.Lock()
		defer m.mu.Unlock()
		if run.ctx.Err() != nil {
			return false
		}
		m.updateStarting(s, attempt+1, nil)
		m.reopenLocked(s)
		return true
	}
}

func (m *Manager) serve(s *server, run *serverRun, executable, root string) (crashErr, shutdownErr error) {
	wslDistro, wslExe := m.wslConfig()
	var cmd *exec.Cmd
	if wslDistro != "" {
		linuxRoot := ""
		if target, ok := wsl.ParsePath(root); ok && strings.EqualFold(target.Distro, wslDistro) {
			linuxRoot = target.LinuxPath
		}
		wslCmd := wslServerCommand(s.spec.Env, append([]string{executable}, s.spec.Command[1:]...))
		cmd = exec.Command(wslExe, wsl.ShellCommandArgs(wslDistro, linuxRoot, wslCmd)...)
		cmd.Env = s.env
	} else {
		cmd = exec.Command(executable, s.spec.Command[1:]...)
		cmd.Dir, cmd.Env = root, s.env
	}
	p, err := startProcess(cmd, m)
	if err != nil {
		return err, nil
	}
	session := &serverSession{wslDistro: wslDistro}
	m.mu.Lock()
	if run.ctx.Err() == nil {
		s.activeSession = session
	}
	m.mu.Unlock()
	session.rpc = newRPC(p.out, p.in, rpcOptions{
		onNotification: func(method string, params json.RawMessage) { m.notification(s, session, method, params) },
		configuration:  func() map[string]any { return m.configurationSnapshot(s) },
	})
	defer func() {
		m.mu.Lock()
		if s.activeSession == session {
			m.detachSession(s)
		}
		m.mu.Unlock()
		if err := p.close(run.forced); err != nil {
			shutdownErr = errors.Join(shutdownErr, err)
		}
		if crashErr != nil {
			crashErr = &serverCrash{error: crashErr, stderr: p.tail.String()}
		}
	}()
	// A graceful stop still completes the initialize/initialized handshake.
	// An explicit restart or shutdown deadline cancels it via run.forced.
	ctx, cancel := context.WithCancel(run.forced)
	defer cancel()
	stopWatching := context.AfterFunc(p.exited, cancel)
	defer stopWatching()

	if err := m.initialize(ctx, s, session, root); err != nil {
		if p.exited.Err() != nil {
			err = p.crashError()
		}
		if run.ctx.Err() != nil && run.forced.Err() == nil {
			return nil, err
		}
		return err, nil
	}
	select {
	case <-p.exited.Done():
		return p.crashError(), nil
	case <-session.rpc.done:
		return session.rpc.err(), nil
	case <-run.ctx.Done():
		if run.forced.Err() != nil {
			return nil, nil
		}
		return nil, p.shutdown(run.forced, session.rpc)
	}
}

// serverRoot returns the outermost directory from the workspace root down to
// path's that holds one of markers, or root. A manager runs one server per spec
// for the whole workspace, so the module of a multi-module build (a Maven
// module's pom.xml below the reactor's, a Gradle subproject) must not become
// the root of the server that also serves its siblings.
func serverRoot(root, path string, markers []string) string {
	dir := filepath.Dir(path)
	rel, err := filepath.Rel(root, dir)
	if path == "" || err != nil || !filepath.IsLocal(rel) {
		return root
	}
	physicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return root
	}
	dirs := []string{root}
	if rel != "." {
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			dirs = append(dirs, filepath.Join(dirs[len(dirs)-1], part))
		}
	}
	for _, dir := range dirs {
		for _, marker := range markers {
			if !filepath.IsLocal(marker) {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				if localDirectory(physicalRoot, dir) {
					return dir
				}
				break
			}
		}
	}
	return root
}

func lookWSLCommand(ctx context.Context, wslExe, distro string, env, command []string) (string, error) {
	if len(command) == 0 {
		return "", errors.New("lsp: empty server command")
	}
	bin := command[0]
	check := `command -v "$1"`
	if strings.HasPrefix(bin, "/") {
		check = `test -x "$1" && printf '%s\n' "$1"`
	}
	cmd := exec.CommandContext(ctx, wslExe, wsl.CommandArgs(distro, "", "sh", "-lc", check, "_", bin)...)
	cmd.Env = env
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("lsp: %q not found in WSL %s: %w", bin, distro, err)
	}
	resolved := strings.TrimSpace(string(out))
	if resolved == "" {
		return "", fmt.Errorf("lsp: %q not found in WSL %s", bin, distro)
	}
	return resolved, nil
}

func wslServerCommand(specEnv, command []string) []string {
	if len(specEnv) == 0 {
		return command
	}
	out := make([]string, 0, 1+len(specEnv)+len(command))
	out = append(out, "env")
	out = append(out, specEnv...)
	out = append(out, command...)
	return out
}

func localDirectory(physicalRoot, dir string) bool {
	physicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	path, err := filepath.Rel(physicalRoot, physicalDir)
	return err == nil && filepath.IsLocal(path)
}
