//go:build !windows

package winenv

func EnsureUserPath(dir string) (bool, error) {
	return false, nil
}
