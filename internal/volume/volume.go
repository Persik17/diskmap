// Package volume lists the drives on this machine and how full they are.
//
// The numbers come from the operating system, not from a walk, so they are
// available the instant the window opens and they are the truth: a scan can
// only measure what it is allowed to read, while the volume knows what is
// actually used. Showing both is the point. When a scan accounts for 180 of
// 214 used gigabytes, the gap is what the user could not see into, and
// saying so is more honest than quietly reporting the smaller number.
package volume

import "fmt"

// Volume is one mounted drive.
type Volume struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
	Used  uint64 `json:"used"`
}

// UsedShare is how full the volume is, as a percentage.
func (v Volume) UsedShare() float64 {
	if v.Total == 0 {
		return 0
	}
	return float64(v.Used) / float64(v.Total) * 100
}

func (v Volume) String() string {
	return fmt.Sprintf("%s %d/%d", v.Path, v.Used, v.Total)
}

// List returns the fixed drives, largest first.
func List() []Volume { return list() }

// Usage reports space for one path's volume.
func Usage(path string) (Volume, error) { return usage(path) }
