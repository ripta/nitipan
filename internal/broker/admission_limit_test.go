package broker

import (
	"html"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/oidc/oidctest"
)

// limitedPageHarness is a broker with the sign-in page that runs with limits.
func limitedPageHarness(t *testing.T, iss *oidctest.Issuer, limits Limits) (*harness, *oidctest.Browser) {
	t.Helper()

	cfg := iss.Config("https://broker.test/callback")
	h := newHarness(t, func(c *Config) {
		c.OIDCConfig = &cfg
		c.Limits = limits
	})

	return h, oidctest.NewBrowser(t, h.srv.URL, "", iss)
}

// signInAs signs in at the page as a person with sub and email, and returns the broker's answer.
func signInAs(t *testing.T, iss *oidctest.Issuer, page *oidctest.Browser, sub, email string) string {
	t.Helper()

	iss.SetUser(sub, email)

	status, body := page.SignIn("bind")
	if status != http.StatusOK {
		t.Fatalf("signing in as %s: status %d: %s", sub, status, body)
	}

	return body
}

// pageValue reads the value the page shows under a label, as a person copies it.
func pageValue(t *testing.T, body, label string) string {
	t.Helper()

	m := regexp.MustCompile(`<dt>` + label + `</dt>\s*<dd>([^<]*)</dd>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the page shows no %s:\n%s", label, body)
	}

	return html.UnescapeString(m[1])
}

func (h *harness) pendingSubs() []string {
	var subs []string

	for rec := range maps.Values(h.data().PendingAdmissions) {
		subs = append(subs, rec.Sub)
	}

	slices.Sort(subs)

	return subs
}

// TestSignInsPastTheCapDropTheOldestPendingAdmission catches a record set that grows with every new
// person, one that refuses the newest, and an eviction that costs a write of its own.
func TestSignInsPastTheCapDropTheOldestPendingAdmission(t *testing.T) {
	iss := oidctest.New(t, pageSub, pageEmail)
	h, page := limitedPageHarness(t, iss, Limits{PendingAdmissions: 3})

	for _, sub := range []string{"sub-0", "sub-1", "sub-2", "sub-3", "sub-4"} {
		before := h.writes()

		signInAs(t, iss, page, sub, sub+"@example.com")

		if got := h.writes() - before; got != 1 {
			t.Errorf("the sign-in of %s wrote the store %d times, want once", sub, got)
		}

		h.pass(time.Second)
	}

	if got, want := h.pendingSubs(), []string{"sub-2", "sub-3", "sub-4"}; !slices.Equal(got, want) {
		t.Errorf("pending = %v, want %v", got, want)
	}
}

type admissionExpiryTest struct {
	Name string

	// InGrace moves only the wall clock, so the broker is still in the grace that follows its start.
	InGrace bool
}

var admissionExpiryTests = []admissionExpiryTest{
	{Name: "after the start grace"},
	{Name: "inside the start grace", InGrace: true},
}

// TestAPendingAdmissionExpires catches a record kept past its expiry, one dropped early, one held for
// the grace that protects labels, and a sweep that writes with nothing to drop.
func TestAPendingAdmissionExpires(t *testing.T) {
	for _, test := range admissionExpiryTests {
		t.Run(test.Name, func(t *testing.T) {
			iss := oidctest.New(t, pageSub, pageEmail)
			h, page := limitedPageHarness(t, iss, Limits{PendingAdmissionExpiry: 24 * time.Hour})

			signInAs(t, iss, page, pageSub, pageEmail)

			pass := h.pass
			if test.InGrace {
				pass = func(d time.Duration) { h.wall.Set(h.wall.Now().Add(d)) }
			}

			pass(24 * time.Hour)
			h.b.Sweep()

			if got := h.pendingSubs(); len(got) != 1 {
				t.Fatalf("pending at the expiry = %v, want the record kept", got)
			}

			pass(time.Nanosecond)
			h.b.Sweep()

			if got := h.pendingSubs(); len(got) != 0 {
				t.Fatalf("pending past the expiry = %v, want none", got)
			}

			before := h.writes()

			h.b.Sweep()

			if got := h.writes() - before; got != 0 {
				t.Errorf("a sweep with nothing to drop wrote the store %d times", got)
			}
		})
	}
}

// TestASignInOverAnExpiredRecordListsItAgain catches a sign-in that counts as already pending on a record
// the next sweep drops, which tells the person they are listed and then unlists them.
func TestASignInOverAnExpiredRecordListsItAgain(t *testing.T) {
	iss := oidctest.New(t, pageSub, pageEmail)
	h, page := limitedPageHarness(t, iss, Limits{PendingAdmissionExpiry: 24 * time.Hour})

	signInAs(t, iss, page, pageSub, pageEmail)
	h.pass(25 * time.Hour)
	signInAs(t, iss, page, pageSub, pageEmail)
	h.b.Sweep()

	if got := h.data().PendingAdmissions[issuerSubKey(iss.URL, pageSub)].FirstSeen; !got.Equal(h.wall.Now()) {
		t.Errorf("first seen = %v, want the new sign-in at %v", got, h.wall.Now())
	}
}

type lostRecordTest struct {
	Name string
	Lose func(t *testing.T, h *harness, iss *oidctest.Issuer, page *oidctest.Browser)
}

var lostRecordTests = []lostRecordTest{
	{Name: "expired", Lose: func(_ *testing.T, h *harness, _ *oidctest.Issuer, _ *oidctest.Browser) {
		h.pass(DefaultLimits.PendingAdmissionExpiry + time.Hour)
		h.b.Sweep()
	}},
	{Name: "evicted", Lose: func(t *testing.T, h *harness, iss *oidctest.Issuer, page *oidctest.Browser) {
		h.pass(time.Second)
		signInAs(t, iss, page, "newer-sub", "newer@example.com")
	}},
}

// TestAdmitWorksAfterThePendingRecordIsGone admits a person from what their page showed, after the
// broker dropped their record. It catches an admit that needs the record, and a page that leaves the
// owner no way to learn the issuer and sub.
func TestAdmitWorksAfterThePendingRecordIsGone(t *testing.T) {
	for _, test := range lostRecordTests {
		t.Run(test.Name, func(t *testing.T) {
			iss := oidctest.New(t, pageSub, pageEmail)
			h, page := limitedPageHarness(t, iss, Limits{PendingAdmissions: 1})

			body := signInAs(t, iss, page, pageSub, pageEmail)
			test.Lose(t, h, iss, page)

			if _, ok := h.data().PendingAdmissions[issuerSubKey(iss.URL, pageSub)]; ok {
				t.Fatal("setup: the record is still there")
			}

			rec := h.admin(http.MethodPost, AdminPathAdmit, map[string]string{
				"issuer": pageValue(t, body, "Issuer"), "sub": pageValue(t, body, "Sub"), "email": pageValue(t, body, "Email"),
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("admit: %d %s", rec.Code, rec.Body)
			}

			iss.SetUser(pageSub, pageEmail)

			if _, form := page.SignIn("bind"); !strings.Contains(form, `action="/bind-submit"`) {
				t.Errorf("the admitted person got no form:\n%s", form)
			}
		})
	}
}

// TestARepeatSignInByAPendingPersonWritesNothing catches a sign-in that rewrites the whole store for
// someone already waiting, which anyone with an account at the provider can repeat.
func TestARepeatSignInByAPendingPersonWritesNothing(t *testing.T) {
	iss := oidctest.New(t, pageSub, pageEmail)
	h, page := limitedPageHarness(t, iss, Limits{})

	signInAs(t, iss, page, pageSub, pageEmail)

	first := h.data().PendingAdmissions[issuerSubKey(iss.URL, pageSub)]
	before := h.writes()

	h.pass(time.Hour)

	body := signInAs(t, iss, page, pageSub, "changed@example.com")

	if got := h.writes() - before; got != 0 {
		t.Errorf("a repeat sign-in wrote the store %d times", got)
	}

	if got := h.data().PendingAdmissions[issuerSubKey(iss.URL, pageSub)]; got != first {
		t.Errorf("record = %+v, want it unchanged at %+v", got, first)
	}

	if !strings.Contains(body, "was recorded") || pageValue(t, body, "Email") != "changed@example.com" {
		t.Errorf("the repeat sign-in's page:\n%s", body)
	}
}

// TestARecordedPersonStaysListedWithAnOversizeEmail catches the size limit checked before the record, which
// tells a person the owner already lists that they are not listed.
func TestARecordedPersonStaysListedWithAnOversizeEmail(t *testing.T) {
	iss := oidctest.New(t, pageSub, pageEmail)
	h, page := limitedPageHarness(t, iss, Limits{})

	signInAs(t, iss, page, pageSub, pageEmail)

	before := h.writes()
	body := signInAs(t, iss, page, pageSub, strings.Repeat("e", 257))

	if !strings.Contains(body, "was recorded") || h.writes() != before {
		t.Errorf("after %d writes the page says:\n%s", h.writes()-before, body)
	}
}

// TestAnOversizePersonIsAdmittedFromWhatThePageShows catches an admit, or a page, that leaves a person the
// broker never listed with no way in.
func TestAnOversizePersonIsAdmittedFromWhatThePageShows(t *testing.T) {
	iss := oidctest.New(t, pageSub, pageEmail)
	h, page := limitedPageHarness(t, iss, Limits{})
	sub := strings.Repeat("s", 257)

	body := signInAs(t, iss, page, sub, pageEmail)

	rec := h.admin(http.MethodPost, AdminPathAdmit, map[string]string{
		"issuer": pageValue(t, body, "Issuer"), "sub": pageValue(t, body, "Sub"), "email": pageValue(t, body, "Email"),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("admit: %d %s", rec.Code, rec.Body)
	}

	if form := signInAs(t, iss, page, sub, pageEmail); !strings.Contains(form, `action="/bind-submit"`) {
		t.Errorf("the admitted person got no form:\n%s", form)
	}
}

type admissionSizeTest struct {
	Name     string
	Sub      string
	Email    string
	Recorded bool
}

var admissionSizeTests = []admissionSizeTest{
	{Name: "a sub at the limit", Sub: strings.Repeat("s", 256), Email: pageEmail, Recorded: true},
	{Name: "a sub over the limit", Sub: strings.Repeat("s", 257), Email: pageEmail},
	{Name: "an email at the limit", Sub: pageSub, Email: strings.Repeat("e", 256), Recorded: true},
	{Name: "an email over the limit", Sub: pageSub, Email: strings.Repeat("e", 257)},
}

// TestAnOversizePendingAdmissionIsNotRecorded catches a record whose bytes the provider chooses, which
// the cap on records alone does not bound, and a page that claims an unlisted sign-in was recorded.
func TestAnOversizePendingAdmissionIsNotRecorded(t *testing.T) {
	for _, test := range admissionSizeTests {
		t.Run(test.Name, func(t *testing.T) {
			iss := oidctest.New(t, pageSub, pageEmail)
			h, page := limitedPageHarness(t, iss, Limits{})
			before := h.writes()

			body := signInAs(t, iss, page, test.Sub, test.Email)

			_, recorded := h.data().PendingAdmissions[issuerSubKey(iss.URL, test.Sub)]
			if recorded != test.Recorded {
				t.Errorf("recorded = %v, want %v", recorded, test.Recorded)
			}

			if !test.Recorded && h.writes() != before {
				t.Errorf("an unrecorded sign-in wrote the store %d times", h.writes()-before)
			}

			if got := strings.Contains(body, "was recorded"); got != test.Recorded {
				t.Errorf("the page says recorded = %v, want %v:\n%s", got, test.Recorded, body)
			}

			if pageValue(t, body, "Sub") != test.Sub || pageValue(t, body, "Email") != test.Email {
				t.Errorf("the page does not show the values:\n%s", body)
			}
		})
	}
}

// TestAnOversizeIssuerIsNotRecorded covers the field a sign-in cannot vary, since the provider's issuer
// is fixed by the config.
func TestAnOversizeIssuerIsNotRecorded(t *testing.T) {
	h := newHarness(t, nil)

	_ = h.b.RecordPendingAdmission("https://"+strings.Repeat("i", 250), pageSub, pageEmail, h.wall.Now())

	if got := h.pendingSubs(); len(got) != 0 {
		t.Errorf("pending = %v, want none", got)
	}
}

// TestAStoreOverTheAdmissionCapIsTrimmedByTheSweep catches a store from before the cap that stays over it
// until another stranger signs in.
func TestAStoreOverTheAdmissionCapIsTrimmedByTheSweep(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Limits.PendingAdmissions = 3 })

	h.edit(func(d *Data) {
		for age, sub := range []string{"newest", "newer", "middle", "older", "oldest"} {
			d.PendingAdmissions[issuerSubKey(createIssuer, sub)] = AdmissionRecord{
				Issuer: createIssuer, Sub: sub, FirstSeen: h.wall.Now().Add(-time.Duration(age) * time.Hour),
			}
		}
	})

	h.b.Sweep()

	if got, want := h.pendingSubs(), []string{"middle", "newer", "newest"}; !slices.Equal(got, want) {
		t.Errorf("pending = %v, want %v", got, want)
	}

	before := h.writes()

	h.b.Sweep()

	if got := h.writes() - before; got != 0 {
		t.Errorf("a sweep of a store at the cap wrote it %d times", got)
	}
}

type escapedIdentityTest struct {
	Name  string
	Sub   string
	Email string
}

var escapedIdentityTests = []escapedIdentityTest{
	{Name: "markup", Sub: `<b onmouseover=alert(1)>sub</b>`, Email: "<script>alert(1)</script>@example.com"},
	{Name: "quotes and entities", Sub: `"'&amp;+`, Email: `a'"><img src=x>@example.com`},
}

// TestAnUnadmittedPersonsSubAndEmailAreEscaped catches a page that renders what the provider sends as
// markup, which runs in the broker's origin, or that changes the value the owner must copy.
func TestAnUnadmittedPersonsSubAndEmailAreEscaped(t *testing.T) {
	for _, test := range escapedIdentityTests {
		t.Run(test.Name, func(t *testing.T) {
			iss := oidctest.New(t, pageSub, pageEmail)
			_, page := limitedPageHarness(t, iss, Limits{})

			body := signInAs(t, iss, page, test.Sub, test.Email)

			for _, raw := range []string{"<script>", "<b ", "<img"} {
				if strings.Contains(body, raw) {
					t.Errorf("the page renders %q as markup:\n%s", raw, body)
				}
			}

			if pageValue(t, body, "Sub") != test.Sub || pageValue(t, body, "Email") != test.Email {
				t.Errorf("the page does not show the values as sent:\n%s", body)
			}

			if got := page.Header.Get("Content-Security-Policy"); got != wantCSP {
				t.Errorf("CSP = %q, want %q", got, wantCSP)
			}
		})
	}
}
