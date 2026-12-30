package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/space-armada/nitipan/internal/atomicfile"
	"github.com/space-armada/nitipan/internal/wire"
)

const (
	// pairingWindowFile holds, as one RFC 3339 time, when the latest pairing code expires.
	pairingWindowFile = "pairing-window"

	// pairingWindowLimit is more than any such time takes.
	pairingWindowLimit = 64
)

// ErrPairingWindow means the broker took a pairing code, and the node could not record when it
// expires. The code is good. A node that is waiting to be paired only pings until it is bound.
var ErrPairingWindow = errors.New("the pairing code's expiry was not recorded in the state directory")

// ErrPairingWindowKept means a rekey could not remove what sits where the pairing window goes.
var ErrPairingWindowKept = errors.New("the pairing window was not removed from the state directory")

// writePairingWindow records when the pairing code expires, replacing the file in one step.
func writePairingWindow(dir string, expires time.Time) error {
	return atomicfile.Write(dir, pairingWindowFile, []byte(expires.UTC().Format(time.RFC3339Nano)+"\n"))
}

// readPairingWindow reads the file without trusting what sits at its path. A pipe there must not block
// the reconnect loop, and a device or a huge file must not grow the node's memory.
func readPairingWindow(dir string) (string, bool) {
	f, err := os.OpenFile(filepath.Join(dir, pairingWindowFile), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}

	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > pairingWindowLimit {
		return "", false
	}

	data, err := io.ReadAll(io.LimitReader(f, pairingWindowLimit))
	if err != nil {
		return "", false
	}

	return strings.TrimSpace(string(data)), true
}

// pairingWindowOpen reports whether a pairing code is unexpired at now.
//
// The file sits where a sandboxed session can write. It is read as data and picks only between pinging
// and registering. A session that writes a time in it can bring back the registration loop an older
// node runs. One that deletes or corrupts it closes the window early. The node then only pings during a
// pairing, so a flood could evict the label and its code.
//
// An expiry more than a code's lifetime ahead was written by no pairing, or by one before the clock was
// set back.
func pairingWindowOpen(dir string, now time.Time) bool {
	text, ok := readPairingWindow(dir)
	if !ok {
		return false
	}

	expires, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return false
	}

	left := expires.Sub(now)

	return left > 0 && left <= wire.PairingCodeExpiry
}

func removePairingWindow(dir string) error {
	if err := os.Remove(filepath.Join(dir, pairingWindowFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}

// refusedScope reports whether the broker refused a call because the label acts in no scope: nobody
// bound it while cross-user features are on, or it is bound to another user while they are off.
func refusedScope(err error) bool {
	var refused *wire.Error

	return errors.As(err, &refused) && refused.Code == wire.CodeForbidden
}

// shouldRegister decides what a waiting node does next. It registers while a pairing code is unexpired,
// since only a registration refreshes its last contact, which keeps its label and code from being
// evicted. Otherwise it pings, which costs the broker no write and counts against no limit.
func (n *Node) shouldRegister(ctx context.Context) bool {
	if pairingWindowOpen(n.opts.StateDir, n.opts.Now()) {
		return true
	}

	err := n.cl.call(ctx, wire.PathPing, wire.Ping{Version: wire.Current}, nil)

	var refused *wire.Error

	switch {
	case err == nil, errors.As(err, &refused) && refused.Code == wire.CodeUnauthorized:
		// The broker takes the node, or does not know its key, so it evicted or forgot the label.
		n.pingFailure = ""

		return true
	case refusedScope(err):
		n.pingFailure = ""
	case ctx.Err() == nil:
		// Any other answer, and no answer, says nothing about the label. It is worth a line, since
		// the node would otherwise look as if it only waits to be accepted.
		n.warnPing(err)
	}

	return false
}

// warnPing reports a failed ping, once for each change of failure.
func (n *Node) warnPing(err error) {
	failure := err.Error()

	// A transport error carries ports and times that differ from one try to the next, so its digits
	// are left out of the comparison.
	var transport *url.Error
	if errors.As(err, &transport) {
		failure = strings.Map(dropDigit, failure)
	}

	if failure == n.pingFailure {
		return
	}

	n.pingFailure = failure
	n.warn(fmt.Sprintf("cannot ping the broker: %v", err))
}

func dropDigit(r rune) rune {
	if unicode.IsDigit(r) {
		return -1
	}

	return r
}
