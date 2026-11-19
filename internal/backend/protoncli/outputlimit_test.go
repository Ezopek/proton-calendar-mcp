package protoncli

import (
	"context"
	"strings"
	"testing"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// A listing that is longer than the Server reads is an explicit error that
// says what to do, and the Backend's output is not echoed.
func TestAListingBeyondTheOutputLimitIsAnExplicitError(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	huge := strings.Repeat("secret-looking-row\n", (64<<10)/len("secret-looking-row\n")+10)
	withRawManifest(t, r, fixtureRun{"calendar events list --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw" +
		" --after=2026-11-09 --before=2026-11-15 --limit=0 --page=0 --keyword=x --confirm=mutations=deny", huge, "", 0})
	q := port.EventsQuery{Zone: "Europe/Warsaw", After: "2026-11-09", Before: "2026-11-15", Keyword: "x"}
	_, err := r.begin(t, 1).Events(context.Background(), q)
	f := failure(t, err)
	if f.Code != string(domain.CodeBackendError) || !strings.Contains(f.Message, "64 KiB") || !strings.Contains(f.Message, "shorter date range") || strings.Contains(f.Message, "secret-looking") {
		t.Fatalf("%+v", f)
	}
}
