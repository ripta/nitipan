package broker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/space-armada/nitipan/internal/handoff"
	"github.com/space-armada/nitipan/internal/keys"
	"github.com/space-armada/nitipan/internal/record"
	"github.com/space-armada/nitipan/internal/repoid"
	"github.com/space-armada/nitipan/internal/rootset"
	"github.com/space-armada/nitipan/internal/state"
	"github.com/space-armada/nitipan/internal/wire"
)

// These two variables widen the measurement past its one small fixture, which keeps every run of the
// tests free of any checkout but its own.
const (
	// measureReposEnv lists checkouts to measure, separated as PATH is. The derivation only reads them.
	measureReposEnv = "NITIPAN_MEASURE_REPOS"

	// measureMatrixEnv, when set, builds and measures the fixture repos for the worst shapes.
	measureMatrixEnv = "NITIPAN_MEASURE_MATRIX"
)

// claimSizes are the marshaled sizes, in bytes, of what one claim sends and makes the broker keep.
type claimSizes struct {
	entries, claim, lease, result, outcome int
}

// measureGit runs git in a fixture repo and returns what it prints.
func measureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()

	full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
		"-c", "init.defaultBranch=main"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = keys.CleanGitEnv(os.Environ())

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}

	return strings.TrimSpace(string(out))
}

// repoShape describes a fixture repo.
type repoShape struct {
	// Roots is how many unrelated histories HEAD merges, so how many root commits every entry lists.
	Roots int

	// Submodules is how many initialized submodules the repo holds. Nested is how many superprojects
	// stand above it.
	Submodules int
	Nested     int

	ObjectFormat string
}

// fixtureRepo builds a repo of the given shape and returns the innermost checkout a claim names.
func fixtureRepo(t *testing.T, shape repoShape) string {
	t.Helper()

	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	format := shape.ObjectFormat
	if format == "" {
		format = "sha1"
	}

	// A commit of the empty tree with a message of its own is a root of its own.
	rooted := func(dir string, roots int) {
		measureGit(t, dir, "init", "-q", "--object-format="+format)

		tree := measureGit(t, dir, "write-tree")
		args := []string{"commit-tree", tree, "-m", "merge"}

		var first string

		for i := range roots {
			first = measureGit(t, dir, "commit-tree", tree, "-m", fmt.Sprintf("%s root %d", dir, i))
			args = append(args, "-p", first)
		}

		head := first
		if roots > 1 {
			head = measureGit(t, dir, args...)
		}

		measureGit(t, dir, "update-ref", "HEAD", head)
	}

	// adopt records the repo at child as a submodule of the repo at dir, which needs no clone.
	adopt := func(dir, child string) {
		rel, err := filepath.Rel(dir, child)
		if err != nil {
			t.Fatal(err)
		}

		measureGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+measureGit(t, child, "rev-parse", "HEAD")+","+rel)
	}

	sub := func(dir, name string) string {
		child := filepath.Join(dir, name)
		if err := os.MkdirAll(child, 0o755); err != nil {
			t.Fatal(err)
		}

		rooted(child, shape.Roots)
		adopt(dir, child)

		return child
	}

	rooted(top, shape.Roots)

	inner := top
	for i := range shape.Nested {
		inner = sub(inner, fmt.Sprintf("nested-%d", i))
	}

	for i := range shape.Submodules {
		sub(inner, fmt.Sprintf("sub-%03d", i))
	}

	return inner
}

// claimEntries derives the entries of a claim over the paths, as runAcquireWide does. It compares names
// as a case-folding, normalizing volume does, which is the longer form of an entry.
func claimEntries(t *testing.T, paths ...string) []repoid.Name {
	t.Helper()

	d := &rootset.Deriver{}

	var results []rootset.Result

	for _, p := range paths {
		r, err := d.Derive(keys.Key{Path: p, FoldCase: true, Normalize: true})
		if err != nil {
			t.Fatal(err)
		}

		results = append(results, r)
	}

	return rootset.Union(results...)
}

// honestClaim is the claim forwardClaim sends for those entries, from a session with every holder field
// set.
func honestClaim(entries []repoid.Name, description string) wire.Claim {
	h := record.Holder{
		Agent: "claude-code", SessionID: "0b8f1c52-7d1e-4a2b-9c43-5e6f7a8b9c0d", Handle: "abandon-ability-able-about",
		Name: "refactor the storage layer", PID: 99999, User: "a-rather-long-user-name",
	}

	return wire.Claim{
		Version: wire.Current, ID: state.NewID(), Reach: wire.ReachShared, Entries: entries, Derivation: rootset.Version,
		Anchor: state.NewID(), ActingFor: h.User, Description: description,
		Holder: wire.Holder{
			Key: handoff.HolderKey(h, record.LivenessSession), Agent: h.Agent, SessionID: h.SessionID, Handle: h.Handle,
			Name: h.Name, PID: h.PID, User: h.User,
		},
	}
}

// unlimited lifts every limit a claim meets, so a shape past the limits can still be measured.
func unlimited(c *Config) {
	c.Limits.ClaimNames = 1 << 30
	c.Limits.Claim = 1 << 30
	c.Limits.StoredResult = 1 << 30
	c.Limits.UnapprovedBytes = 1 << 30
}

// measureClaim sends the claim to a broker of its own and returns the sizes of what it kept.
func measureClaim(t *testing.T, req wire.Claim) claimSizes {
	t.Helper()

	h := newHarness(t, unlimited)
	h.register(laptop)

	var res wire.Result
	if status := h.call(laptop, wire.PathClaim, req, &res); status != http.StatusOK || res.Code != wire.CodeGranted {
		t.Fatalf("claim: status %d, code %q, %s", status, res.Code, res.Message)
	}

	sent, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}

	d := h.data()

	var o outcome
	if err := json.Unmarshal(d.Outcomes[req.ID], &o); err != nil {
		t.Fatal(err)
	}

	return claimSizes{
		entries: len(req.Entries), claim: len(sent), lease: len(d.Leases[req.ID]), result: len(o.Result),
		outcome: len(d.Outcomes[req.ID]),
	}
}

// checkFits fails a claim that the default limits would refuse, or whose result they would trim.
func checkFits(t *testing.T, got claimSizes) {
	t.Helper()

	l := DefaultLimits

	if got.claim > l.Claim || got.result > l.StoredResult || got.entries > l.ClaimNames {
		t.Errorf("a claim of %d entries and %d bytes, with a result of %d bytes, is past the limits of %d, %d, and %d",
			got.entries, got.claim, got.result, l.ClaimNames, l.Claim, l.StoredResult)
	}
}

func logSizes(t *testing.T, what string, s claimSizes) {
	t.Helper()

	t.Logf("%-52s entries %5d  claim %7d  lease %7d  result %7d  outcome %7d", what, s.entries, s.claim, s.lease, s.result,
		s.outcome)
}

// TestAPlainClaimFitsTheDefaultLimits catches limits, or a claim format, under which the simplest claim
// of a checkout is refused.
func TestAPlainClaimFitsTheDefaultLimits(t *testing.T) {
	dir := fixtureRepo(t, repoShape{Roots: 1})

	got := measureClaim(t, honestClaim(claimEntries(t, dir), "docs work"))
	logSizes(t, "a one-root repo, whole checkout", got)
	checkFits(t, got)
}

// checkoutClaim is one claim measured on a real checkout.
type checkoutClaim struct {
	what, description string
	paths             []string
}

// TestMeasureClaimsOnCheckouts measures the largest claims people make on the checkouts the
// environment names: the whole checkout, and every top-level entry at once, each with a description at
// its limit too. Each must fit twice over.
func TestMeasureClaimsOnCheckouts(t *testing.T) {
	list := os.Getenv(measureReposEnv)
	if list == "" {
		t.Skipf("set %s to a list of checkouts to measure them", measureReposEnv)
	}

	for _, repo := range filepath.SplitList(list) {
		t.Run(filepath.Base(repo), func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(repo)
			if err != nil {
				t.Fatal(err)
			}

			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}

			var scopes []string

			for _, f := range files {
				if f.Name() != ".git" {
					scopes = append(scopes, filepath.Join(dir, f.Name()))
				}
			}

			long := strings.Repeat("d", DefaultLimits.ClaimDescription)

			for _, c := range []checkoutClaim{
				{"whole checkout", "docs work", []string{dir}},
				{"every top-level entry", "docs work", scopes},
				{"every top-level entry, longest description", long, scopes},
			} {
				got := measureClaim(t, honestClaim(claimEntries(t, c.paths...), c.description))
				logSizes(t, c.what, got)

				if got.claim > DefaultLimits.Claim/2 || got.result > DefaultLimits.StoredResult/2 {
					t.Errorf("%s: a claim of %d bytes with a result of %d bytes does not fit twice over", c.what, got.claim, got.result)
				}
			}
		})
	}
}

type shapeTest struct {
	Name  string
	Shape repoShape

	// Scopes is how many paths of the checkout one claim names. Zero is the whole checkout.
	Scopes int

	// PathBytes is the length of each path inside the checkout, when it matters.
	PathBytes int
}

var shapeTests = []shapeTest{
	{Name: "plain", Shape: repoShape{Roots: 1}},
	{Name: "2 roots", Shape: repoShape{Roots: 2}},
	{Name: "16 roots", Shape: repoShape{Roots: 16}},
	{Name: "64 roots", Shape: repoShape{Roots: 64}},
	{Name: "256 roots", Shape: repoShape{Roots: 256}},
	{Name: "8 scopes", Shape: repoShape{Roots: 1}, Scopes: 8},
	{Name: "64 scopes", Shape: repoShape{Roots: 1}, Scopes: 64},
	{Name: "256 scopes", Shape: repoShape{Roots: 1}, Scopes: 256},
	{Name: "320 scopes", Shape: repoShape{Roots: 1}, Scopes: 320},
	{Name: "384 scopes", Shape: repoShape{Roots: 1}, Scopes: 384},
	{Name: "1 submodule", Shape: repoShape{Roots: 1, Submodules: 1}},
	{Name: "16 submodules", Shape: repoShape{Roots: 1, Submodules: 16}},
	{Name: "128 submodules", Shape: repoShape{Roots: 1, Submodules: 128}},
	{Name: "nested 1 deep", Shape: repoShape{Roots: 1, Nested: 1}},
	{Name: "nested 4 deep", Shape: repoShape{Roots: 1, Nested: 4}},
	{Name: "heavy honest: 8 roots, 20 submodules, 16 scopes", Shape: repoShape{Roots: 8, Submodules: 20}, Scopes: 16},
	{Name: "SHA-256, 16 roots", Shape: repoShape{Roots: 16, ObjectFormat: "sha256"}},
	{Name: "one path of 4,095 bytes", Shape: repoShape{Roots: 1}, Scopes: 1, PathBytes: 4095},
}

// longPath returns a path of n bytes made of components a file system accepts.
func longPath(n int) string {
	var parts []string

	for n > 0 {
		size := min(n, 255)
		parts = append(parts, strings.Repeat("p", size))
		n -= size + 1
	}

	return strings.Join(parts, "/")
}

// TestMeasureClaimsOnFixtureShapes measures the repo shapes that make a claim large. It only reports,
// since some of them are past any limit worth setting.
func TestMeasureClaimsOnFixtureShapes(t *testing.T) {
	if os.Getenv(measureMatrixEnv) == "" {
		t.Skipf("set %s to build and measure the fixture repos", measureMatrixEnv)
	}

	for _, test := range shapeTests {
		t.Run(test.Name, func(t *testing.T) {
			dir := fixtureRepo(t, test.Shape)
			paths := []string{dir}

			if test.Scopes > 0 {
				paths = nil

				for i := range test.Scopes {
					rel := fmt.Sprintf("services/service-%03d", i)
					if test.PathBytes > 0 {
						rel = longPath(test.PathBytes)
					}

					paths = append(paths, filepath.Join(dir, rel))
				}
			}

			logSizes(t, test.Name, measureClaim(t, honestClaim(claimEntries(t, paths...), "docs work")))
		})
	}
}
