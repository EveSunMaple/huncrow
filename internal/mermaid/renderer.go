package mermaid

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"slices"
	"sync"
	"time"
)

const (
	maxCacheEntries = 64
	maxCacheBytes   = 16 << 20
	renderTimeout   = 3 * time.Second
)

var renderSlots = make(chan struct{}, 2)

type cacheKey struct {
	source, style [sha256.Size]byte
}

type renderResult struct {
	svg []byte
	err error
}

func (result renderResult) copy() ([]byte, error) {
	if err, ok := result.err.(*Error); ok {
		cloned := *err
		return nil, &cloned
	}
	return bytes.Clone(result.svg), result.err
}

type cacheEntry struct {
	key    cacheKey
	result renderResult
}

type renderWaiter struct {
	ctx    context.Context // nil for Get, which waits for the renderer lifecycle
	notify func()
}

type renderJob struct {
	key     cacheKey
	ctx     context.Context
	done    chan struct{}
	cancel  context.CancelFunc
	waiters map[*renderWaiter]struct{}
	result  renderResult
}

func (job *renderJob) hasLiveWaiters() bool {
	for waiter := range job.waiters {
		if waiter.ctx == nil || waiter.ctx.Err() == nil {
			return true
		}
	}
	return false
}

// Renderer 并发安全地渲染并缓存 Mermaid 图。
type Renderer struct {
	ctx    context.Context
	render func(src string, st Style) ([]byte, error)

	mu         sync.Mutex
	jobs       map[cacheKey]*renderJob
	cache      map[cacheKey]*list.Element
	lru        list.List
	cacheBytes int
}

// NewRenderer 创建渲染器，ctx 结束后停止接收新的渲染请求。
func NewRenderer(ctx context.Context) *Renderer {
	return &Renderer{
		ctx:    ctx,
		render: renderDiagram,
		jobs:   make(map[cacheKey]*renderJob),
		cache:  make(map[cacheKey]*list.Element),
	}
}

// Render 同步返回缓存或渲染后的 SVG，取消时原样返回 context 错误。
func (r *Renderer) Render(ctx context.Context, src string, st Style) ([]byte, error) {
	waiter := &renderWaiter{ctx: ctx}
	result, job := r.request(src, st, waiter)
	if job == nil {
		return result.copy()
	}
	select {
	case <-ctx.Done():
	case <-r.ctx.Done():
	case <-job.done:
	}
	if err := ctx.Err(); err != nil {
		r.removeWaiter(job, waiter)
		return nil, err
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	return job.result.copy()
}

// Get 返回缓存结果，未命中时在后台渲染并在完成后调用 notify。
func (r *Renderer) Get(src string, st Style, notify func()) (svg []byte, err error, ready bool) {
	result, job := r.request(src, st, &renderWaiter{notify: notify})
	if job != nil {
		return nil, nil, false
	}
	svg, err = result.copy()
	return svg, err, true
}

func (r *Renderer) request(src string, st Style, waiter *renderWaiter) (renderResult, *renderJob) {
	key := cacheKey{source: sha256.Sum256([]byte(src)), style: styleHash(st)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if waiter.ctx != nil {
		if err := waiter.ctx.Err(); err != nil {
			return renderResult{err: err}, nil
		}
	}
	if err := r.ctx.Err(); err != nil {
		return renderResult{err: err}, nil
	}
	if entry := r.cache[key]; entry != nil {
		r.lru.MoveToFront(entry)
		return entry.Value.(cacheEntry).result, nil
	}
	if job := r.jobs[key]; job != nil {
		if job.hasLiveWaiters() {
			job.waiters[waiter] = struct{}{}
			return renderResult{}, job
		}
		job.cancel()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	job := &renderJob{
		key:     key,
		ctx:     ctx,
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: map[*renderWaiter]struct{}{waiter: {}},
	}
	r.jobs[key] = job
	st.Series = slices.Clone(st.Series)
	go r.run(job, src, st)
	return renderResult{}, job
}

func (r *Renderer) removeWaiter(job *renderJob, waiter *renderWaiter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jobs[job.key] != job {
		return
	}
	delete(job.waiters, waiter)
	if !job.hasLiveWaiters() {
		delete(r.jobs, job.key)
		job.cancel()
	}
}

func (r *Renderer) run(job *renderJob, src string, st Style) {
	defer job.cancel()
	result := r.call(job, src, st)
	r.mu.Lock()
	if err := r.ctx.Err(); err != nil {
		result = renderResult{err: err}
	}
	if r.jobs[job.key] == job {
		delete(r.jobs, job.key)
		if r.ctx.Err() == nil && job.hasLiveWaiters() {
			r.addCacheEntry(job.key, result)
		}
	}
	job.result = result
	close(job.done)
	r.mu.Unlock()
	for waiter := range job.waiters {
		if waiter.notify != nil {
			go waiter.notify()
		}
	}
}

func (r *Renderer) call(job *renderJob, src string, st Style) renderResult {
	if err := checkSource(src); err != nil {
		return renderResult{err: err}
	}
	select {
	case <-job.ctx.Done():
		return renderResult{err: job.ctx.Err()}
	case renderSlots <- struct{}{}:
	}
	callCtx, cancel := context.WithTimeout(job.ctx, renderTimeout)
	defer cancel()
	completed := make(chan renderResult, 1)
	go func() {
		// Only the library goroutine releases its slot, even after timeout.
		defer func() { <-renderSlots }()
		if r.hasRenderDemand(job) && callCtx.Err() == nil {
			completed <- r.renderResult(src, st)
		}
	}()
	var result renderResult
	select {
	case result = <-completed:
	case <-callCtx.Done():
	}
	if err := job.ctx.Err(); err != nil {
		return renderResult{err: err}
	}
	if callCtx.Err() != nil {
		return renderResult{err: &Error{Kind: ErrFailed, Msg: "Mermaid rendering timed out after 3 seconds"}}
	}
	return result
}

func (r *Renderer) hasRenderDemand(job *renderJob) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if job.hasLiveWaiters() {
		return true
	}
	job.cancel()
	return false
}

func (r *Renderer) renderResult(src string, st Style) renderResult {
	svg, err := r.render(src, st)
	if err != nil {
		return renderResult{err: diagramError(err)}
	}
	if len(svg) > maxSVGBytes {
		return renderResult{err: &Error{Kind: ErrTooLarge, Msg: "Mermaid SVG exceeds 4 MiB"}}
	}
	return renderResult{svg: svg}
}

// addCacheEntry runs with r.mu held, after a miss for key.
func (r *Renderer) addCacheEntry(key cacheKey, result renderResult) {
	r.cache[key] = r.lru.PushFront(cacheEntry{key: key, result: result})
	r.cacheBytes += len(result.svg)
	for r.lru.Len() > maxCacheEntries || r.cacheBytes > maxCacheBytes {
		last := r.lru.Back()
		entry := last.Value.(cacheEntry)
		r.lru.Remove(last)
		delete(r.cache, entry.key)
		r.cacheBytes -= len(entry.result.svg)
	}
}
