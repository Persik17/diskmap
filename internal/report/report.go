// Package report turns a measured tree into the few numbers worth reading.
//
// The rule that shapes everything here: every byte belongs to exactly one
// category. A directory inherits its parent's category unless it matched a
// rule of its own, and the bytes counted against a category are the files
// sitting directly in it, never the subtree. Counting subtree totals instead
// would add node_modules to its project and to the cache total at once, and
// the categories would sum to more than the disk holds.
package report

import (
	"sort"
	"time"

	"github.com/Persik17/diskmap/internal/classify"
	"github.com/Persik17/diskmap/internal/scan"
)

// Entry is a classified directory.
type Entry struct {
	Name     string            `json:"name"`
	Path     string            `json:"path"`
	Size     int64             `json:"size"`
	Own      int64             `json:"own"`
	Files    int64             `json:"files"`
	Depth    int               `json:"depth"`
	Category classify.Category `json:"category"`
	Rule     string            `json:"rule,omitempty"`
	Note     string            `json:"note,omitempty"`
	Children []*Entry          `json:"children,omitempty"`
}

// CategoryTotal is one row of the summary.
type CategoryTotal struct {
	Category    classify.Category `json:"category"`
	Size        int64             `json:"size"`
	Share       float64           `json:"share"`
	Dirs        int               `json:"dirs"`
	Reclaimable bool              `json:"reclaimable"`
}

// BigFile is a large individual file with its verdict.
type BigFile struct {
	Path     string            `json:"path"`
	Size     int64             `json:"size"`
	ModTime  time.Time         `json:"mod_time"`
	Category classify.Category `json:"category"`
	Note     string            `json:"note,omitempty"`
}

// Report is everything a front end prints.
type Report struct {
	Root        string          `json:"root"`
	ScannedAt   time.Time       `json:"scanned_at"`
	Duration    time.Duration   `json:"duration"`
	Total       int64           `json:"total"`
	Files       int64           `json:"files"`
	Dirs        int64           `json:"dirs"`
	Reclaimable int64           `json:"reclaimable"`
	Categories  []CategoryTotal `json:"categories"`
	Tree        *Entry          `json:"tree"`
	Biggest     []*Entry        `json:"biggest"`
	LargestFile []BigFile       `json:"largest_files"`
	Skipped     []scan.Skip     `json:"skipped"`
	Partial     bool            `json:"partial"`
}

// Options tunes the report.
type Options struct {
	// MaxDepth limits how deep the displayed tree goes.
	//
	// Applied after classification, never before. Trimming first folds the
	// bytes of every deep directory into a shallow one, which takes that
	// parent's category with it: at depth two a whole machine reads as
	// unknown and the recoverable total comes out as zero.
	MaxDepth int

	// TopDirs is how many directories to list in the flat ranking.
	TopDirs int

	// MinShare drops directories smaller than this fraction of the total
	// from the tree, so a treemap is not asked to draw ten thousand
	// invisible rectangles.
	MinShare float64
}

func (o Options) withDefaults() Options {
	if o.TopDirs <= 0 {
		o.TopDirs = 25
	}
	if o.MinShare <= 0 {
		o.MinShare = 0.001 // a tenth of a percent
	}
	return o
}

// Build classifies a scan.
func Build(res *scan.Result, c *classify.Classifier, opt Options) Report {
	opt = opt.withDefaults()

	rep := Report{
		Root:        res.Root.Path,
		ScannedAt:   time.Now(),
		Duration:    res.Duration,
		Total:       res.Bytes,
		Files:       res.Files,
		Dirs:        res.Dirs,
		Skipped:     res.Skipped,
		Partial:     res.Partial,
		Categories:  []CategoryTotal{},
		Biggest:     []*Entry{},
		LargestFile: []BigFile{},
	}

	totals := map[classify.Category]*CategoryTotal{}
	var flat []*Entry

	rep.Tree = convert(res.Root, c, classify.Unknown, totals, &flat)

	if rep.Tree != nil {
		if opt.MaxDepth > 0 {
			trim(rep.Tree, opt.MaxDepth)
		}
		prune(rep.Tree, int64(float64(res.Bytes)*opt.MinShare))
	}

	for _, t := range totals {
		if res.Bytes > 0 {
			t.Share = float64(t.Size) / float64(res.Bytes) * 100
		}
		if t.Reclaimable {
			rep.Reclaimable += t.Size
		}
		rep.Categories = append(rep.Categories, *t)
	}
	sort.SliceStable(rep.Categories, func(i, j int) bool {
		if rep.Categories[i].Size != rep.Categories[j].Size {
			return rep.Categories[i].Size > rep.Categories[j].Size
		}
		return rep.Categories[i].Category < rep.Categories[j].Category
	})

	sort.SliceStable(flat, func(i, j int) bool {
		if flat[i].Size != flat[j].Size {
			return flat[i].Size > flat[j].Size
		}
		return flat[i].Path < flat[j].Path
	})
	// The root is every byte by definition and tells nobody anything.
	if len(flat) > 0 && flat[0].Path == rep.Root {
		flat = flat[1:]
	}
	if len(flat) > opt.TopDirs {
		flat = flat[:opt.TopDirs]
	}
	rep.Biggest = flat

	for _, f := range res.Largest {
		m := c.Classify(f.Path)
		rep.LargestFile = append(rep.LargestFile, BigFile{
			Path:     f.Path,
			Size:     f.Size,
			ModTime:  f.ModTime,
			Category: m.Category,
			Note:     m.Note,
		})
	}

	return rep
}

// convert walks the measured tree and assigns categories.
//
// inherited carries the parent's verdict down, which is what makes an
// unrecognised folder inside Windows still system, and an unrecognised folder
// inside a project still unknown.
func convert(
	n *scan.Node,
	c *classify.Classifier,
	inherited classify.Category,
	totals map[classify.Category]*CategoryTotal,
	flat *[]*Entry,
) *Entry {
	if n == nil {
		return nil
	}

	m := c.Classify(n.Path)
	cat, rule, note := m.Category, m.Rule, m.Note
	if cat == classify.Unknown && inherited != classify.Unknown {
		cat, rule, note = inherited, "", ""
	}

	e := &Entry{
		Name:     n.Name,
		Path:     n.Path,
		Size:     n.Size,
		Own:      n.Own,
		Files:    n.Files,
		Depth:    n.Depth,
		Category: cat,
		Rule:     rule,
		Note:     note,
	}

	t, ok := totals[cat]
	if !ok {
		t = &CategoryTotal{Category: cat, Reclaimable: cat.Reclaimable()}
		totals[cat] = t
	}
	// Own, not Size: every byte lands in exactly one directory's Own, so
	// the categories add up to the scan total and no deeper.
	t.Size += n.Own
	t.Dirs++

	*flat = append(*flat, e)

	for _, child := range n.Children {
		if ce := convert(child, c, cat, totals, flat); ce != nil {
			e.Children = append(e.Children, ce)
		}
	}
	return e
}

// trim drops entries deeper than depth. Their bytes are already in the
// parent's Size and their categories are already counted, so this only
// decides how much of the tree is drawn.
func trim(e *Entry, depth int) {
	if e == nil {
		return
	}
	if e.Depth >= depth {
		e.Children = nil
		return
	}
	for _, c := range e.Children {
		trim(c, depth)
	}
}

// prune drops directories below the threshold, folding nothing: their bytes
// already live in the parent's Size.
func prune(e *Entry, min int64) {
	kept := e.Children[:0]
	for _, c := range e.Children {
		if c.Size < min {
			continue
		}
		prune(c, min)
		kept = append(kept, c)
	}
	e.Children = kept
	if len(e.Children) == 0 {
		e.Children = nil
	}
}
