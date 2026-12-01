//go:build !windows && !linux && !darwin

package volume

import "errors"

// errUnsupported keeps the rest of the program working on a platform this
// package has nothing to say about: the scan still runs, the overview just
// has no volume figures to compare it against.
var errUnsupported = errors.New("volume: not supported on this platform")

func list() []Volume { return nil }

func usage(string) (Volume, error) { return Volume{}, errUnsupported }
