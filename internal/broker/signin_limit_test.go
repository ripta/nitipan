package broker

import (
	"container/list"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/oidc/oidctest"
)

// callback answers the callback for a query callbackQuery returned. It reports no failure itself, so a
// goroutine may call it.
func callback(h *harness, query string) (status int, body string) {
	resp, err := http.Get(h.srv.URL + "/callback?" + query)
	if err != nil {
		return 0, err.Error()
	}

	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err.Error()
	}

	return resp.StatusCode, string(data)
}

// signInWorld is a page world whose user is admitted, running with limits.
func signInWorld(t *testing.T, limits Limits) (*harness, *oidctest.Issuer, *oidctest.Browser) {
	t.Helper()

	iss := oidctest.New(t, pageSub, pageEmail)
	h, page := limitedPageHarness(t, iss, limits)

	if _, err := h.b.AdmitUser(iss.URL, pageSub, pageEmail, h.wall.Now()); err != nil {
		t.Fatal(err)
	}

	return h, iss, page
}

// TestStartsPastTheCapDropTheOldestUnfinishedSignIn catches a map that grows with every start, and a cap
// that refuses new sign-ins, so that a flood locks out everyone at once.
func TestStartsPastTheCapDropTheOldestUnfinishedSignIn(t *testing.T) {
	h, iss, _ := signInWorld(t, Limits{UnfinishedSignIns: 3})

	var queries []string

	for range 5 {
		queries = append(queries, callbackQuery(t, h, iss, "/bind"))
	}

	for i, query := range queries {
		want := http.StatusOK
		if i < 2 {
			want = http.StatusUnauthorized
		}

		if status, body := callback(h, query); status != want {
			t.Errorf("callback of start %d: status %d, want %d: %s", i, status, want, body)
		}
	}
}

// TestAnUnadmittedCallbackHoldsNoSlot catches the entry of a person who can do nothing with it staying
// in the map, where it pushes out a sign-in that can finish.
func TestAnUnadmittedCallbackHoldsNoSlot(t *testing.T) {
	h, iss, page := signInWorld(t, Limits{UnfinishedSignIns: 2})

	kept := callbackQuery(t, h, iss, "/bind")

	signInAs(t, iss, page, "stranger", "stranger@example.com")
	iss.SetUser(pageSub, pageEmail)

	callbackQuery(t, h, iss, "/bind")

	if status, body := callback(h, kept); status != http.StatusOK {
		t.Errorf("the earlier sign-in was pushed out: %d %s", status, body)
	}
}

// shownForm signs the admitted user in for a grant and returns the form's token.
func shownForm(t *testing.T, page *oidctest.Browser) string {
	t.Helper()

	status, form := page.SignIn("grant")
	if status != http.StatusOK {
		t.Fatalf("signing in: %d %s", status, form)
	}

	return oidctest.FormToken(t, form)
}

// TestAFloodOfStartsLeavesAShownFormWorking catches an eviction by age alone, which lets anyone who can
// start sign-ins, with no login, take the form away from a person who has not submitted it yet.
func TestAFloodOfStartsLeavesAShownFormWorking(t *testing.T) {
	h, iss, page := signInWorld(t, Limits{UnfinishedSignIns: 3})
	label := h.register(nodeID{Machine: "machine-p", UID: 501, Key: "key-p"}).Label

	token := shownForm(t, page)

	for range 7 {
		callbackQuery(t, h, iss, "/bind")

		if signIns, _ := h.held(); signIns > 3 {
			t.Fatalf("held %d sign-ins, past the cap", signIns)
		}
	}

	if status, body := page.Post("/grant-submit", url.Values{"token": {token}, "label": {label}}); status != http.StatusOK {
		t.Errorf("the form shown before the flood: %d %s", status, body)
	}
}

// TestACapFullOfShownFormsDropsTheOldest catches finished sign-ins that are never evicted, which would
// let them pass the cap or shut out every new sign-in.
func TestACapFullOfShownFormsDropsTheOldest(t *testing.T) {
	h, iss, page := signInWorld(t, Limits{UnfinishedSignIns: 2})
	label := h.register(nodeID{Machine: "machine-p", UID: 501, Key: "key-p"}).Label

	oldest := shownForm(t, page)
	newer := shownForm(t, page)

	query := callbackQuery(t, h, iss, "/bind")

	if signIns, tokens := h.held(); signIns != 2 || tokens != 1 {
		t.Errorf("held %d sign-ins and %d tokens, want 2 and 1", signIns, tokens)
	}

	if status, body := page.Post("/grant-submit", url.Values{"token": {oldest}, "label": {label}}); status != http.StatusUnauthorized {
		t.Errorf("the oldest form: %d %s, want it refused", status, body)
	}

	if status, body := page.Post("/grant-submit", url.Values{"token": {newer}, "label": {label}}); status != http.StatusOK {
		t.Errorf("the newer form: %d %s", status, body)
	}

	if status, body := callback(h, query); status != http.StatusOK {
		t.Errorf("the new sign-in: %d %s", status, body)
	}
}

type signInExpiryTest struct {
	Name string

	// BeforeCallback and BeforeSubmit are how far the broker's clock moves before each step.
	BeforeCallback time.Duration
	BeforeSubmit   time.Duration

	Callback int
	Submit   int
}

var signInExpiryTests = []signInExpiryTest{
	{Name: "both at the expiry", BeforeCallback: actionExpiry, Callback: http.StatusOK, Submit: http.StatusOK},
	{Name: "a callback past the expiry", BeforeCallback: actionExpiry + time.Nanosecond, Callback: http.StatusUnauthorized},
	{Name: "a form past the expiry", BeforeSubmit: actionExpiry + time.Nanosecond, Callback: http.StatusOK,
		Submit: http.StatusUnauthorized},
}

// TestASignInPastItsExpiryIsRefused catches a callback or a form accepted long after its sign-in started,
// which leaves a leaked state or token usable until the broker restarts.
func TestASignInPastItsExpiryIsRefused(t *testing.T) {
	for _, test := range signInExpiryTests {
		t.Run(test.Name, func(t *testing.T) {
			h, iss, page := signInWorld(t, Limits{})
			label := h.register(nodeID{Machine: "machine-p", UID: 501, Key: "key-p"}).Label

			query := callbackQuery(t, h, iss, "/grant")
			h.pass(test.BeforeCallback)

			status, form := callback(h, query)
			if status != test.Callback {
				t.Fatalf("callback: status %d, want %d: %s", status, test.Callback, form)
			}

			if status != http.StatusOK {
				return
			}

			h.pass(test.BeforeSubmit)

			status, body := page.Post("/grant-submit", url.Values{"token": {oidctest.FormToken(t, form)}, "label": {label}})
			if status != test.Submit {
				t.Errorf("submit: status %d, want %d: %s", status, test.Submit, body)
			}
		})
	}
}

// tokenGate holds the issuer's first token request until open, and reports each request's arrival.
type tokenGate struct {
	arrived chan struct{}
	open    func()
}

func gateTokens(t *testing.T, iss *oidctest.Issuer) tokenGate {
	t.Helper()

	release := make(chan struct{})
	gate := tokenGate{arrived: make(chan struct{}, 4), open: sync.OnceFunc(func() { close(release) })}

	var held atomic.Bool

	iss.OnTokenRequest(func() {
		gate.arrived <- struct{}{}

		if held.CompareAndSwap(false, true) {
			<-release
		}
	})

	// A test that fails early must not leave the broker's handler waiting, which would hang the server's close.
	t.Cleanup(gate.open)

	return gate
}

type callbackAnswer struct {
	Status int
	Body   string
}

// heldCallback runs the callback for query and returns once the broker is waiting on the issuer.
func heldCallback(t *testing.T, h *harness, gate tokenGate, query string) <-chan callbackAnswer {
	t.Helper()

	done := make(chan callbackAnswer, 1)

	go func() {
		status, body := callback(h, query)
		done <- callbackAnswer{Status: status, Body: body}
	}()

	select {
	case <-gate.arrived:
	case answer := <-done:
		t.Fatalf("the callback answered before it exchanged its code: %+v", answer)
	}

	return done
}

// TestASecondCallbackWithOneStateIsRefusedWhileTheFirstExchanges catches two callbacks that both pass the
// used check before either has its token, so one sign-in's state is spent twice.
func TestASecondCallbackWithOneStateIsRefusedWhileTheFirstExchanges(t *testing.T) {
	h, iss, _ := signInWorld(t, Limits{})

	query := callbackQuery(t, h, iss, "/bind")
	gate := gateTokens(t, iss)
	first := heldCallback(t, h, gate, query)

	status, body := callback(h, query)
	if status != http.StatusUnauthorized || !strings.Contains(body, "already used") {
		t.Errorf("the second callback: %d %s", status, body)
	}

	if len(gate.arrived) != 0 {
		t.Error("the second callback exchanged the code too")
	}

	gate.open()

	if answer := <-first; answer.Status != http.StatusOK {
		t.Errorf("the first callback: %+v", answer)
	}
}

// TestASignInEvictedWhileItsCodeIsExchangedIsRefused catches a callback that hands out a form for a
// sign-in the map no longer holds, whose submit would then be refused.
func TestASignInEvictedWhileItsCodeIsExchangedIsRefused(t *testing.T) {
	h, iss, _ := signInWorld(t, Limits{UnfinishedSignIns: 2})

	query := callbackQuery(t, h, iss, "/bind")
	gate := gateTokens(t, iss)
	first := heldCallback(t, h, gate, query)

	callbackQuery(t, h, iss, "/bind")
	callbackQuery(t, h, iss, "/bind")
	gate.open()

	if answer := <-first; answer.Status != http.StatusUnauthorized || !strings.Contains(answer.Body, "invalid or expired state") {
		t.Errorf("the evicted callback: %+v", answer)
	}
}

// TestAFailedExchangeDoesNotSpendTheState catches the in-flight mark left set after a failed exchange,
// which answers a retry that the state was used when nothing used it.
func TestAFailedExchangeDoesNotSpendTheState(t *testing.T) {
	h, iss, _ := signInWorld(t, Limits{})

	query := callbackQuery(t, h, iss, "/bind")
	iss.ForgeNonce("a-nonce-from-another-sign-in")

	for range 2 {
		status, body := callback(h, query)
		if status != http.StatusUnauthorized || strings.Contains(body, "already used") {
			t.Fatalf("a callback whose exchange fails: %d %s", status, body)
		}
	}
}

// held counts the sign-ins in memory, and the form tokens that name one.
func (h *harness) held() (signIns, tokens int) {
	sm := h.b.signInMgr

	sm.mu.Lock()
	defer sm.mu.Unlock()

	return len(sm.states), len(sm.tokens)
}

type prunedSignInTest struct {
	Name  string
	Prune func(t *testing.T, h *harness, iss *oidctest.Issuer)

	// Left is how many sign-ins are held once Prune ran.
	Left int
}

var prunedSignInTests = []prunedSignInTest{
	{Name: "by the sweep", Prune: func(_ *testing.T, h *harness, _ *oidctest.Issuer) { h.b.Sweep() }},
	{Name: "by the next start", Left: 1, Prune: func(t *testing.T, h *harness, iss *oidctest.Issuer) {
		callbackQuery(t, h, iss, "/bind")
	}},
}

// TestExpiredSignInsLeaveMemory catches an expired sign-in, or its form token, held until the cap pushes it
// out.
func TestExpiredSignInsLeaveMemory(t *testing.T) {
	for _, test := range prunedSignInTests {
		t.Run(test.Name, func(t *testing.T) {
			h, iss, page := signInWorld(t, Limits{})

			page.SignIn("bind")
			callbackQuery(t, h, iss, "/bind")

			if signIns, tokens := h.held(); signIns != 2 || tokens != 1 {
				t.Fatalf("setup: %d sign-ins and %d tokens", signIns, tokens)
			}

			h.pass(actionExpiry + time.Nanosecond)
			test.Prune(t, h, iss)

			if signIns, tokens := h.held(); signIns != test.Left || tokens != 0 {
				t.Errorf("held %d sign-ins and %d tokens, want %d and none", signIns, tokens, test.Left)
			}
		})
	}
}

// TestSignInsAndTheirTokensStayAtTheCap catches an eviction that leaves a token naming a sign-in that is
// gone, which grows with every completed sign-in.
func TestSignInsAndTheirTokensStayAtTheCap(t *testing.T) {
	h, _, page := signInWorld(t, Limits{UnfinishedSignIns: 3})

	for range 5 {
		page.SignIn("bind")
	}

	if signIns, tokens := h.held(); signIns != 3 || tokens != 3 {
		t.Errorf("held %d sign-ins and %d tokens, want 3 of each", signIns, tokens)
	}
}

// TestTheCapEvictionReturnsWhenARemovalFails catches an eviction that repeats until the lists shrink. A
// list entry that cannot be removed would then hang the broker with the sign-in lock held. The regression
// shows as the test run timing out.
func TestTheCapEvictionReturnsWhenARemovalFails(t *testing.T) {
	h, _, _ := signInWorld(t, Limits{UnfinishedSignIns: 1})
	sm := h.b.signInMgr

	if _, err := sm.StartAction("bind"); err != nil {
		t.Fatal(err)
	}

	sm.mu.Lock()
	stuck := pendingAt(sm.order.Front())
	stuck.inOrder, stuck.inUnfinished = &list.Element{}, &list.Element{}
	sm.mu.Unlock()

	if _, err := sm.StartAction("bind"); err != nil {
		t.Fatal(err)
	}
}

// TestTheExpirySweepReturnsWhenARemovalFails catches the same repeat in the drop of expired sign-ins.
func TestTheExpirySweepReturnsWhenARemovalFails(t *testing.T) {
	h, _, _ := signInWorld(t, Limits{})
	sm := h.b.signInMgr

	if _, err := sm.StartAction("bind"); err != nil {
		t.Fatal(err)
	}

	sm.mu.Lock()
	stuck := pendingAt(sm.order.Front())
	stuck.inOrder, stuck.inUnfinished = &list.Element{}, &list.Element{}
	sm.mu.Unlock()

	h.pass(actionExpiry + time.Second)
	h.b.Sweep()
}
