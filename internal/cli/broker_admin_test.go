package cli

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/space-armada/nitipan/internal/exitcode"
)

type olderBrokerTest struct {
	Name string
	Args []string
}

var olderBrokerTests = []olderBrokerTest{
	{Name: "approve with no label", Args: []string{"broker", "approve", "aaaa-bbbb-cccc-dddd"}},
	{Name: "admit-machine", Args: []string{"broker", "admit-machine", "aaaa-bbbb-cccc-dddd"}},
	{Name: "withdraw", Args: []string{"broker", "withdraw", "aaaa-bbbb-cccc-dddd"}},
	{Name: "delete", Args: []string{"broker", "delete", "some-machine-label"}},
}

// TestANewCommandTellsTheOwnerToRestartAnOlderBroker catches a CLI that prints an empty refusal when the
// running broker predates the command. A socket with no routes stands in for that broker, and answers
// what its mux would.
func TestANewCommandTellsTheOwnerToRestartAnOlderBroker(t *testing.T) {
	dir, err := os.MkdirTemp("", "ns")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sock := filepath.Join(dir, "admin.sock")

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}

	srv := &http.Server{Handler: http.NewServeMux()}

	go func() { _ = srv.Serve(ln) }()

	t.Cleanup(func() { _ = srv.Close() })

	for _, test := range olderBrokerTests {
		t.Run(test.Name, func(t *testing.T) {
			w := newWorld(t)

			var stdout, stderr bytes.Buffer

			d := w.deps(w.terminal(50), &stdout, &stderr)
			d.AdminSocket = sock

			res := result{Status: Execute(d, test.Args), Stdout: stdout.String(), Stderr: stderr.String()}
			wantStatus(t, res, exitcode.Error)
			wantContains(t, "stderr", res.Stderr, "older than this nitipan", "Restart the broker")
		})
	}
}
