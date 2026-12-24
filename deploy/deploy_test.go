// Package deploy_test checks the Kustomize base against the image and the broker that it runs. The
// render target shows only that the manifests build.
package deploy_test

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/space-armada/nitipan/internal/broker"
	"github.com/space-armada/nitipan/internal/config"
)

const (
	baseDir    = "kustomize/base"
	dockerfile = "../Dockerfile"
	buildFile  = "../cloudbuild.yaml"
)

type idTest struct {
	Name string

	// Arg is the Dockerfile's build argument, and Field a securityContext field that must equal it.
	Arg   string
	Field string

	// Required means the base must set the field. An optional field is checked only when it is set.
	Required bool
}

var idTests = []idTest{
	{Name: "the pod runs as the image's user", Arg: "BROKER_UID", Field: "runAsUser", Required: true},
	{Name: "the volume belongs to the image's group", Arg: "BROKER_GID", Field: "fsGroup", Required: true},
	{Name: "the pod runs as the image's group", Arg: "BROKER_GID", Field: "runAsGroup"},
}

// The broker refuses a config directory that its own user does not own, and it cannot write a volume
// that another group owns. The image and the base each state the numbers, so they can drift apart.
func TestBaseIDsMatchImage(t *testing.T) {
	image := readFile(t, dockerfile)
	manifests := baseManifests(t)

	for _, test := range idTests {
		t.Run(test.Name, func(t *testing.T) {
			arg := regexp.MustCompile(`(?m)^ARG `+test.Arg+`=(\d+)$`).FindAllStringSubmatch(image, -1)
			if len(arg) != 1 {
				t.Fatalf("the Dockerfile has %d ARG %s lines with a number, want 1", len(arg), test.Arg)
			}

			values := yamlValues(manifests, test.Field)
			if test.Required && len(values) == 0 {
				t.Fatalf("the base sets no %s", test.Field)
			}

			for _, v := range values {
				if v != arg[0][1] {
					t.Errorf("%s is %s, and the image's %s is %s", test.Field, v, test.Arg, arg[0][1])
				}
			}
		})
	}
}

// Each deployment names its own registry and tag with Kustomize images:. A registry path or a project
// committed here would reach everyone who reads the repo.
func TestBaseNamesNoRegistry(t *testing.T) {
	manifests := baseManifests(t)

	images := yamlValues(manifests, "image")
	if len(images) == 0 {
		t.Fatal("the base names no image")
	}

	for _, image := range images {
		if strings.ContainsAny(image, "/:@") {
			t.Errorf("image %q carries a registry path, a tag, or a digest", image)
		}
	}

	registry := regexp.MustCompile(`docker\.pkg\.dev|gcr\.io|docker\.io|ghcr\.io|quay\.io|registry\.k8s\.io|projects/`)
	if found := registry.FindString(manifests); found != "" {
		t.Errorf("the base names %q", found)
	}
}

// A config the broker refuses would render, and then fail in the cluster. So would a listen address
// that the pod's arguments or ports do not match.
func TestBaseConfigLoads(t *testing.T) {
	home := t.TempDir()

	if err := os.MkdirAll(config.Dir(home), 0o700); err != nil {
		t.Fatal(err)
	}

	data := readFile(t, filepath.Join(baseDir, config.BrokerFile))
	if err := os.WriteFile(filepath.Join(config.Dir(home), config.BrokerFile), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadBroker(home, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}

	manifests := baseManifests(t)

	args := regexp.MustCompile(`(?m)^[ \t-]*args:[ \t]*\[(.*)\]`).FindStringSubmatch(manifests)
	if args == nil {
		t.Fatal("the base sets no args list")
	}

	tls := cfg.CertFile != "" || cfg.KeyFile != ""
	if err := broker.CheckListen(cfg.Listen, tls, strings.Contains(args[1], `"--insecure"`)); err != nil {
		t.Error(err)
	}

	_, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		t.Fatal(err)
	}

	if ports := yamlValues(manifests, "containerPort"); !slices.Equal(ports, []string{port}) {
		t.Errorf("the container ports are %q, and the config listens on port %s", ports, port)
	}

	// The broker refuses the root of a volume, which belongs to root. The store's directory must be one
	// the broker creates below the mount.
	mounts := yamlValues(manifests, "mountPath")
	below := false

	for _, mount := range mounts {
		if filepath.Dir(filepath.Dir(cfg.Store)) == mount {
			below = true
		}
	}

	if !below {
		t.Errorf("store %q is not one directory below a mount in %q", cfg.Store, mounts)
	}
}

// The build's start test carries its own copy of the base's config and arguments. A copy that drifts
// would start-test a broker that no deployment runs. This reads the two lines that state them, and
// cannot show that the build passes.
func TestStartTestMatchesBase(t *testing.T) {
	build := readFile(t, buildFile)

	// The whole configs are compared, and as maps, since a typed decode drops a key it does not know.
	var baseConfig, buildConfig map[string]any

	base := readFile(t, filepath.Join(baseDir, config.BrokerFile))
	decodeJSON(t, base, &baseConfig)
	decodeJSON(t, onlyMatch(t, build, `(?m)^\s*echo '(\{.*\})' >/tmp/broker\.json$`), &buildConfig)

	if !reflect.DeepEqual(buildConfig, baseConfig) {
		t.Errorf("the start test's config is %v, and the base's is %v", buildConfig, baseConfig)
	}

	var baseArgs []string

	decodeJSON(t, onlyMatch(t, baseManifests(t), `(?m)^[ \t-]*args:[ \t]*(\[.*\])`), &baseArgs)

	buildArgs := strings.Fields(onlyMatch(t, build, `(?m)^\s*docker create .*"\$\$IMAGE" (.+)$`))
	if !slices.Equal(buildArgs, baseArgs) {
		t.Errorf("the start test runs %q, and the base runs %q", buildArgs, baseArgs)
	}

	var typed config.Broker

	decodeJSON(t, base, &typed)

	_, port, err := net.SplitHostPort(typed.Listen)
	if err != nil {
		t.Fatal(err)
	}

	if probed := onlyMatch(t, build, `http://127\.0\.0\.1:(\d+)/healthz`); probed != port {
		t.Errorf("the start test probes port %s, and the base listens on port %s", probed, port)
	}
}

// onlyMatch returns what pattern captures in text. It fails unless there is exactly one match, so that a
// reworded line cannot pass unchecked.
func onlyMatch(t *testing.T, text, pattern string) string {
	t.Helper()

	found := regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1)
	if len(found) != 1 {
		t.Fatalf("%d lines match %s, want 1", len(found), pattern)
	}

	return found[0][1]
}

func decodeJSON(t *testing.T, data string, into any) {
	t.Helper()

	if err := json.Unmarshal([]byte(data), into); err != nil {
		t.Fatalf("decoding %q: %v", data, err)
	}
}

// baseManifests joins the base's YAML files.
func baseManifests(t *testing.T) string {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(baseDir, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	if len(paths) == 0 {
		t.Fatalf("no manifests in %s", baseDir)
	}

	var all strings.Builder

	for _, path := range paths {
		all.WriteString(readFile(t, path))
		all.WriteString("\n")
	}

	return all.String()
}

// yamlValues returns the value of every line that sets key. It reads lines and not YAML, since the
// module has no YAML library.
func yamlValues(manifests, key string) []string {
	line := regexp.MustCompile(`(?m)^[ \t-]*` + key + `:[ \t]*(\S+)`)

	var out []string

	for _, match := range line.FindAllStringSubmatch(manifests, -1) {
		out = append(out, strings.Trim(match[1], `"'`))
	}

	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}
