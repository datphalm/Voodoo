//go:build windows && amd64

package main

import (
	"testing"

	"voodoo/drivers/internal/driverkit/verify"
)

func TestNativeContract(t *testing.T) {
	verify.Contract(t, buildNativeE2E(t), nil, "native", "fixture", "score", 213)
}
