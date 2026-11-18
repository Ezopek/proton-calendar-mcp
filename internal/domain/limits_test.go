package domain

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// The limits table. The test owns these numbers on purpose: a limit that
// changes in limits.go must show up as a failure here, and a limit added there
// without a row here fails the second test.
var fr13 = map[string]struct {
	got  int
	want int
}{
	"MaxTitleChars":               {MaxTitleChars, 255},
	"MaxDescriptionChars":         {MaxDescriptionChars, 3000},
	"MaxLocationChars":            {MaxLocationChars, 255},
	"MaxCalendarNameChars":        {MaxCalendarNameChars, 100},
	"MaxAttendeesPerEvent":        {MaxAttendeesPerEvent, 100},
	"MaxRemindersPerEvent":        {MaxRemindersPerEvent, 10},
	"MaxDefaultTimedReminders":    {MaxDefaultTimedReminders, 5},
	"MaxDefaultAllDayReminders":   {MaxDefaultAllDayReminders, 5},
	"MaxRepetitions":              {MaxRepetitions, 49},
	"MaxRepetitionsWithAttendees": {MaxRepetitionsWithAttendees, 499},
	"MaxMembersPerShare":          {MaxMembersPerShare, 49},
	"MaxPublicLinksPerCalendar":   {MaxPublicLinksPerCalendar, 5},
}

func TestTheLimitsAreExactlyTheProtonLimits(t *testing.T) {
	for name, c := range fr13 {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", name, c.got, c.want)
		}
	}
	if MinDate != "1970-01-01" || MaxDate != "2037-12-31" {
		t.Errorf("dates %s..%s", MinDate, MaxDate)
	}
}

// Every integer constant declared in limits.go has a row in the table above.
func TestEveryLimitConstantIsInTheTable(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "limits.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			for i, n := range s.(*ast.ValueSpec).Names {
				v := s.(*ast.ValueSpec).Values[i]
				if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.INT {
					seen++
					if id, ok := s.(*ast.ValueSpec).Type.(*ast.Ident); !ok || id.Name != "int" {
						t.Errorf("limit %s is not an explicitly typed int", n.Name)
					}
					if _, ok := fr13[n.Name]; !ok {
						t.Errorf("limit %s = %s has no row in the limits table test", n.Name, lit.Value)
					}
					if _, err := strconv.Atoi(lit.Value); err != nil {
						t.Errorf("%s: %v", n.Name, err)
					}
				}
			}
		}
	}
	if seen != len(fr13) {
		t.Errorf("limits.go declares %d integer limits, the table has %d", seen, len(fr13))
	}
}
