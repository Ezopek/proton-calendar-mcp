package protoncli

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// GateProbe asks a Backend executable for its version by running the fixed
// invocation `<path> version` through the runner (this package is the
// only caller of runner.Spawn). It satisfies backendlock.Probe; the gate
// compares the returned token with the lock's version.
type GateProbe struct {
	// Timeout can only shorten the runner's ceiling for the gate invocation.
	Timeout time.Duration
}

// Version runs the Backend and returns the token of its `Version:` line. Every
// failure is an error with a fixed text: nothing the Backend printed is echoed.
func (p GateProbe) Version(ctx context.Context, path string) (string, error) {
	res, err := runner.Spawn(ctx, runner.Request{Kind: runner.KindGateVersion, Path: path, Timeout: p.Timeout})
	if err != nil {
		return "", errors.New("version check failed: " + err.Error())
	}
	v, err := parseVersion(string(res.Stdout))
	if err != nil {
		return "", errors.New("version check failed: " + err.Error())
	}
	return v, nil
}

// versionToken is what a version looks like once it has been cut out of the
// output: a short run of letters, digits and . _ + - that starts with a letter
// or digit. The gate still compares it with the lock by exact equality.
var versionToken = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

// parseVersion reads the output of `proton version`, which looks like
//
//	Version:   5.1.0-ezop.1
//	Go:        go1.27.0
//	Platform:  linux/amd64
//	Revision:  fd3d3ad200b6
//
// (observed with the real locked binary). It takes the one line that starts
// with `Version:` at the first column; the other lines are ignored. A missing,
// repeated, empty or malformed Version line is an error.
func parseVersion(out string) (string, error) {
	found := ""
	count := 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		rest, ok := strings.CutPrefix(line, "Version:")
		if !ok {
			continue
		}
		count++
		if count > 1 {
			return "", errors.New("the output has more than one Version line")
		}
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			return "", errors.New("the Version line is malformed")
		}
		fields := strings.Fields(rest)
		if len(fields) != 1 || !versionToken.MatchString(fields[0]) {
			return "", errors.New("the Version line does not hold a single plausible version")
		}
		found = fields[0]
	}
	if count == 0 {
		return "", errors.New("the output has no Version line")
	}
	return found, nil
}
