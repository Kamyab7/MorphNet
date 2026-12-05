package netroute

import "errors"

const PipePath = `\\.\pipe\MorphNet.Helper.v1`
const WindowsServiceName = "MorphNetHelper"

var ErrSetup = errors.New("Windows routing setup failed; check the MorphNet Helper service and network adapter")
var ErrHelper = errors.New("Windows routing helper unavailable or unauthorized; reinstall MorphNet for your Windows account")
