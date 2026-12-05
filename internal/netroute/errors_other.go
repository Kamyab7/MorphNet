//go:build !linux && !windows

package netroute

import "errors"

var ErrSetup = errors.New("device routing is unsupported on this platform")
var ErrHelper = ErrSetup
