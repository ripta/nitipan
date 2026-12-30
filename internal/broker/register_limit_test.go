package broker

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

// oneSource is the address every test registration comes from unless it names another.
const oneSource = "192.0.2.1:40000"

// registerFrom registers n over a connection from remote that carries the given forwarded header
// lines. It returns the status, the Retry-After header, and the broker's refusal, if any.
func (h *harness) registerFrom(remote string, n nodeID, forwarded ...string) (status int, retry string, refusal wire.Error) {
	h.t.Helper()

	body, err := json.Marshal(wire.Register{
		Version: wire.Current, MachineID: n.Machine, UID: n.UID, User: "u" + strconv.Itoa(n.UID), Host: "host-" + n.Machine,
		NodeVersion: "test", HTTPS: true,
	})
	if err != nil {
		h.t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, wire.PathRegister, strings.NewReader(string(body)))
	req.RemoteAddr = remote
	req.Header.Set("Authorization", "Bearer "+n.Key)

	for _, line := range forwarded {
		req.Header.Add("X-Forwarded-For", line)
	}

	w := httptest.NewRecorder()
	h.b.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil {
			h.t.Fatalf("status %d with a body that is no error: %v", w.Code, err)
		}
	}

	return w.Code, w.Header().Get("Retry-After"), refusal
}

// newLimitedHarness lets one source register twice at once, and all sources burst times a minute.
func newLimitedHarness(t *testing.T, burst int, mutate func(*Config)) *harness {
	t.Helper()

	return newHarness(t, func(c *Config) {
		c.Limits.RegistrationSourceBurst = 2
		c.Limits.RegistrationsPerMinute = burst

		if mutate != nil {
			mutate(c)
		}
	})
}

// useUp spends every registration the source at remote has, with machines the test does not reuse.
func (h *harness) useUp(remote string) {
	h.t.Helper()

	for i := range 1000 {
		status, _, _ := h.registerFrom(remote, machine(900+i))

		switch status {
		case http.StatusTooManyRequests:
			return
		case http.StatusOK:
		default:
			h.t.Fatalf("using up %s: status %d", remote, status)
		}
	}

	h.t.Fatalf("%s never ran out", remote)
}

type overLimitTest struct {
	Name string

	// Next is the registration tried once the source is out, given the laptop registered before.
	Next nodeID
}

var overLimitTests = []overLimitTest{
	{Name: "a new machine", Next: machine(1)},
	{Name: "a repeat of a registered key", Next: laptop},
	{Name: "another registered key", Next: studio},
	{Name: "a registered key under a new machine ID", Next: nodeID{Machine: "m-other", UID: 501, Key: laptop.Key}},
	{Name: "a registered key under a new uid", Next: nodeID{Machine: laptop.Machine, UID: 502, Key: laptop.Key}},
}

// TestAnUnapprovedKeyIsHeldToTheLimit catches a limit that lets known keys through, which a host
// would get around by registering a few keys and repeating them, and a refusal that costs a store write.
func TestAnUnapprovedKeyIsHeldToTheLimit(t *testing.T) {
	for _, test := range overLimitTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newLimitedHarness(t, 1000, nil)
			h.registerFrom(oneSource, laptop)
			h.registerFrom(oneSource, studio)

			before, states := h.writes(), h.stateCount()

			status, retry, refusal := h.registerFrom(oneSource, test.Next)
			if status != http.StatusTooManyRequests || refusal.Code != wire.CodeUnavailable {
				t.Fatalf("status %d, code %q, want a limit refusal", status, refusal.Code)
			}

			if retry != "3" {
				t.Errorf("Retry-After = %q, want the 3 s until a token is due", retry)
			}

			if !strings.Contains(refusal.Message, "nitipan broker admit-machine "+fingerprintOf(test.Next)) {
				t.Errorf("the refusal does not say how to lift the limit: %s", refusal.Message)
			}

			if h.writes() != before || h.stateCount() != states {
				t.Errorf("the refusal wrote %d times and made %d states", h.writes()-before, h.stateCount()-states)
			}
		})
	}
}

type exemptTest struct {
	Name string

	// Setup leaves node n approved or admitted.
	Setup func(h *harness, n nodeID)
}

func approveFingerprint(h *harness, n nodeID) {
	h.t.Helper()

	if _, err := h.b.ApproveFingerprint(fingerprintOf(n)); err != nil {
		h.t.Fatal(err)
	}
}

func admitMachine(h *harness, n nodeID) {
	h.t.Helper()

	if _, err := h.b.AdmitMachine(fingerprintOf(n)); err != nil {
		h.t.Fatal(err)
	}
}

var exemptTests = []exemptTest{
	{Name: "an approved key", Setup: func(h *harness, n nodeID) {
		h.register(n)
		h.approve(n, labelFor(n))
	}},
	{Name: "a fingerprint awaited under its label", Setup: func(h *harness, n nodeID) {
		h.register(n)
		h.edit(func(d *Data) {
			pin := d.Pins[labelFor(n)]
			pin.Pending, pin.Awaiting = nil, fingerprintOf(n)
			d.Pins[labelFor(n)] = pin
			delete(d.Nodes, n.key().String())
		})
	}},
	{Name: "a key approved in advance", Setup: approveFingerprint},
	{Name: "an admitted key that has not registered", Setup: admitMachine},
	{Name: "an admitted key that has registered", Setup: func(h *harness, n nodeID) {
		admitMachine(h, n)
		h.register(n)
	}},
	{Name: "an admitted key whose label was evicted", Setup: func(h *harness, n nodeID) {
		admitMachine(h, n)
		h.register(n)
		h.edit(func(d *Data) {
			delete(d.Labels, labelFor(n))
			delete(d.Pins, labelFor(n))
			delete(d.Nodes, n.key().String())
		})
	}},
}

// TestAnApprovedOrAdmittedMachineRegistersWhileEveryLimitIsUsedUp catches an exemption the limiter
// misses, which would leave the owner no way to get a machine in during a flood.
func TestAnApprovedOrAdmittedMachineRegistersWhileEveryLimitIsUsedUp(t *testing.T) {
	const own = "198.51.100.7:1"

	for _, test := range exemptTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newLimitedHarness(t, 20, nil)
			test.Setup(h, laptop)

			// The source's own bucket, then the shared one from other sources.
			h.useUp(own)

			for i := range 20 {
				h.registerFrom("203.0.113."+strconv.Itoa(i)+":1", machine(100+i))
			}

			if status, _, _ := h.registerFrom(own, machine(1)); status != http.StatusTooManyRequests {
				t.Fatalf("setup: an unapproved machine got status %d", status)
			}

			for range 3 {
				if status, _, e := h.registerFrom(own, laptop); status != http.StatusOK {
					t.Fatalf("status %d: %s", status, e.Message)
				}
			}
		})
	}
}

type otherMachineTest struct {
	Name  string
	Setup func(h *harness, n nodeID)
}

var otherMachineTests = []otherMachineTest{
	{Name: "admitted", Setup: func(h *harness, n nodeID) {
		admitMachine(h, n)
		h.register(n)
	}},
	{Name: "approved in advance", Setup: func(h *harness, n nodeID) {
		approveFingerprint(h, n)
		h.register(n)
	}},
	{Name: "approved", Setup: func(h *harness, n nodeID) {
		h.register(n)
		h.approve(n, labelFor(n))
	}},
}

// TestTheSameKeyUnderAnotherMachineIDIsHeldToTheLimits catches an exemption tied to the key alone,
// with which whoever reads an exempt key could register without limit.
func TestTheSameKeyUnderAnotherMachineIDIsHeldToTheLimits(t *testing.T) {
	for _, test := range otherMachineTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newLimitedHarness(t, 1000, nil)
			test.Setup(h, laptop)
			h.useUp(oneSource)

			other := nodeID{Machine: "m-other", UID: 501, Key: laptop.Key}
			if status, _, _ := h.registerFrom(oneSource, other); status != http.StatusTooManyRequests {
				t.Errorf("status %d, want a limit refusal", status)
			}

			if status, _, e := h.registerFrom(oneSource, laptop); status != http.StatusOK {
				t.Errorf("the machine itself got status %d: %s", status, e.Message)
			}
		})
	}
}

// TestAnotherKeyOnAnApprovedLabelIsHeldToTheLimits catches an exemption by label, which any host
// that names an approved machine's ID would get.
func TestAnotherKeyOnAnApprovedLabelIsHeldToTheLimits(t *testing.T) {
	h := newLimitedHarness(t, 1000, nil)
	h.register(laptop)
	h.approve(laptop, labelFor(laptop))
	h.useUp(oneSource)

	stranger := nodeID{Machine: laptop.Machine, UID: laptop.UID, Key: "key-stranger"}
	if status, _, _ := h.registerFrom(oneSource, stranger); status != http.StatusTooManyRequests {
		t.Errorf("status %d, want a limit refusal", status)
	}
}

func TestTheGlobalCeilingHoldsAcrossSources(t *testing.T) {
	h := newLimitedHarness(t, 5, nil)

	for i := range 5 {
		if status, _, e := h.registerFrom("203.0.113."+strconv.Itoa(i)+":1", machine(i)); status != http.StatusOK {
			t.Fatalf("registration %d: status %d: %s", i, status, e.Message)
		}
	}

	before := h.writes()

	status, retry, _ := h.registerFrom("203.0.113.99:1", machine(99))
	if status != http.StatusTooManyRequests || retry != "12" || h.writes() != before {
		t.Fatalf("status %d, Retry-After %q after %d writes, want a refusal for 12 s with none", status, retry, h.writes()-before)
	}
}

// TestTwoHostsBehindATrustedProxyAreTwoSources catches a handler that counts the proxy's address, or
// that believes the header of a connection from outside the trusted ranges.
func TestTwoHostsBehindATrustedProxyAreTwoSources(t *testing.T) {
	h := newLimitedHarness(t, 1000, func(c *Config) { c.TrustedProxies = trustedRanges })

	const proxy = "10.0.0.1:5000"

	for i := range 2 {
		h.registerFrom(proxy, machine(i), "198.51.100.1")
	}

	if status, _, _ := h.registerFrom(proxy, machine(2), "198.51.100.1"); status != http.StatusTooManyRequests {
		t.Fatalf("status %d for the first host's third registration, want a refusal", status)
	}

	if status, _, e := h.registerFrom(proxy, machine(3), "198.51.100.2"); status != http.StatusOK {
		t.Fatalf("the second host got status %d: %s", status, e.Message)
	}

	// A client that writes its own header behind the proxy still counts as itself.
	if status, _, _ := h.registerFrom(proxy, machine(4), "198.51.100.77, 198.51.100.1"); status != http.StatusTooManyRequests {
		t.Fatalf("status %d with a forged entry, want a refusal", status)
	}

	for i := range 2 {
		h.registerFrom(oneSource, machine(10+i), "198.51.100."+strconv.Itoa(10+i))
	}

	if status, _, _ := h.registerFrom(oneSource, machine(12), "198.51.100.12"); status != http.StatusTooManyRequests {
		t.Fatalf("status %d from outside the trusted ranges with a new header, want a refusal", status)
	}
}

// registerPatiently registers n as a node that waits out each refusal for as long as the broker asks.
func (h *harness) registerPatiently(n nodeID) {
	h.t.Helper()

	for range 10 {
		status, retry, refusal := h.registerFrom(oneSource, n)

		switch status {
		case http.StatusOK:
			return
		case http.StatusTooManyRequests:
			seconds, err := strconv.Atoi(retry)
			if err != nil {
				h.t.Fatalf("Retry-After %q: %v", retry, err)
			}

			h.pass(time.Duration(seconds) * time.Second)
		default:
			h.t.Fatalf("registering %s: status %d: %s", n.Machine, status, refusal.Message)
		}
	}

	h.t.Fatalf("%s was refused too often", n.Machine)
}

// records counts the entries of each map and list at the top level of the stored form, and the pending
// keys across all pins. A collection added later is counted too. A single value, such as a counter, and
// what nests inside an entry are not.
func (h *harness) records() map[string]int {
	h.t.Helper()

	d := h.data()

	raw, err := json.Marshal(d)
	if err != nil {
		h.t.Fatal(err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		h.t.Fatal(err)
	}

	out := map[string]int{}

	for name, field := range fields {
		var entries map[string]json.RawMessage

		var items []json.RawMessage

		switch {
		case json.Unmarshal(field, &entries) == nil:
			out[name] = len(entries)
		case json.Unmarshal(field, &items) == nil:
			out[name] = len(items)
		}
	}

	for _, pin := range d.Pins {
		out["pending_keys"] += len(pin.Pending)
	}

	return out
}

// TestTheRegistrationFloodFromTheBugLeavesTheStoreAtItsBound drives the flood that showed the store
// growing without bound: many keys under one machine ID, then many machine IDs.
//
// The label cap and the pending-key cap have tests of their own. This one proves that no collection in the
// store grows with a registration flood through the handler, under the default rate limits, apart from the
// mark kept for every key. It catches a record added later that nothing bounds.
//
// It cannot see a collection that only another call grows, such as a claim or a sign-in, or the size of an
// entry.
func TestTheRegistrationFloodFromTheBugLeavesTheStoreAtItsBound(t *testing.T) {
	const (
		labels = 10
		keys   = 200
		first  = 30
		more   = 20
	)

	h := newHarness(t, func(c *Config) { c.Limits.UnapprovedLabels = labels })
	h.pastGrace()

	for i := range keys {
		h.registerPatiently(nodeID{Machine: "one", UID: 501, Key: "key-one-" + strconv.Itoa(i)})
	}

	one := h.records()
	if one["labels"] != 1 || one["nodes"] != 1 || one["pending_keys"] != maxPendingKeys || one["key_schemes"] != keys {
		t.Fatalf("after one machine: %v", one)
	}

	for i := range first {
		h.registerPatiently(machine(i))
	}

	full := h.records()
	if full["labels"] != labels || full["nodes"] != labels || full["pins"] != labels {
		t.Fatalf("after many machines: %v, want %d labels, nodes, and pins", full, labels)
	}

	for i := range more {
		h.registerPatiently(machine(first + i))
	}

	for name, count := range h.records() {
		want := full[name]
		if name == "key_schemes" {
			want += more
		}

		if count > want || (name == "key_schemes" && count != want) {
			t.Errorf("after more machines, %s holds %d entries, want at most %d", name, count, want)
		}
	}

	if got := h.stateCount(); got > labels {
		t.Errorf("%d nodes held in memory, want at most %d", got, labels)
	}
}

// TestEveryUnapprovedLabelComesBackWithinATermAfterARestart catches limits, or a charge on repeats,
// that leave a full cap of labels unable to reconnect inside the grace.
func TestEveryUnapprovedLabelComesBackWithinATermAfterARestart(t *testing.T) {
	h := newHarness(t, nil)

	count := DefaultLimits.UnapprovedLabels

	h.edit(func(d *Data) {
		for i := range count {
			n := machine(i)
			label, hash := labelFor(n), keyHash(n.Key)

			d.Nodes[n.key().String()] = NodeRecord{KeyHash: hash, Label: label, HTTPS: true}
			d.Labels[label] = LabelRecord{MachineID: n.Machine, UID: n.UID, Host: "host-" + n.Machine, User: "u501",
				Derivation: LabelDerivation, LastSeen: h.wall.Now()}
			d.Pins[label] = PinRecord{Pending: map[string]time.Time{hash: h.wall.Now()}}
			d.KeySchemes[hash] = schemeHTTPS
		}
	})

	h.restart(nil)

	start := h.clock.Now()

	for i := range count {
		// Each machine has an address of its own.
		remote := "10.1." + strconv.Itoa(i/250) + "." + strconv.Itoa(i%250+1) + ":1"

		for {
			status, retry, e := h.registerFrom(remote, machine(i))
			if status == http.StatusOK {
				break
			}

			seconds, err := strconv.Atoi(retry)
			if status != http.StatusTooManyRequests || err != nil || h.clock.Now()-start > testTerm {
				t.Fatalf("machine %d: status %d after %s: %s", i, status, h.clock.Now()-start, e.Message)
			}

			h.pass(time.Duration(seconds) * time.Second)
		}
	}

	if took := h.clock.Now() - start; took > testTerm {
		t.Errorf("%d labels took %s to register again, longer than a term", count, took)
	}

	if h.writes() != 0 {
		t.Errorf("registrations that changed nothing wrote the store %d times", h.writes())
	}
}

// TestAMachineBeingPairedSurvivesAFlood catches limits or eviction under which a flood from other
// sources evicts the waiting machine, and its pairing code, before its next retry. The flood takes all
// the shared bucket admits from the pairing call to that retry: the whole burst at once, then all that
// refills. The cap and the ceiling are the defaults scaled down tenfold, which keeps the test quick. The
// rule test on the default values holds the relation between them.
func TestAMachineBeingPairedSurvivesAFlood(t *testing.T) {
	limits := Limits{
		UnapprovedLabels:       DefaultLimits.UnapprovedLabels / 10,
		RegistrationsPerMinute: DefaultLimits.RegistrationsPerMinute / 10,
	}
	h := newHarness(t, func(c *Config) { c.Limits = limits })

	// The cap is already full of older labels, so every new one evicts.
	older := limits.UnapprovedLabels - 1

	h.edit(func(d *Data) {
		for i := range older {
			n := machine(i)
			label := labelFor(n)

			d.Nodes[n.key().String()] = NodeRecord{KeyHash: keyHash(n.Key), Label: label}
			d.Labels[label] = LabelRecord{MachineID: n.Machine, UID: n.UID, Derivation: LabelDerivation, LastSeen: h.wall.Now()}
		}
	})

	h.pastGrace()

	const own = "198.51.100.7:1"

	h.registerFrom(own, laptop)

	if status, _ := h.pair(laptop, "code"); status != http.StatusOK {
		t.Fatal("pairing failed")
	}

	var next int

	flood := func() {
		for {
			next++
			h.pass(time.Nanosecond)

			status, _, _ := h.registerFrom("10.2."+strconv.Itoa(next/250)+"."+strconv.Itoa(next%250+1)+":1", machine(1000+next))
			if status != http.StatusOK {
				return
			}
		}
	}

	flood()
	h.pass(wire.MaxNodeBackoff)
	flood()

	// The laptop's own registration took one of the burst.
	admitted := next - 2
	if want := limits.RegistrationsPerMinute + limits.RegistrationsPerMinute/2 - 1; admitted != want {
		t.Fatalf("setup: the flood got %d registrations in, want %d", admitted, want)
	}

	if _, ok := h.data().PairingCodes[labelFor(laptop)]; !ok || !h.hasLabel(laptop) {
		t.Fatal("the flood evicted the machine being paired")
	}

	if got := h.unapprovedCount(); got != limits.UnapprovedLabels {
		t.Errorf("%d unapproved labels, want the cap", got)
	}
}

// TestRefusalsAreLoggedInASummary catches a line for each refusal, which a flood would fill the log
// with, and refusals nobody can see, as when an ingress is missing from trusted_proxies.
func TestRefusalsAreLoggedInASummary(t *testing.T) {
	var log strings.Builder

	h := newLimitedHarness(t, 1000, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(&log, nil)) })
	h.useUp(oneSource)

	for range 3 {
		h.registerFrom(oneSource, machine(1))
	}

	if strings.Contains(log.String(), "refused by the rate limit") {
		t.Fatalf("a refusal logged a line of its own:\n%s", log.String())
	}

	h.b.Sweep()
	h.b.Sweep()

	got := log.String()
	if strings.Count(got, "refused by the rate limit") != 1 || !strings.Contains(got, "count=4") || !strings.Contains(got, "last_source=192.0.2.1") {
		t.Errorf("want one summary of 4 refusals from 192.0.2.1:\n%s", got)
	}
}

// TestTheHandlerCountsAnIPv6SourceByItsPrefix catches a handler that counts each IPv6 address as a
// source, which one host gets around with the addresses of its own /64.
func TestTheHandlerCountsAnIPv6SourceByItsPrefix(t *testing.T) {
	h := newLimitedHarness(t, 1000, nil)

	for i, remote := range []string{"[2001:db8:1:2::1]:1", "[2001:db8:1:2::2]:1"} {
		if status, _, e := h.registerFrom(remote, machine(i)); status != http.StatusOK {
			t.Fatalf("%s: status %d: %s", remote, status, e.Message)
		}
	}

	if status, _, _ := h.registerFrom("[2001:db8:1:2:ffff::3]:1", machine(2)); status != http.StatusTooManyRequests {
		t.Errorf("status %d for a third address in the /64, want a limit refusal", status)
	}

	if status, _, e := h.registerFrom("[2001:db8:1:3::1]:1", machine(3)); status != http.StatusOK {
		t.Errorf("status %d for an address in another /64: %s", status, e.Message)
	}
}

// TestARefusalOverTheLimitRunsNoSweep catches a limit checked after the sweep, with which a refused
// registration writes the store whenever a lease has lapsed since the last one.
func TestARefusalOverTheLimitRunsNoSweep(t *testing.T) {
	h := newLimitedHarness(t, 1000, nil)
	h.twoNodes()
	h.claim(laptop, "lapses", wire.ReachUser, name("a"), "a")

	h.pass(testTerm + time.Second)

	// The source is emptied directly, since a registration would run the sweep itself.
	source := sourceKey(sourceAddress(oneSource, nil, nil))

	h.b.mu.Lock()
	for h.b.takeRegistrationLocked(source) == 0 {
	}
	h.b.mu.Unlock()

	before := h.writes()

	if status, _, _ := h.registerFrom(oneSource, machine(1)); status != http.StatusTooManyRequests {
		t.Fatalf("status %d, want a limit refusal", status)
	}

	if got := h.writes() - before; got != 0 {
		t.Errorf("the refusal wrote the store %d times", got)
	}

	h.b.Sweep()

	if h.writes() == before {
		t.Fatal("setup: no sweep was due")
	}
}
