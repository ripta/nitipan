package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/broker"
	"github.com/space-armada/nitipan/internal/config"
	"github.com/space-armada/nitipan/internal/wire"
)

// writeExec writes a stand-in for the node's executable and returns its path.
func writeExec(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "nitipan")
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}

	return path
}

// TestANodeWithNoSessionStillRestartsOnAnUpgrade catches an executable check that runs only inside a
// session, so that a node the broker refuses, such as an unpaired one, stays on the old binary.
func TestANodeWithNoSessionStillRestartsOnAnUpgrade(t *testing.T) {
	r := newRig(t)

	refused := make(chan struct{}, 1)
	hook := func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path != wire.PathRegister {
			return false
		}

		http.Error(w, "down", http.StatusBadGateway)

		select {
		case refused <- struct{}{}:
		default:
		}

		return true
	}
	r.intercept.Store(&hook)

	opts := r.options()
	opts.ExecPath = writeExec(t, "old")

	run := r.start(opts)

	<-refused

	if err := os.WriteFile(opts.ExecPath, []byte("the new binary"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := run.wait(t); !errors.Is(err, ErrExecutableChanged) {
		t.Fatalf("Run = %v, want %v", err, ErrExecutableChanged)
	}
}

// stepper stands in for the pause between connection attempts, so a test runs the reconnect loop one
// attempt at a time and no backoff passes in real time.
type stepper struct {
	pauses chan chan time.Time

	// next ends the pause the node is in.
	next chan time.Time
}

func newStepper() *stepper { return &stepper{pauses: make(chan chan time.Time, 1)} }

func (s *stepper) after(time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	s.pauses <- fire

	return fire
}

// await blocks until the node pauses. Its limit only ends a hung test.
func (s *stepper) await(t *testing.T) {
	t.Helper()

	select {
	case s.next = <-s.pauses:
	case <-time.After(time.Minute):
		t.Fatal("the node never paused")
	}
}

// attempt ends the pause and waits for the next one, so the node has finished what it did between.
func (s *stepper) attempt(t *testing.T) {
	t.Helper()

	s.next <- time.Time{}
	s.await(t)
}

// startStepped runs a node whose first session has ended and that is in its first pause.
func startStepped(t *testing.T, r *rig, opts Options) *stepper {
	t.Helper()

	step := newStepper()
	opts.After = step.after

	r.start(opts)
	step.await(t)

	return step
}

// script answers the node's calls in place of the broker, and counts registrations and pings.
type script struct {
	// refuse names the path the broker refuses a scope on, and is empty once it accepts the node.
	refuse atomic.Value

	// ping and register answer those calls when set. The zero value passes them to the broker.
	ping     atomic.Pointer[func(http.ResponseWriter)]
	register atomic.Pointer[func(http.ResponseWriter)]

	registers, pings atomic.Int32
}

func answerWith(status int, code string) *func(http.ResponseWriter) {
	f := func(w http.ResponseWriter) {
		w.WriteHeader(status)

		if code != "" {
			_ = json.NewEncoder(w).Encode(wire.Error{Version: wire.Current, Code: code, Message: "scripted"})
		}
	}

	return &f
}

// dropConnection closes the connection with no HTTP answer.
var dropConnection = func(http.ResponseWriter) { panic(http.ErrAbortHandler) }

var refusedScopeAnswer = answerWith(http.StatusForbidden, wire.CodeForbidden)

func scripted(r *rig, refuse string, ping *func(http.ResponseWriter)) *script {
	s := &script{}
	s.refuse.Store(refuse)
	s.ping.Store(ping)

	hook := func(w http.ResponseWriter, req *http.Request) bool {
		var answer *func(http.ResponseWriter)

		switch req.URL.Path {
		case wire.PathRegister:
			s.registers.Add(1)
			answer = s.register.Load()
		case wire.PathPing:
			s.pings.Add(1)
			answer = s.ping.Load()
		}

		if req.URL.Path == s.refuse.Load() {
			answer = refusedScopeAnswer
		}

		if answer == nil {
			return false
		}

		(*answer)(w)

		return true
	}
	r.intercept.Store(&hook)

	return s
}

type pingAnswerTest struct {
	Name string

	// Refused is the call the broker refuses, and Ping what it then answers a ping with.
	Refused string
	Ping    *func(http.ResponseWriter)

	// Registers is true when the node registers again after that answer.
	Registers bool
}

var pingAnswerTests = []pingAnswerTest{
	{Name: "a refused ping", Refused: wire.PathSnapshot, Ping: refusedScopeAnswer},
	{Name: "a refused stream", Refused: wire.PathStream, Ping: refusedScopeAnswer},
	{Name: "no HTTP answer", Refused: wire.PathSnapshot, Ping: &dropConnection},
	{Name: "a proxy's error", Refused: wire.PathSnapshot, Ping: answerWith(http.StatusBadGateway, "")},
	{Name: "a broker error", Refused: wire.PathSnapshot, Ping: answerWith(http.StatusServiceUnavailable, wire.CodeUnavailable)},
	{Name: "success", Refused: wire.PathSnapshot, Ping: answerWith(http.StatusOK, ""), Registers: true},
	{Name: "an unknown key", Refused: wire.PathSnapshot, Ping: answerWith(http.StatusUnauthorized, wire.CodeUnauthorized), Registers: true},
	{Name: "a proxy that finds no route", Refused: wire.PathSnapshot, Ping: answerWith(http.StatusNotFound, "")},
}

// TestARefusedNodePingsUntilTheBrokerMayTakeIt catches an unpaired node that registers twice a minute,
// each time against the broker's rate limits, and one that stays in ping mode after the broker dropped
// its label.
func TestARefusedNodePingsUntilTheBrokerMayTakeIt(t *testing.T) {
	for _, test := range pingAnswerTests {
		t.Run(test.Name, func(t *testing.T) {
			r := newRig(t)
			s := scripted(r, test.Refused, test.Ping)

			var waits atomic.Int32

			opts := r.options()
			opts.Warn = func(msg string) {
				if strings.Contains(msg, "waiting for the broker") {
					waits.Add(1)
				}
			}

			step := startStepped(t, r, opts)

			for range 3 {
				step.attempt(t)
			}

			want := int32(1)
			if test.Registers {
				want = 4
			}

			if pings, registers := s.pings.Load(), s.registers.Load(); pings != 3 || registers != want {
				t.Errorf("%d pings and %d registrations after three attempts, want 3 and %d", pings, registers, want)
			}

			if got := waits.Load(); got != 1 {
				t.Errorf("said it was waiting %d times, want once", got)
			}
		})
	}
}

// TestARefusedRegistrationKeepsTheNodeWaiting catches a node that goes back to registering in a loop
// when the registration its ping led to is refused, as by the rate limit.
func TestARefusedRegistrationKeepsTheNodeWaiting(t *testing.T) {
	r := newRig(t)
	s := scripted(r, wire.PathSnapshot, answerWith(http.StatusUnauthorized, wire.CodeUnauthorized))

	opts := r.options()
	opts.Warn = func(string) {}

	step := startStepped(t, r, opts)

	s.register.Store(answerWith(http.StatusTooManyRequests, wire.CodeUnavailable))
	step.attempt(t)
	step.attempt(t)

	s.ping.Store(refusedScopeAnswer)
	step.attempt(t)

	if pings, registers := s.pings.Load(), s.registers.Load(); pings != 3 || registers != 3 {
		t.Errorf("%d pings and %d registrations, want 3 of each: the last ping was refused", pings, registers)
	}
}

// TestAnAcceptedNodeStopsWaiting catches a node that keeps pinging before it registers after the broker
// took it, which would slow every later reconnect by a call.
func TestAnAcceptedNodeStopsWaiting(t *testing.T) {
	r := newRig(t)
	s := scripted(r, wire.PathSnapshot, refusedScopeAnswer)

	opts := r.options()
	opts.Warn = func(string) {}

	step := startStepped(t, r, opts)

	// The label was bound, so the ping succeeds and the node runs a full session, which lasts until
	// its stream closes.
	s.refuse.Store("")
	s.ping.Store(nil)
	step.next <- time.Time{}

	eventually(t, "a session", func() bool { v, ok := r.view(); return ok && v.StreamLive && v.HasSnapshot })

	r.b.CloseStream(broker.NodeKey{MachineID: testMachine.ID, UID: os.Getuid()})
	step.await(t)
	step.next <- time.Time{}

	eventually(t, "the next registration", func() bool { return s.registers.Load() == 3 })

	if got := s.pings.Load(); got != 1 {
		t.Errorf("%d pings, want only the one before the node was accepted", got)
	}
}

type pingWarningTest struct {
	Name string

	// Ping answers the pings of this stage, and Warnings counts the failures reported in it.
	Ping     *func(http.ResponseWriter)
	Warnings int
}

// pingWarningTests run in order against one node.
var pingWarningTests = []pingWarningTest{
	{Name: "a refused scope", Ping: refusedScopeAnswer},
	{Name: "no HTTP answer", Ping: &dropConnection, Warnings: 1},
	{Name: "a proxy finds no route", Ping: answerWith(http.StatusNotFound, ""), Warnings: 1},
	{Name: "a proxy's error", Ping: answerWith(http.StatusBadGateway, ""), Warnings: 1},
	{Name: "a broker error", Ping: answerWith(http.StatusServiceUnavailable, wire.CodeUnavailable), Warnings: 1},
	{Name: "a refused scope again", Ping: refusedScopeAnswer},
	{Name: "the same error as before it", Ping: answerWith(http.StatusServiceUnavailable, wire.CodeUnavailable), Warnings: 1},
}

// TestAWaitingNodeSaysWhyItsPingFails catches a node that drops every ping error, whose last log line
// then reads as if it only waits to be accepted while the broker is out of reach, and one that logs a
// line on every attempt.
func TestAWaitingNodeSaysWhyItsPingFails(t *testing.T) {
	r := newRig(t)
	s := scripted(r, wire.PathSnapshot, refusedScopeAnswer)

	var warnings atomic.Int32

	opts := r.options()
	opts.Warn = func(msg string) {
		if strings.HasPrefix(msg, "cannot ping the broker: ") {
			warnings.Add(1)
		}
	}

	step := startStepped(t, r, opts)

	for _, test := range pingWarningTests {
		s.ping.Store(test.Ping)
		before := warnings.Load()

		step.attempt(t)
		step.attempt(t)
		step.attempt(t)

		if got := int(warnings.Load() - before); got != test.Warnings {
			t.Errorf("%s: %d warnings over three pings, want %d", test.Name, got, test.Warnings)
		}
	}
}

// nodeClock is a settable wall clock that the node's goroutines read.
type nodeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *nodeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *nodeClock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = c.t.Add(d)
}

func pair(t *testing.T, r *rig, now func() time.Time) (string, error) {
	t.Helper()

	return Pair(context.Background(), config.Node{Broker: r.srv.URL}, r.state, testMachine.ID, os.Getuid(),
		broker.HashPairingCode("four words of code"), now)
}

// TestAWaitingNodeRegistersWhileItsPairingCodeIsUnexpired catches a node that only pings while a
// coworker pairs it. A ping refreshes nothing, so a flood would evict the label and its code.
func TestAWaitingNodeRegistersWhileItsPairingCodeIsUnexpired(t *testing.T) {
	r := newRig(t)
	s := scripted(r, wire.PathSnapshot, refusedScopeAnswer)
	clock := &nodeClock{t: time.Now()}

	opts := r.options()
	opts.Warn = func(string) {}
	opts.Now = clock.Now

	step := startStepped(t, r, opts)
	step.attempt(t)

	if _, err := pair(t, r, clock.Now); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		step.attempt(t)
	}

	if pings, registers := s.pings.Load(), s.registers.Load(); pings != 1 || registers != 4 {
		t.Fatalf("%d pings and %d registrations with the code unexpired, want 1 and 4", pings, registers)
	}

	clock.pass(wire.PairingCodeExpiry)
	step.attempt(t)
	step.attempt(t)

	if pings, registers := s.pings.Load(), s.registers.Load(); pings != 3 || registers != 4 {
		t.Errorf("%d pings and %d registrations once the code expired, want 3 and 4", pings, registers)
	}
}

// TestThePairingWindowEndsNoLaterThanTheCode catches a window timed from after the call, which outlasts
// the code by the time the call took.
func TestThePairingWindowEndsNoLaterThanTheCode(t *testing.T) {
	r := newRig(t)
	r.start(r.options())

	eventually(t, "a registration", func() bool { _, ok := r.view(); return ok })

	start := time.Now()
	clock := &nodeClock{t: start}

	// The call takes a minute.
	hook := func(_ http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path == wire.PathPair {
			clock.pass(time.Minute)
		}

		return false
	}
	r.intercept.Store(&hook)

	if _, err := pair(t, r, clock.Now); err != nil {
		t.Fatal(err)
	}

	end := start.Add(wire.PairingCodeExpiry)

	if !pairingWindowOpen(r.state, end.Add(-time.Second)) || pairingWindowOpen(r.state, end) {
		t.Errorf("the window does not end one lifetime after the call began")
	}

	if err := Rekey(r.state); err != nil {
		t.Fatal(err)
	}

	if pairingWindowOpen(r.state, start) {
		t.Error("a new key kept the old key's pairing window")
	}
}

// TestAPairingCodeIsReportedWhenItsWindowCannotBeRecorded catches a command that throws away a code the
// broker already holds because a local write failed.
func TestAPairingCodeIsReportedWhenItsWindowCannotBeRecorded(t *testing.T) {
	r := newRig(t)
	r.start(r.options())

	eventually(t, "a registration", func() bool { _, ok := r.view(); return ok })

	// A directory in the way makes the rename fail.
	if err := os.MkdirAll(filepath.Join(r.state, pairingWindowFile, "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}

	label, err := pair(t, r, time.Now)
	if !errors.Is(err, ErrPairingWindow) || label == "" {
		t.Fatalf("Pair = %q, %v, want the label and %v", label, err, ErrPairingWindow)
	}
}

type windowTest struct {
	Name string

	// Content is the file, and empty writes none.
	Content string
	Open    bool
}

var windowNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func windowAt(d time.Duration) string { return windowNow.Add(d).Format(time.RFC3339Nano) + "\n" }

var windowTests = []windowTest{
	{Name: "no file"},
	{Name: "unexpired", Content: windowAt(time.Minute), Open: true},
	{Name: "a whole lifetime ahead", Content: windowAt(wire.PairingCodeExpiry), Open: true},
	{Name: "more than a lifetime ahead", Content: windowAt(wire.PairingCodeExpiry + time.Second)},
	{Name: "expired", Content: windowAt(0)},
	{Name: "not a time", Content: "forever\n"},
}

// TestOnlyAPlausibleExpiryOpensTheWindow catches a file that keeps a node registering for good, as one
// written before the clock was set back, or by a session, would.
func TestOnlyAPlausibleExpiryOpensTheWindow(t *testing.T) {
	for _, test := range windowTests {
		t.Run(test.Name, func(t *testing.T) {
			dir := t.TempDir()

			if test.Content != "" {
				if err := os.WriteFile(filepath.Join(dir, pairingWindowFile), []byte(test.Content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if got := pairingWindowOpen(dir, windowNow); got != test.Open {
				t.Errorf("open = %t, want %t", got, test.Open)
			}
		})
	}
}

type hostileWindowTest struct {
	Name string

	// Plant puts something other than a small file at path.
	Plant func(path string) error
}

var hostileWindowTests = []hostileWindowTest{
	{Name: "a pipe nobody writes", Plant: func(path string) error { return syscall.Mkfifo(path, 0o600) }},
	{Name: "a link to an endless device", Plant: func(path string) error { return os.Symlink("/dev/zero", path) }},
	{Name: "a huge file", Plant: func(path string) error {
		return os.WriteFile(path, []byte(windowAt(time.Minute)+strings.Repeat(" ", 1<<20)), 0o600)
	}},
}

// TestAPlantedPairingWindowNeitherBlocksNorIsRead catches a read that a session could use to hang the
// reconnect loop or to grow the node's memory.
func TestAPlantedPairingWindowNeitherBlocksNorIsRead(t *testing.T) {
	for _, test := range hostileWindowTests {
		t.Run(test.Name, func(t *testing.T) {
			dir := t.TempDir()
			if err := test.Plant(filepath.Join(dir, pairingWindowFile)); err != nil {
				t.Fatal(err)
			}

			open := make(chan bool, 1)

			go func() { open <- pairingWindowOpen(dir, windowNow) }()

			select {
			case got := <-open:
				if got {
					t.Error("the window is open")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("reading the window did not return")
			}
		})
	}
}

// TestRekeyGoesPastAPairingWindowItCannotRemove catches a rekey that a session blocks by putting a
// directory with a file in it where the window goes, which would leave the forgotten key in place.
func TestRekeyGoesPastAPairingWindowItCannotRemove(t *testing.T) {
	dir := t.TempDir()

	old, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, pairingWindowFile, "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}

	err = Rekey(dir)

	if key, loadErr := LoadKey(dir); loadErr != nil || key == old {
		t.Fatalf("the key did not change: %v, rekey said %v", loadErr, err)
	}

	if !errors.Is(err, ErrPairingWindowKept) {
		t.Errorf("Rekey = %v, want %v", err, ErrPairingWindowKept)
	}
}
