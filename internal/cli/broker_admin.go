package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/space-armada/nitipan/internal/broker"
	"github.com/space-armada/nitipan/internal/config"
	"github.com/space-armada/nitipan/internal/exitcode"
	"github.com/space-armada/nitipan/internal/node"
	"github.com/space-armada/nitipan/internal/wire"
)

// approvalWarning is printed with every approval. The broker grants mail only on a proof no session can
// make, and a command run on the broker host proves it only while no agent session runs as that OS user.
const approvalWarning = `Approval is a command run on the broker host. It is a proof only while no agent session runs as this OS
user on this host. A session that did could approve its own machine.`

// approvalCmds are the commands that approve or admit a machine, and take that back.
func (a *app) approvalCmds() []*cobra.Command {
	approve := &cobra.Command{
		Use:   "approve [<label>] <fingerprint>",
		Short: "Pin the key with the fingerprint to a label, bind the label to the broker owner, and discard its other pending keys",
		Long: `Approve a key by its fingerprint. With a label, pin the key to that label. Run this on the broker host.

Without a label, approve a machine before the broker has seen it. A key that one label already holds is pinned at once.
When several labels hold it, the command lists them and you name one. Otherwise the approval waits for the first machine
that presents the key, and lets that machine register even while the broker holds its limit of unapproved labels.
'nitipan broker pending' lists a waiting approval, and 'nitipan broker withdraw' removes it.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return a.runBrokerApproveFingerprint(cmd, args[0])
			}

			return a.runBrokerApprove(cmd, args[0], args[1])
		},
	}

	admitMachine := &cobra.Command{
		Use:   "admit-machine <fingerprint>",
		Short: "Let a machine register past the broker's limit of unapproved labels, without approving it",
		Long: `Admit the first machine that presents the key, so it can register even while the broker holds its limit of
unapproved labels. It stays unapproved and bound to nobody, so a coworker can still pair it to themselves. To admit a
person, use 'nitipan broker admit'.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.runBrokerAdmitMachine(cmd, args[0]) },
	}

	withdraw := &cobra.Command{
		Use:   "withdraw <fingerprint>",
		Short: "Remove the approval and admission waiting for a fingerprint",
		Args:  cobra.ExactArgs(1),
		RunE:  func(cmd *cobra.Command, args []string) error { return a.runBrokerWithdraw(cmd, args[0]) },
	}

	return []*cobra.Command{approve, admitMachine, withdraw}
}

func (a *app) brokerAdminCmds() []*cobra.Command {
	pending := &cobra.Command{
		Use:   "pending",
		Short: "List the labels waiting for approval, with the fingerprints of their keys",
		Long: `List every label that is not approved, and the key fingerprints waiting under it. Run this on the broker
host. Compare a fingerprint with the one the machine's node prints (nitipan node fingerprint) before you
approve it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.runBrokerPending(cmd) },
	}

	forget := &cobra.Command{
		Use:   "forget <label>",
		Short: "Unpin a label whose machine was reinstalled or wiped",
		Long: `Unpin the label and drop its node's key. Mail still queued for the label waits for its next approved key and
is never handed to an unapproved one. Mail already stored on the machine and never read bounces to its
senders without its body. To remove the label for good, run 'nitipan broker delete <label>' next.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runBrokerAdmin(cmd, broker.AdminPathForget, map[string]string{"label": args[0]},
				fmt.Sprintf("forgot %s. Approve the machine's new key with: nitipan broker approve %s <fingerprint>\n", args[0], args[0]))
		},
	}

	confirmUpgrade := &cobra.Command{
		Use:   "confirm-upgrade",
		Short: "Delete the kept previous store file, making a rollback impossible",
		Long: `Delete the broker.json.v1 file kept beside the store after the migration to store 2.0. After this runs,
a rollback to a broker that reads only store 1.x is impossible. The pre-upgrade keys and every key forgotten since the
upgrade are refused after a rollback.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runBrokerAdmin(cmd, broker.AdminPathConfirmUpgrade, nil,
				"confirmed the upgrade. A rollback is now impossible.\n")
		},
	}

	breakLease := &cobra.Command{
		Use:   "break <lease-id>",
		Short: "End any broker lease from the broker host",
		Long: `End a broker lease as the broker owner. This breaks any lease, including another user's live shared lease.
Run this on the broker host. The holder's node writes them a notice that names the broker owner.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runBrokerAdmin(cmd, broker.AdminPathBreak, map[string]string{"lease_id": args[0]},
				fmt.Sprintf("broke lease %s\n", args[0]))
		},
	}

	crossUser := &cobra.Command{
		Use:   "cross-user <true|false>",
		Short: "Turn cross-user features on or off",
		Long: `Turn cross-user features on or off on the broker host. Turning them on takes effect at once. The command
then prints every label nobody bound. Each is refused from then on, until it is approved on the broker host or bound on
the sign-in page.

Run 'nitipan broker pending' and 'nitipan broker bindings' first to see which labels that will be.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.runBrokerCrossUser(cmd, args[0]) },
	}

	admissions := &cobra.Command{
		Use:   "admissions",
		Short: "List the people who signed in on the sign-in page and are not admitted",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return a.runBrokerAdmissions(cmd) },
	}

	admit := &cobra.Command{
		Use:   "admit <issuer> <sub> <email>",
		Short: "Admit a person as a new user, by the issuer plus sub their identity provider names them with",
		Args:  cobra.ExactArgs(3),
		RunE:  func(cmd *cobra.Command, args []string) error { return a.runBrokerAdmit(cmd, args[0], args[1], args[2]) },
	}

	link := &cobra.Command{
		Use:   "link <issuer> <sub> <user-id>",
		Short: "Map another issuer plus sub to an existing user",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runBrokerAdmin(cmd, broker.AdminPathLink, map[string]string{"issuer": args[0], "sub": args[1], "user_id": args[2]},
				fmt.Sprintf("linked issuer %s sub %s to user %s\n", args[0], args[1], args[2]))
		},
	}

	bindings := &cobra.Command{
		Use:   "bindings",
		Short: "List each user's bound labels, with when each label's node was last seen",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return a.runBrokerBindings(cmd) },
	}

	revokeUser := &cobra.Command{
		Use:   "revoke-user <user-id>",
		Short: "Forget all of a user's labels, remove their admissions, and end their leases",
		Long: `Forget every label bound to the user, remove every issuer plus sub that resolves to them, and drop every
delegation and mail grant naming them. Every lease held for the user, and every lease their labels hold, ends,
and each holder's node writes a notice.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.runBrokerRevokeUser(cmd, args[0]) },
	}

	deleteLabel := &cobra.Command{
		Use:   "delete <label>",
		Short: "Delete a forgotten label, with its mail, leases, and delegations",
		Long: `Remove a forgotten label. Run this on the broker host, after 'nitipan broker forget <label>'. It cannot be undone.

Mail still waiting for the label bounces to its senders, and mail the label sent is still delivered. The label's
leases end, and every delegation to it is dropped. The broker keeps which machine had the label, so no other machine
can take it. That machine may register again, as a new label that nobody approved.

On a label that was already deleted, the command removes what was kept, so another machine may take the label.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.runBrokerDelete(cmd, args[0]) },
	}

	cmds := []*cobra.Command{pending, forget, deleteLabel, confirmUpgrade, breakLease, crossUser, admissions, admit, link, bindings, revokeUser}

	return append(cmds, a.approvalCmds()...)
}

// errBrokerOutdated means the running broker has no route for a command this nitipan has. The broker
// restarts only when its owner restarts it, so it can be older than the CLI after an upgrade.
var errBrokerOutdated = errors.New("the running broker does not know this command, since it is older than this nitipan. " +
	"Restart the broker, then run the command again")

// adminAnswer sends one request to the admin socket and decodes a 2xx answer into out, when out is not nil.
// Any other status becomes the broker's refusal.
func (a *app) adminAnswer(method, path string, body, out any) error {
	resp, err := a.adminCall(method, path, body)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return adminRefusal(resp)
	}

	if out == nil {
		return nil
	}

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding the answer from %s: %w", path, err)
	}

	return nil
}

// adminRefusal reads why the admin socket refused. A broker's own refusal carries an error body with a
// code. A missing route answers a plain "not found" with none.
func adminRefusal(resp *http.Response) error {
	var e wire.Error

	_ = json.NewDecoder(resp.Body).Decode(&e)

	switch {
	case e.Code != "":
		return fmt.Errorf("the broker refused: %s", e.Message)
	case resp.StatusCode == http.StatusNotFound:
		return errBrokerOutdated
	}

	return fmt.Errorf("the broker answered %s", resp.Status)
}

func (a *app) runBrokerAdmissions(cmd *cobra.Command) error {
	var ans broker.AdminAdmissions
	if err := a.adminAnswer(http.MethodGet, broker.AdminPathAdmissions, nil, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if len(ans.Admissions) == 0 {
		_, err := fmt.Fprintln(out, "no one is waiting for admission")

		return err
	}

	for _, ad := range ans.Admissions {
		fmt.Fprintf(out, "%s  issuer %s  sub %s  first signed in %s\n", ad.Email, ad.Issuer, ad.Sub, ad.FirstSeen.Format(timeLayout))
	}

	_, err := fmt.Fprintln(out, "\nAdmit a person with: nitipan broker admit <issuer> <sub> <email>")

	return err
}

func (a *app) runBrokerAdmit(cmd *cobra.Command, issuer, sub, email string) error {
	var user broker.UserRecord
	if err := a.adminAnswer(http.MethodPost, broker.AdminPathAdmit, map[string]string{"issuer": issuer, "sub": sub, "email": email}, &user); err != nil {
		return err
	}

	_, err := fmt.Fprintf(cmd.OutOrStdout(), "admitted %s as user %s, with user label %s\n", user.Email, user.ID, user.UserLabel)

	return err
}

func (a *app) runBrokerBindings(cmd *cobra.Command) error {
	var ans broker.AdminBindings
	if err := a.adminAnswer(http.MethodGet, broker.AdminPathBindings, nil, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if len(ans.Bindings) == 0 {
		_, err := fmt.Fprintln(out, "no label is bound to a user")

		return err
	}

	byUser := map[string][]broker.AdminBinding{}

	for _, bd := range ans.Bindings {
		byUser[bd.UserID] = append(byUser[bd.UserID], bd)
	}

	for _, userID := range slices.Sorted(maps.Keys(byUser)) {
		labels := byUser[userID]
		fmt.Fprintf(out, "%s  %s  user %s\n", labels[0].UserLabel, labels[0].Email, userID)

		for _, bd := range labels {
			seen := "never seen"
			if !bd.LastSeen.IsZero() {
				seen = "last seen " + bd.LastSeen.Format(timeLayout)
			}

			fmt.Fprintf(out, "    %s  %s  %s  %s  bound %s\n", bd.Label, bd.Host, bd.User, seen, bd.BoundAt.Format(timeLayout))
		}
	}

	return nil
}

func (a *app) runBrokerRevokeUser(cmd *cobra.Command, userID string) error {
	var ans broker.RevokedUser
	if err := a.adminAnswer(http.MethodPost, broker.AdminPathRevokeUser, map[string]string{"user_id": userID}, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	fmt.Fprintf(out, "revoked user %s\n", userID)
	fmt.Fprintf(out, "  forgot labels: %s\n", listOrNone(ans.Labels))
	fmt.Fprintf(out, "  ended leases: %s\n", listOrNone(ans.Leases))

	_, err := fmt.Fprintf(out, "  removed %d admissions, %d delegations, and %d mail grants\n", ans.Admissions, ans.Delegations, ans.MailGrants)

	return err
}

func (a *app) runBrokerDelete(cmd *cobra.Command, label string) error {
	var ans broker.AdminDeleted
	if err := a.adminAnswer(http.MethodPost, broker.AdminPathDelete, map[string]string{"label": label}, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if ans.Cleared {
		fmt.Fprintf(out, "cleared the deleted label %s. Another machine may take it now.\n", label)
	} else {
		fmt.Fprintf(out, "deleted %s\n", label)
	}

	fmt.Fprintf(out, "  ended leases: %s\n", listOrNone(ans.Leases))
	fmt.Fprintf(out, "  bounced %d messages, dropped %d waiting bounces, and removed %d delegations\n",
		ans.Bounced, ans.DroppedBounces, ans.Delegations)

	_, err := fmt.Fprintf(out, "  discarded awaited approvals: %s\n", listOrNone(ans.Awaited))

	return err
}

// timeLayout is how the broker-host commands print a time.
const timeLayout = "2006-01-02 15:04:05 MST"

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}

	return strings.Join(items, ", ")
}

func (a *app) runBrokerCrossUser(cmd *cobra.Command, arg string) error {
	enable, err := strconv.ParseBool(arg)
	if err != nil {
		return fmt.Errorf("%w: %q is not true or false", exitcode.ErrUsage, arg)
	}

	var ans broker.AdminCrossUser
	if err := a.adminAnswer(http.MethodPost, broker.AdminPathCrossUser, map[string]bool{"enable": enable}, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if !ans.Enabled {
		_, err = fmt.Fprintln(out, "cross-user features are off.")

		return err
	}

	if len(ans.Unbound) > 0 {
		fmt.Fprintln(out, "These labels are bound to nobody. Each is refused from now on, until it is approved on the broker host or bound on the sign-in page:")

		for _, label := range ans.Unbound {
			fmt.Fprintf(out, "  %s\n", label)
		}

		fmt.Fprintln(out)
	}

	_, err = fmt.Fprintln(out, "cross-user features are on.")

	return err
}

// adminClient talks to the broker's admin socket. No network path reaches it.
func (a *app) adminClient() (*http.Client, error) {
	path := a.deps.AdminSocket

	if path == "" {
		home, err := a.deps.UserHome()
		if err != nil {
			return nil, err
		}

		cfg, err := config.LoadBroker(home, os.Getuid())
		if err != nil {
			return nil, err
		}

		store := cfg.Store
		if store == "" {
			store = broker.DefaultStorePath(home)
		}

		path = broker.AdminSocketPath(store)
	}

	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
			if err != nil {
				return nil, fmt.Errorf("reaching the broker's admin socket %s. Run this on the broker host, as the OS user the broker "+
					"runs as, with the broker running: %w", filepath.Clean(path), err)
			}

			return conn, nil
		},
	}}, nil
}

func (a *app) adminCall(method, path string, body any) (*http.Response, error) {
	cl, err := a.adminClient()
	if err != nil {
		return nil, err
	}

	var rd io.Reader

	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding the request: %w", err)
		}

		rd = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, "http://broker-admin"+path, rd)
	if err != nil {
		return nil, fmt.Errorf("building the request: %w", err)
	}

	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}

	return resp, nil
}

func (a *app) runBrokerAdmin(cmd *cobra.Command, path string, body any, done string) error {
	if err := a.adminAnswer(http.MethodPost, path, body, nil); err != nil {
		return err
	}

	_, err := fmt.Fprint(cmd.OutOrStdout(), done)

	return err
}

func (a *app) runBrokerApprove(cmd *cobra.Command, label, fingerprint string) error {
	var ans broker.AdminApproved

	body := map[string]string{"label": label, "fingerprint": fingerprint}
	if err := a.adminAnswer(http.MethodPost, broker.AdminPathApprove, body, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if ans.Pinned {
		bound := ""
		if ans.Owner != "" {
			bound = fmt.Sprintf(" It is bound to the broker owner, %s.", ans.Owner)
		}

		_, err := fmt.Fprintf(out, "approved %s with key %s.%s\n\n%s\n", label, fingerprint, bound, approvalWarning)

		return err
	}

	binds := ""
	if ans.Owner != "" {
		binds = fmt.Sprintf(", and binds to the broker owner, %s", ans.Owner)
	}

	_, err := fmt.Fprintf(out, "recorded the approval of key %[2]s for %[1]s, but no key with that fingerprint has reached the broker.\n"+
		"The label pins the first key that presents it%[4]s. Nothing is pinned until then. If you mistyped the fingerprint,\n"+
		"check it against the machine's own: nitipan node fingerprint\n\n%[3]s\n", label, fingerprint, approvalWarning, binds)

	return err
}

// advance sends a command that names a key and no label.
func (a *app) advance(path, fingerprint string, out any) error {
	return a.adminAnswer(http.MethodPost, path, map[string]string{"fingerprint": fingerprint}, out)
}

func (a *app) runBrokerApproveFingerprint(cmd *cobra.Command, fingerprint string) error {
	var ans broker.AdminAdvanced
	if err := a.advance(broker.AdminPathApproveFingerprint, fingerprint, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	switch {
	case ans.Pinned:
		bound := ""
		if ans.Owner != "" {
			bound = fmt.Sprintf(" It is bound to the broker owner, %s.", ans.Owner)
		}

		_, err := fmt.Fprintf(out, "approved %s with key %s.%s\n\n%s\n", ans.Label, fingerprint, bound, approvalWarning)

		return err
	case ans.Refused != "":
		_, err := fmt.Fprintf(out, "recorded the approval of key %[1]s, but it does not apply to %[2]s: %[3]s.\n"+
			"It can apply to %[2]s once you run: nitipan broker forget %[2]s\n"+
			"Otherwise run this command again once that reason is gone, or approve by label: "+
			"nitipan broker approve %[2]s %[1]s\n"+
			"To drop the approval, run: nitipan broker withdraw %[1]s\n\n%[4]s\n",
			fingerprint, ans.Label, ans.Refused, approvalWarning)

		return err
	}

	_, err := fmt.Fprintf(out, "recorded the approval of key %s. No label holds it yet, and the first machine that presents it "+
		"is approved.\nIf you mistyped the fingerprint, check it against the machine's own: nitipan node fingerprint\n\n%s\n",
		fingerprint, approvalWarning)

	return err
}

func (a *app) runBrokerAdmitMachine(cmd *cobra.Command, fingerprint string) error {
	var ans broker.AdminAdvanced
	if err := a.advance(broker.AdminPathAdmitMachine, fingerprint, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	fmt.Fprintf(out, "admitted the machine with key %s. It is not approved, and it stays bound to nobody until it is "+
		"paired or approved.\n", fingerprint)

	switch {
	case ans.Refused != "":
		fmt.Fprintf(out, "The admission does not apply to %[1]s: %[2]s.\nIt can apply to %[1]s once you run: "+
			"nitipan broker forget %[1]s\n", ans.Label, ans.Refused)
	case ans.Label != "":
		fmt.Fprintf(out, "Label %s holds the key now.\n", ans.Label)
	}

	return nil
}

func (a *app) runBrokerWithdraw(cmd *cobra.Command, fingerprint string) error {
	var ans broker.AdminWithdrawn
	if err := a.advance(broker.AdminPathWithdraw, fingerprint, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	for _, w := range ans.Removed {
		fmt.Fprintf(out, "withdrew the %s of key %s, recorded %s\n", w.Kind, w.Fingerprint, w.At.Format(timeLayout))
	}

	return nil
}

func (a *app) runBrokerPending(cmd *cobra.Command) error {
	var ans broker.AdminPending
	if err := a.adminAnswer(http.MethodGet, broker.AdminPathPending, nil, &ans); err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if len(ans.Labels) == 0 && len(ans.Waiting) == 0 {
		fmt.Fprintln(out, "every label is approved")

		return nil
	}

	for _, l := range ans.Labels {
		state := "pending approval"
		if l.Awaiting != "" {
			state = "approved in advance, waiting for key " + l.Awaiting
		}

		switch {
		case l.Pinned:
			state = "approved, with another key waiting"
		case l.Forgotten:
			state = "forgotten, waiting for a new key"
		}

		fmt.Fprintf(out, "%s  %s  %s  %s\n", l.Label, l.Host, l.User, state)

		for _, k := range l.Keys {
			fmt.Fprintf(out, "    key %s  last presented %s\n", k.Fingerprint, k.At.Format(timeLayout))
		}
	}

	if len(ans.Waiting) == 0 {
		return nil
	}

	if len(ans.Labels) > 0 {
		fmt.Fprintln(out)
	}

	fmt.Fprintln(out, "Waiting for a machine, with no label named:")

	for _, w := range ans.Waiting {
		covers := "the first machine that presents it"
		if w.Machine != nil {
			covers = fmt.Sprintf("machine %s, uid %d", w.Machine.MachineID, w.Machine.UID)
		}

		fmt.Fprintf(out, "  %s of key %s  recorded %s  for %s\n", w.Kind, w.Fingerprint, w.At.Format(timeLayout), covers)

		for _, label := range slices.Sorted(maps.Keys(w.Refused)) {
			fmt.Fprintf(out, "    not applied to %s: %s\n", label, w.Refused[label])
		}
	}

	return nil
}

func (a *app) nodeFingerprintCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "fingerprint",
		Short: "Print the fingerprint of this node's key, for the broker's approve command",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fp, err := a.nodeFingerprint()
			if err != nil {
				return err
			}

			_, err = fmt.Fprintln(cmd.OutOrStdout(), fp)

			return err
		},
	}
}

func (a *app) nodeFingerprint() (string, error) {
	dir, err := a.deps.StateDir()
	if err != nil {
		return "", fmt.Errorf("resolving the state directory: %w", err)
	}

	fp, err := node.Fingerprint(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", exitcode.ErrUsage, err)
	}

	return fp, nil
}

func (a *app) nodePairCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pair",
		Short: "Print the fingerprint and a fresh pairing code for binding this node on the broker page",
		Long: `Print this node's label, the fingerprint of its key, and a fresh four-word pairing code. The code expires
in 10 minutes. Bind the node on the broker's sign-in page by entering the label and this code. The node
must have run once, so the broker has its key.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.runNodePair(cmd) },
	}
}

func (a *app) runNodePair(cmd *cobra.Command) error {
	home, err := a.deps.UserHome()
	if err != nil {
		return err
	}

	cfg, err := config.LoadNode(home, os.Getuid())
	if err != nil {
		return err
	}

	dir, err := a.deps.StateDir()
	if err != nil {
		return fmt.Errorf("resolving the state directory: %w", err)
	}

	machine, err := a.deps.Machine()
	if err != nil {
		return fmt.Errorf("identifying this machine: %w", err)
	}

	fp, err := node.Fingerprint(dir)
	if err != nil {
		return fmt.Errorf("%w: %w", exitcode.ErrUsage, err)
	}

	code := broker.GeneratePairingCode()

	label, err := node.Pair(context.Background(), cfg, dir, machine.ID, os.Getuid(), broker.HashPairingCode(code), a.deps.Now)

	// The broker holds the code even when the node could not record its expiry, so it is still printed.
	switch {
	case errors.Is(err, node.ErrPairingWindow):
		fmt.Fprintf(cmd.ErrOrStderr(), "nitipan: warning: %v. The code works. Bind the node soon, since the broker may drop "+
			"a waiting machine that does not register during a flood.\n", err)
	case err != nil:
		return fmt.Errorf("sending the pairing code to the broker: %w", err)
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Label: %s\nFingerprint: %s\nPairing code: %s\n\n"+
		"This code expires in 10 minutes. Bind the node on the broker's sign-in page with its label and this code.\n",
		label, fp, code)

	return err
}

func (a *app) nodeRekeyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rekey",
		Short: "Generate a new instance key for a forgotten label",
		Long: `Remove the old instance key and generate a fresh random one. Use this after the broker owner ran
'nitipan broker forget' on your label. After rekeying, approve the new key on the broker host or bind
it through the sign-in page with a fresh pairing code from 'nitipan node pair'.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := a.deps.StateDir()
			if err != nil {
				return fmt.Errorf("resolving the state directory: %w", err)
			}

			switch err := node.Rekey(dir); {
			case errors.Is(err, node.ErrPairingWindowKept):
				fmt.Fprintf(cmd.ErrOrStderr(), "nitipan: warning: %v. The new key is in place. Remove that path by hand, or "+
					"'nitipan node pair' cannot record when its code expires.\n", err)
			case err != nil:
				return fmt.Errorf("%w: %w", exitcode.ErrUsage, err)
			}

			fp, err := node.Fingerprint(dir)
			if err != nil {
				return fmt.Errorf("%w: %w", exitcode.ErrUsage, err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "Generated a new instance key.")
			fmt.Fprintf(out, "New fingerprint: %s\n\n", fp)
			fmt.Fprintln(out, "Approve the new key with:")
			fmt.Fprintln(out, "  On the broker host: nitipan broker approve <label> "+fp)
			fmt.Fprintln(out, "  Or on the sign-in page: nitipan node pair, then bind with the code")

			return nil
		},
	}
}
