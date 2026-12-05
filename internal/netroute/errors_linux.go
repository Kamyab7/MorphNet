package netroute

import "errors"

const SocketPath = "/run/morphnet/helper.sock"

var ErrSetup = errors.New("Linux routing setup failed; check helper service, systemd-resolved, and reserved routing resources")
var ErrHelper = errors.New("Linux routing helper unavailable or unauthorized; install and configure morphnet-helper.service")
