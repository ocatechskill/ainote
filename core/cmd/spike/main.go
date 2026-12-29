package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.design/x/hotkey"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/hotkeys"
	"github.com/ainote/ainote/core/internal/paths"
	"github.com/ainote/ainote/core/internal/providers"
	"github.com/ainote/ainote/core/internal/secrets"
)

const spikeVersion = "0.1.0-phase0"

func main() {
	// Load dev-only .env (API keys for live provider spikes) into the process
	// environment so provider checks can use it. Keys are never logged or sent
	// to the UI; the production extension reads keys from the OS keychain only.
	_ = loadDotenv(".env")
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var code int
	switch os.Args[1] {
	case "keychain":
		code = cmdKeychain()
	case "mic":
		code = cmdMic(os.Args[2:])
	case "hotkey":
		code = cmdHotkey(os.Args[2:])
	case "providers":
		code = cmdProviders()
	case "live":
		code = cmdLive(os.Args[2:])
	case "version":
		fmt.Println(spikeVersion)
	default:
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: spike <keychain|mic|hotkey|providers|live|version> [flags]")
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func cmdKeychain() int {
	res, err := secrets.SelfTest()
	printJSON(res)
	if err != nil {
		fmt.Fprintln(os.Stderr, "keychain self-test failed:", err)
		return 1
	}
	return 0
}

func cmdMic(args []string) int {
	fs := flag.NewFlagSet("mic", flag.ContinueOnError)
	seconds := fs.Float64("seconds", 2.0, "recording duration in seconds")
	deviceID := fs.String("device", "", "capture endpoint ID (empty = system default)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *seconds <= 0 || *seconds > 60 {
		fmt.Fprintln(os.Stderr, "seconds must be between 0 and 60")
		return 2
	}

	dir, err := paths.SpikeRecordingsDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve recording dir:", err)
		return 1
	}

	devices, devErr := audio.ListDevices()
	result := map[string]any{
		"devices": devices,
	}
	if devErr != nil {
		result["deviceListError"] = devErr.Error()
	}

	levelEvents := 0
	var lastLevel float64
	rec := audio.NewRecorder(dir, audio.Callbacks{
		OnLevel: func(l audio.Level) {
			levelEvents++
			lastLevel = l.RMS
		},
	})
	start, err := rec.StartOn(*deviceID, time.Duration(*seconds*1000)*time.Millisecond+500*time.Millisecond)
	if err != nil {
		result["error"] = err.Error()
		printJSON(result)
		fmt.Fprintln(os.Stderr, "mic capture failed:", err)
		return 1
	}
	result["start"] = start
	fmt.Fprintf(os.Stderr, "recording %.2fs on %q...\n", *seconds, start.Device)

	time.Sleep(time.Duration(*seconds * float64(time.Second)))
	summary, stopErr := rec.Stop()
	result["summary"] = summary
	result["levelEvents"] = levelEvents
	result["lastLevel"] = lastLevel
	if stopErr != nil {
		result["error"] = stopErr.Error()
	}
	if _, verr := audio.ValidateWAV(summary.Path); verr != nil {
		result["wavValid"] = false
		result["wavError"] = verr.Error()
	} else {
		result["wavValid"] = true
	}

	printJSON(result)
	if stopErr != nil {
		return 1
	}
	return 0
}

func cmdHotkey(args []string) int {
	fs := flag.NewFlagSet("hotkey", flag.ContinueOnError)
	waitSec := fs.Float64("wait", 0, "seconds to wait for a real Ctrl+Alt+Space key press")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *waitSec < 0 || *waitSec > 120 {
		fmt.Fprintln(os.Stderr, "wait must be between 0 and 120")
		return 2
	}

	triggered := make(chan string, 4)
	mgr := hotkeys.NewManager(func(action string) {
		select {
		case triggered <- action:
		default:
		}
	})
	mgr.RegisterDefaults()
	defer mgr.Close()

	statuses := mgr.Status()
	allRegistered := len(statuses) > 0
	for _, st := range statuses {
		if !st.Registered {
			allRegistered = false
		}
	}

	// Register a second, independent Ctrl+Alt+Space to verify the conflict path.
	dup := hotkey.New([]hotkey.Modifier{hotkey.ModCtrl, hotkey.ModAlt}, hotkey.KeySpace)
	dupErr := dup.Register()
	conflictDetected := dupErr != nil
	if dupErr == nil {
		_ = dup.Unregister()
	}

	result := map[string]any{
		"statuses":         statuses,
		"allRegistered":    allRegistered,
		"conflictDetected": conflictDetected,
	}
	if dupErr != nil {
		result["conflictError"] = dupErr.Error()
	}

	exit := 0
	if !allRegistered {
		exit = 1
	}
	if *waitSec > 0 {
		fmt.Fprintf(os.Stderr, "waiting up to %.1fs for a real Ctrl+Alt+Space press...\n", *waitSec)
		select {
		case action := <-triggered:
			result["triggered"] = true
			result["action"] = action
		case <-time.After(time.Duration(*waitSec * float64(time.Second))):
			result["triggered"] = false
			result["timedOut"] = true
			exit = 1
		}
	}
	printJSON(result)
	return exit
}

func cmdProviders() int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	results := providers.RunSmoke(ctx)
	printJSON(map[string]any{
		"checkedAt": time.Now().UTC().Format(time.RFC3339Nano),
		"results":   results,
	})
	// A reachable endpoint without a configured key is not an execution failure.
	// Exit non-zero only if no provider endpoint was reachable at all.
	anyReachable := false
	for _, r := range results {
		if r.Reachable {
			anyReachable = true
			break
		}
	}
	if !anyReachable {
		return 1
	}
	return 0
}

// loadDotenv reads a simple KEY=value .env file and sets each variable into the
// process environment only when it is not already set. Missing/unreadable files
// are silently ignored. Values may be wrapped in double quotes. This is a dev
// convenience for the spike CLI; the production extension never reads .env.
func loadDotenv(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(strings.Trim(v, "\""))
		if k == "" || v == "" {
			continue
		}
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}

var _ = errors.New
