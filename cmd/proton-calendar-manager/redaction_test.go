package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/mcp"
)

const (
	pastedToken = "sk-0123456789abcdefABCDEF"
	pastedBear  = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
)

// Whatever the command prints passes through the one redactor.
// The command echoes parts of its own arguments in its usage errors, and a
// token pasted into the wrong place is the realistic leak.
func TestCommandOutputIsRedacted(t *testing.T) {
	cases := map[string][]string{
		"an unknown command":              {pastedToken},
		"an unknown command, bearer form": {"bearer " + pastedBear},
		"an unexpected doctor argument":   {"doctor", "--gate-only", pastedToken},
		"an unknown doctor flag":          {"doctor", "--" + pastedBear},
		"a doctor argument with a URL":    {"doctor", "https://calendar.proton.me/bookings#pk=abc123def456&sk=ghi789"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(args, &out, &errOut)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d", code, exitUsage)
			}
			for _, leak := range []string{pastedToken, pastedBear, "abc123def456", "ghi789"} {
				if strings.Contains(errOut.String(), leak) || strings.Contains(out.String(), leak) {
					t.Errorf("%q reached the output: %q %q", leak, out.String(), errOut.String())
				}
			}
			if !strings.Contains(errOut.String(), "usage:") {
				t.Errorf("the message lost its meaning: %q", errOut.String())
			}
		})
	}
}

// Control: ordinary output is not touched.
func TestOrdinaryOutputIsUnchanged(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, &out, &errOut); code != exitOK || out.String() != "proton-calendar-manager "+version+"\n" || errOut.Len() != 0 {
		t.Fatalf("%d %q %q", code, out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"frobnicate"}, &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), `unknown command "frobnicate"`) {
		t.Fatalf("%d %q", code, errOut.String())
	}
}

// Over-redaction control: the lines doctor prints carry SHA-256 digests on
// purpose. Through the same redacting writers `run` uses, they survive.
func TestRedactionKeepsTheDigestsDoctorPrints(t *testing.T) {
	_, server, lock := install(t, "version\n5.1.0-ezop.1")
	be, err := os.ReadFile(filepath.Join(filepath.Dir(server), "backend", memberName()))
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := runDoctor([]string{"--gate-only"}, mcp.DiagnosticWriter(&out), mcp.DiagnosticWriter(&errOut), deps(server, lock)); code != 0 {
		t.Fatalf("exit %d %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), hashOf(be)) {
		t.Fatalf("the digest was masked: %q", out.String())
	}

	p := lock.Platforms[backendlock.CurrentPlatform()]
	p.BinarySHA256 = hashOf([]byte("the locked build, which this is not"))
	lock.Platforms[backendlock.CurrentPlatform()] = p
	out.Reset()
	errOut.Reset()
	if code := runDoctor([]string{"--gate-only"}, mcp.DiagnosticWriter(&out), mcp.DiagnosticWriter(&errOut), deps(server, lock)); code == 0 {
		t.Fatal("a checksum mismatch passed")
	}
	if !strings.Contains(errOut.String(), p.BinarySHA256) || !strings.Contains(errOut.String(), hashOf(be)) {
		t.Fatalf("a digest was masked: %q", errOut.String())
	}
}
