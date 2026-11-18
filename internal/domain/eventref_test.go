package domain

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// A reference as the format writes it: ev1. plus unpadded base64url of <id> or of
// <series id>|<key>. The expected strings are computed by hand, not by the code.
const (
	idOne    = "NLa7mBFA8B5x7KaREfQowTkyeWAE9qGhh5eqFDJD7CrJ_TLqs0Pr1-0ABQS70ur0rnBf2KORG4k0tA8SDFh2gq=="
	idDashed = "-V840GscaC_N2HN14GHMC-mgcMzTjNIxzMO9E5EwrvQfpTxl-jSR7f7lWBoBdHtm2Stn77EHTgoMmipgkQ_81g=="
)

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestTheReferenceFormatOfAOneOffASeriesOccurrenceAnExceptionAndAnAllDayRow(t *testing.T) {
	cases := []struct {
		name, id, key, want string
	}{
		{"a one-off Event", idOne, "", "ev1." + b64(idOne)},
		{"an Occurrence of a Series", idOne, "20261109T090000Z", "ev1." + b64(idOne+"|20261109T090000Z")},
		{"an exception is the same form, with the key of the ORIGINAL start", idOne, "20261112T090000Z", "ev1." + b64(idOne+"|20261112T090000Z")},
		{"an all-day row", idOne, "20261111", "ev1." + b64(idOne+"|20261111")},
		{"an ID that starts with a dash", idDashed, "", "ev1." + b64(idDashed)},
	}
	for _, c := range cases {
		got, err := EncodeEventRef(c.id, c.key)
		if err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got, err, c.want)
			continue
		}
		if strings.ContainsAny(got, "=+/") {
			t.Errorf("%s: %q is not unpadded base64url", c.name, got)
		}
		ref, e := DecodeEventRef("event", got)
		if e != nil || ref.ID != c.id || ref.Key != c.key {
			t.Errorf("%s: decoded %+v %v", c.name, ref, e)
		}
	}
	// the literal bytes, so that the test does not rest on the helper alone
	if got, _ := EncodeEventRef("abc", "20261109"); got != "ev1.YWJjfDIwMjYxMTA5" {
		t.Errorf("literal: %q", got)
	}
}

func TestTheOccurrenceKeyIsTheOriginalStartInUTCOrTheDate(t *testing.T) {
	warsaw := mustZone(t, "Europe/Warsaw")
	start := time.Date(2026, 11, 9, 10, 0, 0, 0, warsaw)
	if got := TimedKey(start); got != "20261109T090000Z" {
		t.Errorf("a timed key is UTC: %q", got)
	}
	// the same instant read in another zone has the same key: a reference does not depend on the zone
	if got := TimedKey(start.In(mustZone(t, "America/New_York"))); got != "20261109T090000Z" {
		t.Errorf("zone-dependent key: %q", got)
	}
	if got := AllDayKey(mustDate(t, "2026-11-11")); got != "20261111" {
		t.Errorf("an all-day key is the date: %q", got)
	}
}

func TestStrictDecodingRejectsABadPrefixBase64CharsetAndKeyGrammar(t *testing.T) {
	good := "ev1." + b64(idOne)
	for name, ref := range map[string]string{
		"empty":                    "",
		"no prefix":                b64(idOne),
		"another version":          "ev2." + b64(idOne),
		"prefix in other case":     "EV1." + b64(idOne),
		"only the prefix":          "ev1.",
		"padded base64":            good + "==",
		"standard base64 alphabet": "ev1." + base64.StdEncoding.EncodeToString([]byte(idOne+"|20261109>>>")),
		"a plus sign":              "ev1.ab+c",
		"a newline inside":         "ev1." + good[4:10] + "\n" + good[10:],
		"a space":                  good + " ",
		"not base64 at all":        "ev1.!!!!",
		"an empty ID":              "ev1." + b64("|20261109"),
		"an empty key":             "ev1." + b64(idOne+"|"),
		"two separators":           "ev1." + b64(idOne+"|20261109|20261110"),
		"a space in the ID":        "ev1." + b64("ab cd"),
		"a slash in the ID":        "ev1." + b64("cal/ev"),
		"an @ in the ID":           "ev1." + b64("id@20261109"),
		"a quote in the ID":        "ev1." + b64(`ab"cd`),
		"a non-ASCII ID":           "ev1." + b64("idé"),
		"a control char in the ID": "ev1." + b64("id\x00x"),
		"a key without the Z":      "ev1." + b64(idOne+"|20261109T090000"),
		"a key in lower case":      "ev1." + b64(idOne+"|20261109t090000z"),
		"a key with an offset":     "ev1." + b64(idOne+"|20261109T090000+0100"),
		"a key with dashes":        "ev1." + b64(idOne+"|2026-11-09"),
		"a month 13":               "ev1." + b64(idOne+"|20261309"),
		"a day 32":                 "ev1." + b64(idOne+"|20261132"),
		"hour 24":                  "ev1." + b64(idOne+"|20261109T240000Z"),
		"minute 60":                "ev1." + b64(idOne+"|20261109T096000Z"),
		"a 29 February that fails": "ev1." + b64(idOne+"|20270229"),
		"a short date":             "ev1." + b64(idOne+"|2026119"),
		"a long date":              "ev1." + b64(idOne+"|202611099"),
		"a time without a date":    "ev1." + b64(idOne+"|T090000Z"),
	} {
		if got, e := DecodeEventRef("event", ref); e == nil {
			t.Errorf("%s: accepted %q as %+v", name, ref, got)
		} else {
			wantValidation(t, e, "event", ReasonInvalidInput, strings.TrimPrefix(ref, "ev1."))
		}
	}
	if _, e := DecodeEventRef("event", good); e != nil {
		t.Fatalf("the good reference was refused: %+v", *e)
	}
}

func TestDecodingRefusesANonCanonicalEncodingOfAGoodValue(t *testing.T) {
	// "ab" is "YWI" unpadded; "YWJ" decodes to the same bytes with a stray bit set
	if _, e := DecodeEventRef("event", "ev1.YWI"); e != nil {
		t.Fatalf("the canonical form was refused: %+v", *e)
	}
	if got, e := DecodeEventRef("event", "ev1.YWJ"); e == nil {
		t.Errorf("a non-canonical encoding was accepted: %+v", got)
	}
}

func TestEncodingRefusesWhatDecodingWouldRefuse(t *testing.T) {
	for _, c := range []struct{ id, key string }{
		{"", ""}, {"a b", ""}, {"a|b", ""}, {idOne, "2026-11-09"}, {idOne, "20261109T090000"}, {idOne, "x"}, {"é", ""},
	} {
		if got, err := EncodeEventRef(c.id, c.key); err == nil {
			t.Errorf("encoded %q %q as %q", c.id, c.key, got)
		}
	}
}

func TestADecodedReferenceNamesWhetherItIsAnOccurrence(t *testing.T) {
	one, _ := DecodeEventRef("event", "ev1."+b64(idOne))
	occ, _ := DecodeEventRef("event", "ev1."+b64(idOne+"|20261111"))
	if one.IsOccurrence() || !occ.IsOccurrence() {
		t.Errorf("%+v %+v", one, occ)
	}
}
