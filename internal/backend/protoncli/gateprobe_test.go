package protoncli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var fakeExe string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "protoncli-fake-*")
	if err != nil {
		panic(err)
	}
	cleanup := func() {
		if err := os.RemoveAll(dir); err != nil {
			println("could not remove the fake backend directory:", err.Error())
		}
	}
	name := "fakebackend"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fakeExe = filepath.Join(dir, name)
	out, err := exec.Command("go", "build", "-o", fakeExe, "../../runner/testdata/fakebackend").CombinedOutput()
	if err != nil {
		println("building the fake backend failed:", err.Error(), string(out))
		cleanup()
		os.Exit(2)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func backend(t *testing.T, mode string) string {
	t.Helper()
	b, err := os.ReadFile(fakeExe)
	if err != nil {
		t.Fatal(err)
	}
	name := "proton"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".mode", []byte(mode+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// realOutput is the output of `proton version` of the locked release
// v5.1.0-ezop.1, observed on linux/amd64 with the real binary.
const realOutput = "Version:   5.1.0-ezop.1\nGo:        go1.27.0\nPlatform:  linux/amd64\nRevision:  fd3d3ad200b6\n"

func TestParseVersionReadsTheRealOutput(t *testing.T) {
	for name, in := range map[string]string{
		"real output":          realOutput,
		"CRLF line endings":    strings.ReplaceAll(realOutput, "\n", "\r\n"),
		"extra lines around":   "banner\n" + realOutput + "Extra:     field\n",
		"no trailing newline":  strings.TrimSuffix(realOutput, "\n"),
		"tabs as separator":    "Version:\t5.1.0-ezop.1\n",
		"trailing blanks":      "Version:   5.1.0-ezop.1   \n",
		"snapshot token":       "Version:   5.1.0-SNAPSHOT-fd3d3ad\n",
		"upstream looking one": "Version:   5.1.0\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseVersion(in)
			if err != nil {
				t.Fatal(err)
			}
			want := "5.1.0-ezop.1"
			switch name {
			case "snapshot token":
				want = "5.1.0-SNAPSHOT-fd3d3ad"
			case "upstream looking one":
				want = "5.1.0"
			}
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestParseVersionRefusesAnythingElse(t *testing.T) {
	for name, in := range map[string]string{
		"empty":                 "",
		"no version line":       "hello\nGo: go1.27.0\n",
		"two version lines":     realOutput + "Version:   5.1.0-ezop.2\n",
		"empty token":           "Version:\n",
		"empty token, blanks":   "Version:    \n",
		"two tokens":            "Version:   5.1.0-ezop.1 extra\n",
		"no separator":          "Version:5.1.0-ezop.1\n",
		"lower case key":        "version:   5.1.0-ezop.1\n",
		"indented key":          "  Version:   5.1.0-ezop.1\n",
		"control character":     "Version:   5.1.0\x1b[31m\n",
		"non ascii token":       "Version:   5.1.0-\u202eezop.1\n",
		"token too long":        "Version:   " + strings.Repeat("9", 65) + "\n",
		"token starts with dot": "Version:   .5.1.0\n",
		"NUL inside":            "Version:   5.1.0\x00-ezop.1\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseVersion(in); err == nil {
				t.Fatalf("expected an error, got %q", got)
			}
		})
	}
}

func TestGateProbeAgainstTheFakeBackend(t *testing.T) {
	ctx := context.Background()
	got, err := GateProbe{}.Version(ctx, backend(t, "version\n5.1.0-ezop.1"))
	if err != nil || got != "5.1.0-ezop.1" {
		t.Fatalf("got %q, %v", got, err)
	}
	// An Upstream looking answer is returned as it is; deciding is the gate's job.
	got, err = GateProbe{}.Version(ctx, backend(t, "version\n5.1.0"))
	if err != nil || got != "5.1.0" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestGateProbeFailuresAreErrorsWithFixedText(t *testing.T) {
	for name, mode := range map[string]string{
		"non-zero exit": "exit\n3", "no version line": "noversion", "two version lines": "dupversion", "too much output": "huge\n5.1.0-ezop.1",
	} {
		t.Run(name, func(t *testing.T) {
			v, err := GateProbe{}.Version(context.Background(), backend(t, mode))
			if err == nil || v != "" {
				t.Fatalf("want an error and no version, got %q, %v", v, err)
			}
			for _, leak := range []string{"sk-0123456789", "fake failure", "hello", "xxxxxxxx"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("the error must not echo backend output: %q", err)
				}
			}
		})
	}
}

func TestGateProbeHonoursItsDeadlineAndTheCallersContext(t *testing.T) {
	start := time.Now()
	if _, err := (GateProbe{Timeout: 300 * time.Millisecond}).Version(context.Background(), backend(t, "hang")); err == nil {
		t.Fatal("want a timeout error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (GateProbe{}).Version(ctx, backend(t, "version\n5.1.0-ezop.1")); err == nil {
		t.Fatal("a cancelled context must not produce a version")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestGateProbeRefusesAPathItCannotRun(t *testing.T) {
	for _, path := range []string{"", "proton", filepath.Join(t.TempDir(), "missing"), t.TempDir()} {
		if v, err := (GateProbe{}).Version(context.Background(), path); err == nil || v != "" {
			t.Errorf("%q: want an error, got %q, %v", path, v, err)
		}
	}
}
