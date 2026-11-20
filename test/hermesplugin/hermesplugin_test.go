package hermesplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-manager/internal/registry"
)

const (
	pluginName = "proton-calendar-manager"
	skillName  = "proton-calendar"
)

// moduleRoot finds the directory with go.mod above the test's working directory.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// launchOf reads the one server the package declares: its name, command and args.
func launchOf(t *testing.T, pkg string) (name, command string, args []string) {
	t.Helper()
	servers, _ := readJSON(t, filepath.Join(pkg, "mcp.json"))["mcpServers"].(map[string]any)
	if len(servers) != 1 {
		t.Fatalf("mcp.json must declare exactly one server, has %d", len(servers))
	}
	for n, v := range servers {
		s := v.(map[string]any)
		if s["type"] != "stdio" {
			t.Fatalf("server %s: type %v, want stdio", n, s["type"])
		}
		name, command = n, s["command"].(string)
		for _, a := range s["args"].([]any) {
			args = append(args, a.(string))
		}
	}
	return name, command, args
}

func TestPackageHoldsOnlyTheThreeFiles(t *testing.T) {
	pkg := filepath.Join(moduleRoot(t), "hermes")
	var files []string
	err := filepath.WalkDir(pkg, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(pkg, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	want := []string{"mcp.json", "plugin.json", "skills/" + skillName + "/SKILL.md"}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("package files = %v, want %v (no binary, no code)", files, want)
	}

	manifest := readJSON(t, filepath.Join(pkg, "plugin.json"))
	if manifest["$schema"] != "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json" || manifest["name"] != pluginName {
		t.Errorf("plugin.json: schema %v, name %v", manifest["$schema"], manifest["name"])
	}
	mcp := readJSON(t, filepath.Join(pkg, "mcp.json"))
	if mcp["$schema"] != "https://agent-plugins.org/schemas/1.0.0/mcp.schema.json" {
		t.Errorf("mcp.json schema = %v", mcp["$schema"])
	}
	_, command, args := launchOf(t, pkg)
	if command != "proton-calendar-manager" || strings.Join(args, " ") != "serve" {
		t.Errorf("mcp.json launches %q %v, want proton-calendar-manager serve (no path, no --config: the file is per host)", command, args)
	}
}

var frontmatter = regexp.MustCompile(`(?s)\A---\nname: ([^\n]+)\ndescription: ([^\n]+)\n(?:license: [^\n]+\n)?---\n`)

func TestSkillDescribesTheTools(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(moduleRoot(t), "hermes", "skills", skillName, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	m := frontmatter.FindStringSubmatch(text)
	if m == nil || m[1] != skillName || len(m[2]) > 1024 {
		t.Fatalf("SKILL.md frontmatter does not name %q with a description of at most 1024 characters", skillName)
	}

	// The two lists in the section "Which Tools you have" are the registry's, split by Effect.
	var alwaysLine, writeLine string
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "- **Always"):
			alwaysLine = line
		case strings.HasPrefix(line, "- **Only in `read-write` mode:**"):
			writeLine = line
		}
	}
	if alwaysLine == "" || writeLine == "" {
		t.Fatal("SKILL.md lacks the lists of read Tools and of write Tools")
	}
	for _, d := range registry.All() {
		ref := "`" + d.Name + "`"
		inAlways, inWrite := strings.Contains(alwaysLine, ref), strings.Contains(writeLine, ref)
		switch d.Effect {
		case registry.EffectRead:
			if !inAlways || inWrite {
				t.Errorf("read Tool %s must be listed as always available and not as read-write only", d.Name)
			}
		case registry.EffectMutating:
			if inAlways || !inWrite {
				t.Errorf("write Tool %s must be listed as read-write only", d.Name)
			}
		}
	}

	// The retired machinery is not to be mentioned at all.
	for _, word := range []string{"preview", "confirm", "token", "approv", "policy", "policies"} {
		if strings.Contains(strings.ToLower(text), word) {
			t.Errorf("SKILL.md mentions %q", word)
		}
	}
}

// buildServer builds the Server and returns a directory that holds it; put it on PATH.
func buildServer(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	name := "proton-calendar-manager"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	cmd := exec.Command("go", "build", "-mod=readonly", "-o", filepath.Join(bin, name), "./cmd/proton-calendar-manager")
	cmd.Dir = moduleRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// serverConfig writes the per-host configuration the packaged command reads by default, under a fresh HOME.
func serverConfig(t *testing.T, home, mode, stateDir string) {
	t.Helper()
	dir := filepath.Join(home, ".config", "proton-calendar-manager")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("profile = \"calendar-dev\"\ndefault_zone = \"Europe/Warsaw\"\nmode = %q\nstate_dir = %q\n",
		mode, filepath.ToSlash(stateDir))
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantTools(mode string) []string {
	var names []string
	for _, d := range registry.All() {
		if d.Effect == registry.EffectRead || mode == "read-write" {
			names = append(names, d.Name)
		}
	}
	sort.Strings(names)
	return names
}

// TestMCPJSONCommandServesTheModeOfTheHostConfig runs the command of mcp.json as Hermes does: found on PATH,
// with the environment Hermes gives a stdio server (a baseline, every XDG_* variable of its own process) and no
// --config, so the file is the host's own, at the default place for that environment.
func TestMCPJSONCommandServesTheModeOfTheHostConfig(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux is the first runtime")
	}
	bin := buildServer(t)
	_, command, args := launchOf(t, filepath.Join(moduleRoot(t), "hermes"))
	for _, mode := range []string{"read-only", "read-write"} {
		for _, xdg := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/xdg=%v", mode, xdg), func(t *testing.T) {
				home := t.TempDir()
				env := []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + home, "USER=test", "LANG=C.UTF-8", "TMPDIR=" + os.TempDir()}
				if xdg {
					// The file is only under XDG_CONFIG_HOME; HOME has none.
					cfgHome := t.TempDir()
					serverConfig(t, cfgHome, mode, filepath.Join(home, "state"))
					env = append(env, "XDG_CONFIG_HOME="+filepath.Join(cfgHome, ".config"))
				} else {
					serverConfig(t, home, mode, filepath.Join(home, "state"))
				}
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")) // so that exec finds the command by name
				cmd := exec.Command(command, args...)
				cmd.Env = env
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				cs, err := sdk.NewClient(&sdk.Implementation{Name: "hermesplugin-test", Version: "0"}, nil).Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer cs.Close()
				tools, err := cs.ListTools(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, tool := range tools.Tools {
					got = append(got, tool.Name)
				}
				sort.Strings(got)
				if strings.Join(got, ",") != strings.Join(wantTools(mode), ",") {
					t.Fatalf("tools in %s mode = %v, want %v", mode, got, wantTools(mode))
				}
			})
		}
	}
}

// ---- the Hermes tests: a throwaway Hermes home, never an existing one ----

// throwaway is a Hermes home built under a temporary directory and seeded with state the package must not touch.
type throwaway struct {
	t      *testing.T
	root   string // used as HOME
	home   string // used as HERMES_HOME
	bin    string // directory with the Server
	hermes string
}

var seedFiles = map[string]string{
	".env":                  "EXAMPLE_KEY=canary-value-not-a-secret\n",
	"auth.json":             `{"providers":{"example":{"token":"canary-credential"}}}` + "\n",
	"sessions/session.json": `{"id":"session-1","messages":[{"role":"user","content":"hello"}]}` + "\n",
}

const seedConfig = `model: example-model
approvals:
  mode: manual
mcp_servers:
  other:
    command: other-server
    args: [serve]
    tools:
      exclude: [danger]
`

func newThrowaway(t *testing.T, mode string) *throwaway {
	t.Helper()
	hermes, err := exec.LookPath("hermes")
	if err != nil {
		t.Skip("hermes is not installed here; this test runs only where it is")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed here")
	}
	if runtime.GOOS != "linux" {
		t.Skip("Linux is the first runtime")
	}
	root, err := os.MkdirTemp("", "hermesplugin-")
	if err != nil {
		t.Fatal(err)
	}
	// Hermes may still be finishing background work in its home when a command returns, so removal is retried.
	t.Cleanup(func() {
		for i := 0; i < 20; i++ {
			if os.RemoveAll(root) == nil {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Logf("could not remove the throwaway home %s", root)
	})
	h := &throwaway{t: t, root: root, home: filepath.Join(root, ".hermes"), bin: buildServer(t), hermes: hermes}

	// Never any existing Hermes home: this one must be new, under the temporary directory.
	if real, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(filepath.Join(real, ".hermes"), h.home); err == nil && !strings.HasPrefix(rel, "..") {
			t.Fatalf("the throwaway Hermes home %s is inside an existing one", h.home)
		}
	}
	if !strings.HasPrefix(h.home, os.TempDir()) {
		t.Fatalf("the throwaway Hermes home %s is not under the temporary directory", h.home)
	}
	h.write("config.yaml", seedConfig)
	for name, body := range seedFiles {
		h.write(name, body)
	}
	serverConfig(t, root, mode, filepath.Join(root, "state"))
	return h
}

func (h *throwaway) write(rel, body string) {
	h.t.Helper()
	p := filepath.Join(h.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *throwaway) read(rel string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.home, filepath.FromSlash(rel)))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// env is the whole environment of every command: nothing is inherited, so no existing profile or gateway can be reached.
func (h *throwaway) env() []string {
	return []string{
		"PATH=" + h.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + h.root,
		"HERMES_HOME=" + h.home,
		"USER=test",
		"LANG=C.UTF-8",
		"TMPDIR=" + os.TempDir(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
}

func (h *throwaway) run(name string, args ...string) string {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = h.root
	cmd.Env = h.env()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		h.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out.String())
	}
	return out.String()
}

func (h *throwaway) hermesRun(args ...string) string {
	h.t.Helper()
	return h.run(h.hermes, args...)
}

// sourceRepo commits a copy of the package into a repository of its own and returns the file:// source to install.
func (h *throwaway) sourceRepo() string {
	h.t.Helper()
	repo := filepath.Join(h.root, "source-repo")
	pkg := filepath.Join(moduleRoot(h.t), "hermes")
	err := filepath.WalkDir(pkg, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(pkg, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(repo, "hermes", rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o600)
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.run("git", "-C", repo, "init", "-q", "-b", "main")
	h.run("git", "-C", repo, "add", ".")
	h.run("git", "-C", repo, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-q", "-m", "package")
	return "file://" + filepath.ToSlash(repo) + "#hermes"
}

// untouched fails unless the seeded files other than the settings are byte for byte what they were, and the
// settings file is the seed plus exactly extra (what Hermes records about plugins) and, possibly, its version marker.
func (h *throwaway) untouched(step, extra string) {
	h.t.Helper()
	for name, want := range seedFiles {
		if got := h.read(name); got != want {
			h.t.Errorf("after %s: %s changed:\n%s", step, name, got)
		}
	}
	h.settingsAre(step, seedConfig+extra)
}

var versionMarker = regexp.MustCompile(`(?m)^_config_version: \d+\n`)

// settingsAre fails unless config.yaml is exactly want, not counting the version marker Hermes writes on its own.
func (h *throwaway) settingsAre(step, want string) {
	h.t.Helper()
	if got := versionMarker.ReplaceAllString(h.read("config.yaml"), ""); got != want {
		h.t.Errorf("after %s: config.yaml differs.\nwant:\n%s\ngot:\n%s", step, want, got)
	}
}

const (
	pluginsEnabled  = "plugins:\n  enabled:\n    - " + pluginName + "\n  disabled: []\n"
	pluginsDisabled = "plugins:\n  enabled: []\n  disabled:\n    - " + pluginName + "\n"
	pluginsNone     = "plugins:\n  enabled: []\n  disabled: []\n"
)

func TestHermesInstallEnableDisableRemove(t *testing.T) {
	h := newThrowaway(t, "read-only")
	src := h.sourceRepo()

	h.hermesRun("plugins", "validate", filepath.Join(moduleRoot(t), "hermes"))

	h.hermesRun("plugins", "install", src, "--no-enable")
	h.untouched("install", "")
	if _, err := os.Stat(filepath.Join(h.home, "plugins", pluginName, "mcp.json")); err != nil {
		t.Fatalf("install did not put the package in the throwaway home: %v", err)
	}
	if strings.Contains(h.hermesRun("plugins", "list", "--plain", "--enabled"), pluginName) {
		t.Error("the package is enabled before `hermes plugins enable`")
	}

	h.hermesRun("plugins", "enable", pluginName)
	h.untouched("enable", pluginsEnabled)
	if out := h.hermesRun("plugins", "list", "--plain", "--enabled"); !strings.Contains(out, pluginName) {
		t.Errorf("hermes plugins list does not show the package as enabled:\n%s", out)
	}
	h.hermesRun("plugins", "doctor", pluginName)

	h.hermesRun("plugins", "disable", pluginName)
	h.untouched("disable", pluginsDisabled)

	h.hermesRun("plugins", "remove", pluginName)
	h.untouched("remove", pluginsNone)
	if _, err := os.Stat(filepath.Join(h.home, "plugins", pluginName)); !os.IsNotExist(err) {
		t.Errorf("remove left the package behind: %v", err)
	}
}

// TestHermesManualEntry is the fallback: the same server as a hand-written mcp_servers entry. Hermes starts the
// real Server and lists its Tools, in each mode.
func TestHermesManualEntry(t *testing.T) {
	h := newThrowaway(t, "read-only")
	withEntry := strings.Replace(seedConfig, "mcp_servers:\n", "mcp_servers:\n  proton-calendar:\n    command: proton-calendar-manager\n    args: [serve]\n", 1)
	h.write("config.yaml", withEntry)
	for _, mode := range []string{"read-only", "read-write"} {
		serverConfig(t, h.root, mode, filepath.Join(h.root, "state"))
		out := h.hermesRun("mcp", "test", "proton-calendar")
		if want := fmt.Sprintf("Tools discovered: %d", len(wantTools(mode))); !strings.Contains(out, want) {
			t.Errorf("%s: hermes mcp test, want %q:\n%s", mode, want, out)
		}
		for _, name := range wantTools(mode) {
			if !regexp.MustCompile(`(?m)^\s+` + name + `\s`).MatchString(out) {
				t.Errorf("%s: hermes mcp test does not list %s:\n%s", mode, name, out)
			}
		}
		if mode == "read-only" && regexp.MustCompile(`(?m)^\s+event_(create|update|delete)\s`).MatchString(out) {
			t.Errorf("a write Tool is listed in read-only mode:\n%s", out)
		}
		h.settingsAre(mode, withEntry)
		for name, want := range seedFiles {
			if got := h.read(name); got != want {
				t.Errorf("%s changed", name)
			}
		}
	}
}
