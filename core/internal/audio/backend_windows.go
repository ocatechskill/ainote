//go:build windows

package audio

import (
	"errors"
	"fmt"

	"github.com/gen2brain/wasapi"
)

// wasapiBackend adapts github.com/gen2brain/wasapi to the audio.Backend interface.
// It is pure Go (no cgo) and opens shared-mode streams with WASAPI's automatic
// sample-rate conversion so any mix format can be captured as 16 kHz mono PCM16.
type wasapiBackend struct{}

func init() {
	defaultBackend = wasapiBackend{}
}

func defaultDeviceName() string {
	if def, err := wasapi.DefaultDevice(wasapi.Capture, wasapi.Console); err == nil && def.Name != "" {
		return def.Name
	}
	return ""
}

func (wasapiBackend) ListDevices() ([]DeviceInfo, error) {
	devs, err := wasapi.Devices(wasapi.Capture, wasapi.StateActive)
	if err != nil {
		return nil, err
	}
	defaultID := ""
	if def, err := wasapi.DefaultDevice(wasapi.Capture, wasapi.Console); err == nil {
		defaultID = def.ID
	}
	out := make([]DeviceInfo, 0, len(devs))
	for _, d := range devs {
		out = append(out, DeviceInfo{
			ID:        d.ID,
			Name:      d.Name,
			IsDefault: d.ID == defaultID,
			State:     d.State.String(),
		})
	}
	return out, nil
}

func (wasapiBackend) DefaultDeviceName() string {
	return defaultDeviceName()
}

func (wasapiBackend) Open(deviceID string) (Capture, string, error) {
	stream, err := wasapi.OpenCapture(deviceID, wasapi.Config{
		Rate:     SampleRate,
		Channels: Channels,
		Format:   wasapi.S16,
	})
	if err != nil {
		if deviceID == "" {
			return nil, "", fmt.Errorf("open default capture device: %w", err)
		}
		return nil, "", fmt.Errorf("open capture device %s: %w", deviceID, err)
	}
	name := ""
	if deviceID == "" {
		name = defaultDeviceName()
	} else if devs, derr := wasapi.Devices(wasapi.Capture, wasapi.StateActive); derr == nil {
		for _, d := range devs {
			if d.ID == deviceID {
				name = d.Name
				break
			}
		}
	}
	if name == "" {
		name = "Default capture device"
	}
	return &wasapiCapture{stream: stream}, name, nil
}

type wasapiCapture struct {
	stream *wasapi.Stream
}

func (c *wasapiCapture) Read(p []byte) (int, error) {
	n, err := c.stream.Read(p)
	if errors.Is(err, wasapi.ErrClosed) {
		err = ErrCaptureClosed
	}
	return n, err
}

func (c *wasapiCapture) Discontinuities() int {
	return c.stream.Discontinuities()
}

func (c *wasapiCapture) Close() error {
	return c.stream.Close()
}
