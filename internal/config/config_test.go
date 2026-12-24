package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, name, body string, dirMode, fileMode os.FileMode) string {
	t.Helper()

	home := t.TempDir()
	dir := Dir(home)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(dir, dirMode); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), fileMode); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(filepath.Join(dir, name), fileMode); err != nil {
		t.Fatal(err)
	}

	return home
}

func TestLoadNodeReadsTheFileUnderTheGivenHome(t *testing.T) {
	home := writeConfig(t, NodeFile,
		`{"version":"1.2","broker":"https://b:1","proxy":"http://p:3128","ca_file":"/ca.pem"}`, 0o700, 0o600)

	got, err := LoadNode(home, os.Getuid())
	if err != nil || got.Broker != "https://b:1" || got.Proxy != "http://p:3128" || got.CAFile != "/ca.pem" {
		t.Errorf("LoadNode = %+v, %v", got, err)
	}
}

type loadFailure struct {
	Name     string
	Body     string
	DirMode  os.FileMode
	FileMode os.FileMode
	UID      int
	Want     string
	Unsafe   bool
}

var loadFailures = []loadFailure{
	{Name: "group-writable file", Body: `{"version":"1.0","broker":"http://b"}`, DirMode: 0o700, FileMode: 0o620, Unsafe: true, Want: "writable"},
	{Name: "world-writable directory", Body: `{"version":"1.0","broker":"http://b"}`, DirMode: 0o707, FileMode: 0o600, Unsafe: true, Want: "writable"},
	{Name: "owned by someone else", Body: `{"version":"1.0","broker":"http://b"}`, DirMode: 0o700, FileMode: 0o600, UID: -2, Unsafe: true, Want: "owned by"},
	{Name: "higher major", Body: `{"version":"2.0","broker":"http://b"}`, DirMode: 0o700, FileMode: 0o600, Want: "version"},
	{Name: "no broker", Body: `{"version":"1.0"}`, DirMode: 0o700, FileMode: 0o600, Want: "names no broker"},
	{Name: "not json", Body: `nope`, DirMode: 0o700, FileMode: 0o600, Want: "decoding"},
}

func TestLoadNodeRefusesUnsafeOrUnusableFiles(t *testing.T) {
	for _, tc := range loadFailures {
		t.Run(tc.Name, func(t *testing.T) {
			home := writeConfig(t, NodeFile, tc.Body, tc.DirMode, tc.FileMode)

			uid := os.Getuid()
			if tc.UID != 0 {
				uid += 1000
			}

			_, err := LoadNode(home, uid)
			if err == nil || !strings.Contains(err.Error(), tc.Want) {
				t.Fatalf("LoadNode error = %v, want %q", err, tc.Want)
			}

			if errors.Is(err, ErrUnsafe) != tc.Unsafe {
				t.Errorf("errors.Is(ErrUnsafe) = %v, want %v", !tc.Unsafe, tc.Unsafe)
			}
		})
	}
}

func TestLoadBrokerReadsTheListenAddress(t *testing.T) {
	home := writeConfig(t, BrokerFile, `{"version":"1.0","listen":"127.0.0.1:9","store":"/s"}`, 0o700, 0o600)

	got, err := LoadBroker(home, os.Getuid())
	if err != nil || got.Listen != "127.0.0.1:9" || got.Store != "/s" {
		t.Errorf("LoadBroker = %+v, %v", got, err)
	}
}

type ownerTest struct {
	Name     string
	FileMode os.FileMode

	// DirRoot and FileRoot have root own the directory or the file. FileOther has a third user own the
	// file. Everything else belongs to the daemon's user.
	DirRoot   bool
	FileRoot  bool
	FileOther bool

	// Broker and Node say whether each loader reads the file.
	Broker bool
	Node   bool
}

type loadResult struct {
	daemon string
	err    error
	loads  bool
}

var ownerTests = []ownerTest{
	{Name: "own file", FileMode: 0o600, Broker: true, Node: true},
	{Name: "root-owned file", FileMode: 0o644, FileRoot: true, Broker: true},
	{Name: "root-owned directory", FileMode: 0o600, DirRoot: true},
	{Name: "root-owned group-writable file", FileMode: 0o620, FileRoot: true},
	{Name: "root-owned world-writable file", FileMode: 0o602, FileRoot: true},
	{Name: "a third user's file", FileMode: 0o600, FileOther: true},
}

// TestOwnersEachDaemonAccepts catches a broker that refuses a mounted secret, which root owns, and a
// loader that takes a file from a user it must not trust.
func TestOwnersEachDaemonAccepts(t *testing.T) {
	const uid, other = 1000, 1001

	for _, test := range ownerTests {
		t.Run(test.Name, func(t *testing.T) {
			body := `{"version":"1.0","broker":"http://b","listen":"127.0.0.1:1"}`
			home := writeConfig(t, BrokerFile, body, 0o700, test.FileMode)

			node := filepath.Join(Dir(home), NodeFile)
			if err := os.WriteFile(node, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Chmod(node, test.FileMode); err != nil {
				t.Fatal(err)
			}

			owner := func(path string, _ fs.FileInfo) (int, error) {
				isDir := path == Dir(home)

				switch {
				case isDir && test.DirRoot, !isDir && test.FileRoot:
					return 0, nil
				case !isDir && test.FileOther:
					return other, nil
				}

				return uid, nil
			}

			_, brokerErr := loadBroker(home, uid, owner)
			_, nodeErr := loadNode(home, uid, owner)

			for _, got := range []loadResult{{"broker", brokerErr, test.Broker}, {"node", nodeErr, test.Node}} {
				if got.loads && got.err != nil {
					t.Errorf("%s: %v", got.daemon, got.err)
				}

				if !got.loads && !errors.Is(got.err, ErrUnsafe) {
					t.Errorf("%s error = %v, want %v", got.daemon, got.err, ErrUnsafe)
				}
			}
		})
	}
}

func TestEnvironmentNeverMovesTheDirectory(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/elsewhere")
	t.Setenv("HOME", "/elsewhere")

	if got := Dir("/home/u"); got != "/home/u/.config/nitipan" {
		t.Errorf("Dir = %s", got)
	}
}

type proxyRangeTest struct {
	Name    string
	Entries string

	// Want is the ranges read, and Bad the entries the error names.
	Want []string
	Bad  []string
}

var proxyRangeTests = []proxyRangeTest{
	{Name: "none", Entries: `[]`},
	{Name: "ranges and bare addresses", Entries: `["10.0.0.0/8","192.0.2.7","2001:db8::/32","2001:db8::1"]`,
		Want: []string{"10.0.0.0/8", "192.0.2.7/32", "2001:db8::/32", "2001:db8::1/128"}},
	{Name: "host bits are dropped", Entries: `["10.1.2.3/8"]`, Want: []string{"10.0.0.0/8"}},
	{Name: "an IPv4 range written as IPv6", Entries: `["::ffff:10.0.0.0/104"]`, Want: []string{"10.0.0.0/8"}},
	{Name: "every bad entry is named", Entries: `["10.0.0.0/8","proxy.example.com","10.0.0.0/33","fe80::1%en0",""]`,
		Bad: []string{`"proxy.example.com"`, `"10.0.0.0/33"`, `"fe80::1%en0"`, `""`}},
}

// TestLoadBrokerReadsTheTrustedProxies catches an entry that is dropped or misread, and a bad one that
// lets the broker start and then count every node behind the proxy as one source.
func TestLoadBrokerReadsTheTrustedProxies(t *testing.T) {
	for _, test := range proxyRangeTests {
		t.Run(test.Name, func(t *testing.T) {
			home := writeConfig(t, BrokerFile,
				`{"version":"1.0","listen":"127.0.0.1:1","trusted_proxies":`+test.Entries+`}`, 0o700, 0o600)

			c, err := LoadBroker(home, os.Getuid())
			if len(test.Bad) > 0 {
				if !errors.Is(err, ErrBadProxy) {
					t.Fatalf("LoadBroker error = %v, want %v", err, ErrBadProxy)
				}

				for _, entry := range test.Bad {
					if !strings.Contains(err.Error(), entry) {
						t.Errorf("the error does not name %s: %v", entry, err)
					}
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			ranges, err := c.ProxyRanges()
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, p := range ranges {
				got = append(got, p.String())
			}

			if !slices.Equal(got, test.Want) {
				t.Errorf("ranges = %q, want %q", got, test.Want)
			}
		})
	}
}
