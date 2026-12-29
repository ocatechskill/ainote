package hotkeys

import (
	"fmt"
	"sync"
	"time"

	"golang.design/x/hotkey"
)

const repeatGuard = 350 * time.Millisecond

type Spec struct {
	Action      string
	Accelerator string
	Mods        []hotkey.Modifier
	Key         hotkey.Key
}

type Status struct {
	Action      string `json:"action"`
	Accelerator string `json:"accelerator"`
	Registered  bool   `json:"registered"`
	Error       string `json:"error,omitempty"`
}

type binding struct {
	spec       Spec
	hk         *hotkey.Hotkey
	registered bool
	regErr     error
	lastFired  time.Time
}

type Manager struct {
	mu        sync.Mutex
	onTrigger func(action string)
	bindings  []*binding
	done      chan struct{}
	closeOnce sync.Once
}

// Defaults are the Phase 0 hotkeys. They become configurable in Phase 1A.
func Defaults() []Spec {
	return []Spec{
		{
			Action:      "toggleDictation",
			Accelerator: "Ctrl+Alt+Space",
			Mods:        []hotkey.Modifier{hotkey.ModCtrl, hotkey.ModAlt},
			Key:         hotkey.KeySpace,
		},
		{
			Action:      "newNote",
			Accelerator: "Ctrl+Alt+N",
			Mods:        []hotkey.Modifier{hotkey.ModCtrl, hotkey.ModAlt},
			Key:         hotkey.KeyN,
		},
	}
}

func NewManager(onTrigger func(action string)) *Manager {
	return &Manager{onTrigger: onTrigger, done: make(chan struct{})}
}

// RegisterDefaults registers every default binding. Individual failures (for example a
// conflict with another app) are recorded in Status instead of aborting startup.
func (m *Manager) RegisterDefaults() {
	for _, spec := range Defaults() {
		m.Register(spec)
	}
}

func (m *Manager) Register(spec Spec) {
	b := &binding{spec: spec}
	hk := hotkey.New(spec.Mods, spec.Key)
	if err := hk.Register(); err != nil {
		b.regErr = err
	} else {
		b.hk = hk
		b.registered = true
	}
	m.mu.Lock()
	m.bindings = append(m.bindings, b)
	m.mu.Unlock()
	if b.registered {
		go m.listen(b)
	}
}

func (m *Manager) listen(b *binding) {
	for {
		select {
		case <-m.done:
			return
		case <-b.hk.Keydown():
			m.mu.Lock()
			now := time.Now()
			// RegisterHotKey repeats while the keys are held; treat a burst as one press.
			if now.Sub(b.lastFired) < repeatGuard {
				m.mu.Unlock()
				continue
			}
			b.lastFired = now
			m.mu.Unlock()
			// The hotkey press grants ainote-core the foreground right; pass it
			// on so the UI process can actually focus its window (Ctrl+Alt+N).
			allowSetForeground()
			if m.onTrigger != nil {
				m.onTrigger(b.spec.Action)
			}
		}
	}
}

func (m *Manager) Status() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.bindings))
	for _, b := range m.bindings {
		st := Status{
			Action:      b.spec.Action,
			Accelerator: b.spec.Accelerator,
			Registered:  b.registered,
		}
		if b.regErr != nil {
			st.Error = fmt.Sprintf("hotkey registration failed: %v", b.regErr)
		}
		out = append(out, st)
	}
	return out
}

// Close unregisters all successfully registered hotkeys. Safe to call more than once.
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		close(m.done)
		m.mu.Lock()
		bindings := append([]*binding(nil), m.bindings...)
		m.mu.Unlock()
		for _, b := range bindings {
			if b.registered && b.hk != nil {
				_ = b.hk.Unregister()
			}
		}
	})
}
