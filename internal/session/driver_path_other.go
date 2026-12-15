//go:build !windows

package session

import "errors"

func trustedDriver(string, string) (string, func(), error) {
	return "", nil, errors.New("bundled local driver fixtures require Windows")
}
