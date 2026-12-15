//go:build !windows

package main

import "errors"

func python314() (string, error) { return "", errors.ErrUnsupported }
