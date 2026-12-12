//go:build !windows

package evidence

func withOnDiskNames(p string, err error) (string, error) { return p, err }
