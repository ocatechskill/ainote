//go:build !windows

package audio

import "errors"

// errUnsupportedPlatform keeps non-Windows builds compiling. AINote 1.0 targets
// Windows 11; macOS/Linux capture backends are post-V1 work.
var errUnsupportedPlatform = errors.New("microphone capture is only implemented on Windows in this build")

func init() {
	defaultBackend = unsupportedBackend{}
}

type unsupportedBackend struct{}

func (unsupportedBackend) ListDevices() ([]DeviceInfo, error) { return nil, errUnsupportedPlatform }

func (unsupportedBackend) DefaultDeviceName() string { return "" }

func (unsupportedBackend) Open(string) (Capture, string, error) {
	return nil, "", errUnsupportedPlatform
}
