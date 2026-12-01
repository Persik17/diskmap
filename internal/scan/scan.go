// Package scan walks a directory tree and measures it.
//
// The work is almost entirely waiting on the filesystem, so it is done by
// several goroutines at once, bounded by a semaphore. The bound matters more
// than it looks: an unbounded walk of a large tree spawns a goroutine per
// directory and spends more time scheduling than reading.
//
// Two rules shape the rest. Symbolic links and junctions are measured but
// never followed, because following them on Windows turns a scan of one user
// profile into a scan of the same files five times over, and on a cyclic link
// into a scan that never ends. And an unreadable directory is recorded and
// skipped, never fatal: a scan of a system drive that stops at the first
// protected folder has told the user nothing.
package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Node is one directory in the measured tree.
type Node struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`  // this directory and everything under it
	Own      int64     `json:"own"`   // files directly inside, excluding subdirectories
	Files    int64     `json:"files"` // files anywhere below
	Dirs     int64     `json:"dirs"`
	ModTime  time.Time `json:"mod_time"`
	Children []*Node   `json:"children,omitempty"`

	// Depth is distance from the scan root, which the renderer uses to
	// decide how far to open the tree.
	Depth int `json:"depth"`
}

// File is one large file worth reporting by itself.
type File struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// Skip records a path the walk could not read.
type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Progress is reported while the scan runs.
type Progress struct {
	Files   int64
	Dirs    int64
	Bytes   int64
	Current string
}

// Result is a finished scan.
type Result struct {
	Root     *Node         `json:"root"`
	Files    int64         `json:"files"`
	Dirs     int64         `json:"dirs"`
	Bytes    int64         `json:"bytes"`
	Largest  []File        `json:"largest"`
	Skipped  []Skip        `json:"skipped"`
	Duration time.Duration `json:"duration"`
	Partial  bool          `json:"partial"`
}

// Options tunes a scan.
type Options struct {
	// Workers bounds concurrency. Zero means twice the CPU count, which is
	// a compromise: the work is IO bound, so more than one per core helps,
	// and a spinning disk stops helping long before a hundred.
	Workers int

	// MaxDepth limits how deep the tree is kept. Deeper directories are
	// still measured, their sizes just fold into the deepest kept parent.
	// Zero keeps everything, which on a system drive is a million nodes
	// nobody will expand.
	MaxDepth int

	// TopFiles is how many of the largest individual files to keep.
	TopFiles int

	// FollowLinks is off by default and should stay off. See the package
	// comment.
	FollowLinks bool

	// Progress, when set, is called about ten times a second.
	Progress func(Progress)
}

func (o Options) withDefaults() Options {
	if o.Workers <= 0 {
		o.Workers = runtime.NumCPU() * 2
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = 6
	}
	if o.TopFiles <= 0 {
		o.TopFiles = 40
	}
	return o
}

// ErrNotDirectory is returned when the root is a file.
var ErrNotDirectory = errors.New("scan: root is not a directory")

type walker struct {
	opt  Options
	ctx  context.Context
	sem  chan struct{}
	wg   sync.WaitGroup
	done chan struct{}

	files, dirs, bytes atomic.Int64
	current            atomic.Value // string

	mu      sync.Mutex
	skipped []Skip
	top     *topFiles
}

// Walk measures the tree under root.
func Walk(ctx context.Context, root string, opt Options) (*Result, error) {
	opt = opt.withDefaults()

	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, ErrNotDirectory
	}

	w := &walker{
		opt:  opt,
		ctx:  ctx,
		sem:  make(chan struct{}, opt.Workers),
		done: make(chan struct{}),
		top:  newTopFiles(opt.TopFiles),
	}
	w.current.Store(abs)

	if opt.Progress != nil {
		go w.reportProgress()
	}

	start := time.Now()
	node := &Node{Name: displayName(abs), Path: abs, Depth: 0, ModTime: st.ModTime()}

	w.wg.Add(1)
	w.walk(node)
	w.wg.Wait()
	close(w.done)

	w.mu.Lock()
	skipped := w.skipped
	w.mu.Unlock()

	sortTree(node)

	return &Result{
		Root:     node,
		Files:    w.files.Load(),
		Dirs:     w.dirs.Load(),
		Bytes:    w.bytes.Load(),
		Largest:  w.top.sorted(),
		Skipped:  skipped,
		Duration: time.Since(start),
		Partial:  ctx.Err() != nil,
	}, nil
}

func (w *walker) reportProgress() {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()

	for {
		select {
		case <-w.done:
			return
		case <-t.C:
			cur, _ := w.current.Load().(string)
			w.opt.Progress(Progress{
				Files:   w.files.Load(),
				Dirs:    w.dirs.Load(),
				Bytes:   w.bytes.Load(),
				Current: cur,
			})
		}
	}
}

// walk measures one directory and descends. It owns node exclusively, so the
// children slice needs no lock.
func (w *walker) walk(node *Node) {
	defer w.wg.Done()

	if w.ctx.Err() != nil {
		return
	}

	w.dirs.Add(1)
	w.current.Store(node.Path)

	entries, err := os.ReadDir(node.Path)
	if err != nil {
		w.skip(node.Path, err)
		return
	}

	var subdirs []*Node

	for _, e := range entries {
		if w.ctx.Err() != nil {
			return
		}

		info, err := e.Info()
		if err != nil {
			// The entry vanished between listing and stat, which on a live
			// system is ordinary rather than exceptional.
			continue
		}

		// A link is counted as the few bytes it occupies and not followed.
		if !w.opt.FollowLinks && info.Mode()&os.ModeSymlink != 0 {
			node.Own += info.Size()
			node.Size += info.Size()
			w.bytes.Add(info.Size())
			w.files.Add(1)
			continue
		}

		if e.IsDir() {
			child := &Node{
				Name:    e.Name(),
				Path:    filepath.Join(node.Path, e.Name()),
				Depth:   node.Depth + 1,
				ModTime: info.ModTime(),
			}
			subdirs = append(subdirs, child)
			continue
		}

		size := info.Size()
		node.Own += size
		node.Size += size
		w.bytes.Add(size)
		w.files.Add(1)
		node.Files++

		w.top.offer(File{
			Path:    filepath.Join(node.Path, e.Name()),
			Size:    size,
			ModTime: info.ModTime(),
		})
	}

	// Attached before they are walked. Their sizes are still zero here and
	// get folded in by sortTree once the whole walk has settled, which is
	// what lets a parent return without waiting on its children.
	node.Children = append(node.Children, subdirs...)

	for _, child := range subdirs {
		w.wg.Add(1)

		// Spawn when the semaphore has room, otherwise walk it on this
		// goroutine. Blocking on the semaphore instead would deadlock: the
		// goroutine holding the last slot would be waiting for a slot.
		select {
		case w.sem <- struct{}{}:
			go func(c *Node) {
				defer func() { <-w.sem }()
				w.walk(c)
			}(child)
		default:
			w.walk(child)
		}
	}
}

func (w *walker) skip(path string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(w.skipped) < 2000 {
		w.skipped = append(w.skipped, Skip{Path: path, Reason: reason(err)})
	}
}

func reason(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "disappeared during the scan"
	default:
		return err.Error()
	}
}

// sortTree sums child sizes into parents, orders children largest first, and
// trims the tree to MaxDepth.
//
// A second pass rather than accumulating during the walk: a parent cannot
// know its total until every child is finished, and making it wait would
// serialise the thing the semaphore exists to parallelise.
func sortTree(n *Node) {
	for _, c := range n.Children {
		sortTree(c)
		n.Size += c.Size
		n.Files += c.Files
		n.Dirs += c.Dirs + 1
	}
	sort.SliceStable(n.Children, func(i, j int) bool {
		if n.Children[i].Size != n.Children[j].Size {
			return n.Children[i].Size > n.Children[j].Size
		}
		return n.Children[i].Name < n.Children[j].Name
	})
}

// Trim drops nodes deeper than depth, folding what they held into the
// deepest node that is kept.
//
// Own, not just Size. Every byte lives in exactly one node's Own, and a
// report adds those up per category; dropping children without folding their
// Own upward makes those bytes vanish from the category totals while staying
// in the grand total, and the two stop agreeing. Since Size already includes
// everything below, Own becomes Size.
//
// The cost is that the folded bytes take on the category of the node that
// absorbed them, which is the honest price of not showing a tree ten levels
// deep.
func Trim(n *Node, depth int) {
	if n == nil {
		return
	}
	if n.Depth >= depth {
		n.Own = n.Size
		n.Children = nil
		return
	}
	for _, c := range n.Children {
		Trim(c, depth)
	}
}

// displayName keeps a drive root readable: filepath.Base("C:\\") is "\\".
func displayName(path string) string {
	if b := filepath.Base(path); b != "" && b != string(filepath.Separator) && b != "." {
		return b
	}
	return path
}

// topFiles keeps the n largest files seen, without holding all of them.
type topFiles struct {
	mu    sync.Mutex
	n     int
	items []File

	// full and min mirror the locked state so that the common case, a file
	// smaller than everything already kept, can be rejected without taking
	// the mutex. On a tree of two million files almost every one loses, and
	// the mutex is the whole cost of finding that out.
	//
	// Atomics rather than plain fields: reading len(items) and min outside
	// the lock while another goroutine appends to the slice is a data race,
	// and it is the kind that works on every machine it is tested on. The
	// race detector in CI caught it; a Windows box without a C compiler
	// cannot run that detector, which is exactly why the job exists.
	full atomic.Bool
	min  atomic.Int64
}

func newTopFiles(n int) *topFiles { return &topFiles{n: n} }

func (t *topFiles) offer(f File) {
	if t.full.Load() && f.Size <= t.min.Load() {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.items) >= t.n && f.Size <= t.min.Load() {
		return
	}

	t.items = append(t.items, f)
	sort.SliceStable(t.items, func(i, j int) bool { return t.items[i].Size > t.items[j].Size })
	if len(t.items) > t.n {
		t.items = t.items[:t.n]
	}

	t.full.Store(len(t.items) >= t.n)
	t.min.Store(t.items[len(t.items)-1].Size)
}

func (t *topFiles) sorted() []File {
	t.mu.Lock()
	defer t.mu.Unlock()

	out := make([]File, len(t.items))
	copy(out, t.items)
	return out
}
