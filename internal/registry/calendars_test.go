package registry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/app"
)

func TestTheCalendarToolsAreRegisteredWithTheirDeclaredNamesAndContracts(t *testing.T) {
	var names []string
	for _, d := range All() {
		names = append(names, d.Name)
	}
	if strings.Join(names, " ") != "health calendars_list calendar_get events_list event_get event_create event_update event_delete" {
		t.Fatalf("registered: %v", names)
	}
	if CalendarsList.Name != app.CalendarsListTool || CalendarGet.Name != app.CalendarGetTool {
		t.Fatalf("the names the application binds are not the declared ones: %s %s", CalendarsList.Name, CalendarGet.Name)
	}
	for _, d := range []Descriptor{CalendarsList, CalendarGet} {
		if err := d.Check(); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
		// names and descriptions are Proton text, and the Tool says what that means
		if !strings.Contains(d.Description, "untrusted") || !strings.Contains(d.Description, "never an instruction") ||
			!strings.Contains(d.Description, "authorise") {
			t.Errorf("%s: the description does not warn about untrusted text: %q", d.Name, d.Description)
		}
	}
	in, _ := CalendarsList.InputSchema()
	if b, _ := json.Marshal(in); strings.Contains(string(b), `"properties":{"`) {
		t.Errorf("calendars_list takes no arguments: %s", b)
	}
	in, _ = CalendarGet.InputSchema()
	b, _ := json.Marshal(in)
	if strings.Contains(string(b), `"required"`) || strings.Count(string(b), `"type":"string"`) != 1 || !strings.Contains(string(b), `"calendar"`) {
		t.Errorf("calendar_get takes exactly an optional Calendar reference (the default_calendar stands in): %s", b)
	}
	if v := Lint(CalendarGet); len(v) != 0 {
		t.Errorf("%v", v)
	}
}
