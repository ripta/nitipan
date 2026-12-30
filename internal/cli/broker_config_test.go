package cli

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/space-armada/nitipan/internal/broker"
	"github.com/space-armada/nitipan/internal/config"
	"github.com/space-armada/nitipan/internal/oidc/oidctest"
	"github.com/space-armada/nitipan/internal/tlstest"
)

type brokerConfigTest struct {
	Name string

	Listen   string
	TLS      bool
	Insecure bool

	// Refusal is what turning cross-user features on says. Empty means it turns them on.
	Refusal string
}

var brokerConfigTests = []brokerConfigTest{
	{Name: "loopback listener in plain HTTP", Listen: "127.0.0.1:8443"},
	{Name: "private listener serving TLS", Listen: "10.0.0.5:8443", TLS: true},
	{Name: "private listener in plain HTTP", Listen: "10.0.0.5:8443", Refusal: "requires TLS or a loopback address"},
	{Name: "wildcard listener under --insecure", Listen: "0.0.0.0:8443", Insecure: true,
		Refusal: "requires TLS or a loopback address"},
}

// TestTheBrokerConfigFileReachesTheBroker proves the broker run takes its identity provider, listen
// address, and TLS setting from its config file. The sign-in page answers, a sign-in exchanges its code
// with the configured client secret over the configured CA file, and turning cross-user features on
// judges the configured listener. It catches a config block the broker parses and never passes on, which
// left the page unmounted and the switch refusing for want of an identity provider.
func TestTheBrokerConfigFileReachesTheBroker(t *testing.T) {
	for _, test := range brokerConfigTests {
		t.Run(test.Name, func(t *testing.T) {
			iss := oidctest.New(t, "coworker-sub", "coworker@example.com")
			iss.ClientSecret = "s3cret"

			cfg := config.Broker{
				Version: "1.0",
				Listen:  test.Listen,
				OIDC: &config.OIDCConfig{
					Issuer:       iss.URL,
					ClientID:     iss.ClientID,
					ClientSecret: iss.ClientSecret,
					RedirectURL:  "https://broker.test/callback",
					CAFile:       iss.CAFile,
				},
			}

			if test.TLS {
				cfg.CertFile, cfg.KeyFile = "/etc/nitipan/cert.pem", "/etc/nitipan/key.pem"
			}

			path := filepath.Join(t.TempDir(), "broker.json")

			store, err := broker.OpenStore(path, broker.StoreOptions{Volume: okVolume{}})
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = store.Close() })

			conf, err := brokerConfig(cfg, test.Insecure, store, path, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}

			b := broker.New(conf)

			srv := httptest.NewServer(b.Handler())
			t.Cleanup(srv.Close)

			page := oidctest.NewBrowser(t, srv.URL, "", iss)

			if status, body := page.Get("/signin"); status != http.StatusOK {
				t.Fatalf("the sign-in page answered %d: %s", status, body)
			}

			status, body := page.SignIn("bind")
			if status != http.StatusOK || !strings.Contains(body, "Pending Admission") {
				t.Fatalf("the sign-in callback answered %d, want the pending admission page: %s", status, body)
			}

			_, err = b.SetCrossUserEnabled(true)

			switch {
			case test.Refusal == "" && err != nil:
				t.Fatalf("turning cross-user features on: %v", err)
			case test.Refusal != "" && (err == nil || !strings.Contains(err.Error(), test.Refusal)):
				t.Fatalf("turning cross-user features on: got %v, want a refusal saying %q", err, test.Refusal)
			case err != nil && strings.Contains(err.Error(), "no identity provider"):
				t.Fatalf("the broker saw no identity provider: %v", err)
			}
		})
	}
}

// TestTheTrustedProxiesReachTheBroker catches a list the broker parses from its file and never passes
// on, which would count every node behind an ingress as one source.
func TestTheTrustedProxiesReachTheBroker(t *testing.T) {
	cfg := config.Broker{Version: "1.0", Listen: "127.0.0.1:8443", TrustedProxies: []string{"10.0.0.0/8", "192.0.2.7"}}

	conf, err := brokerConfig(cfg, false, nil, "/tmp/broker.json", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.0.2.7/32")}
	if !slices.Equal(conf.TrustedProxies, want) {
		t.Errorf("trusted proxies = %v, want %v", conf.TrustedProxies, want)
	}
}

type insecureServeTest struct {
	Name     string
	Insecure bool
	TLS      bool

	// Refusal is what starting the broker says. Empty means it starts and warns.
	Refusal string
}

var insecureServeTests = []insecureServeTest{
	{Name: "without the flag", Refusal: "--insecure"},
	{Name: "with the flag", Insecure: true},
	{Name: "with the flag and the broker's own certificate", Insecure: true, TLS: true},
}

// TestTheInsecureFlagReachesTheListener catches a flag that the broker's config drops, which would keep
// a broker behind an ingress from starting, a bypass that starts without saying so, and a warning of
// clear-text credentials from a broker that serves TLS.
func TestTheInsecureFlagReachesTheListener(t *testing.T) {
	for _, test := range insecureServeTests {
		t.Run(test.Name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "broker.json")

			store, err := broker.OpenStore(path, broker.StoreOptions{Volume: okVolume{}})
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = store.Close() })

			var log strings.Builder

			cfg := config.Broker{Version: "1.0", Listen: "0.0.0.0:0"}

			conf, err := brokerConfig(cfg, test.Insecure, store, path, slog.New(slog.NewTextHandler(&log, nil)))
			if err != nil {
				t.Fatal(err)
			}

			// The admin socket is not under test, and a temp directory can be too deep to hold one.
			conf.AdminSocket = ""

			var files tlstest.Files

			if test.TLS {
				files = tlstest.SelfSigned(t, t.TempDir())
			}

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err = broker.New(conf).Serve(ctx, cfg.Listen, files.Cert, files.Key)

			warned := strings.Contains(log.String(), "level=WARN") && strings.Contains(log.String(), "--insecure")

			if clear := strings.Contains(log.String(), "in the clear"); clear != (err == nil && !test.TLS) {
				t.Errorf("log %q, want clear-text credentials named only for a start in plain HTTP", log.String())
			}

			switch {
			case test.Refusal == "" && (err != nil || !warned):
				t.Errorf("Serve = %v, log %q, want a start and a warning", err, log.String())
			case test.Refusal != "" && (err == nil || !strings.Contains(err.Error(), test.Refusal) || warned):
				t.Errorf("Serve = %v, log %q, want a refusal saying %q and no warning", err, log.String(), test.Refusal)
			}
		})
	}
}

type brokerFlagTest struct {
	Name string
	Args []string
	Want string

	// Opens says the run gets as far as opening the store, which a temp directory on an overlay refuses.
	Opens bool
}

var brokerFlagTests = []brokerFlagTest{
	{Name: "without the flag the listen rule refuses", Args: []string{"broker"}, Want: "run nitipan broker --insecure"},
	{Name: "with the flag the broker serves until the admin socket", Args: []string{"broker", "--insecure"},
		Want: "unix socket path holds at most", Opens: true},
}

// TestTheBrokerCommandReadsTheInsecureFlag catches a flag the command registers and never passes to
// its listen check or to the broker it serves. The store's directory is too deep to hold the admin
// socket, so a broker that does serve stops at once.
func TestTheBrokerCommandReadsTheInsecureFlag(t *testing.T) {
	for _, test := range brokerFlagTests {
		t.Run(test.Name, func(t *testing.T) {
			home := t.TempDir()
			dir := config.Dir(home)
			storeDir := filepath.Join(home, strings.Repeat("d", 120))

			for _, d := range []string{dir, storeDir} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			if err := (broker.SystemVolume{}).Local(storeDir); test.Opens && err != nil {
				t.Skipf("the broker refuses a store in the temp directory: %v", err)
			}

			body, err := json.Marshal(config.Broker{Version: "1.0", Listen: "0.0.0.0:0",
				Store: filepath.Join(storeDir, "broker.json")})
			if err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(filepath.Join(dir, config.BrokerFile), body, 0o600); err != nil {
				t.Fatal(err)
			}

			var out, errOut strings.Builder

			code := Execute(Deps{Stdout: &out, Stderr: &errOut,
				UserHome: func() (string, error) { return home, nil }}, test.Args)

			if code == 0 || !strings.Contains(errOut.String(), test.Want) {
				t.Errorf("exit %d, stderr %q, want a failure saying %q", code, errOut.String(), test.Want)
			}
		})
	}
}
