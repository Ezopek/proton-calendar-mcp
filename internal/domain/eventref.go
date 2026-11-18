package domain

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

// The Event reference: "ev1." plus unpadded base64url of <backend event
// id> or of <series id>|<occurrence key>. The key is the Occurrence's original
// start (its RECURRENCE-ID): YYYYMMDDTHHMMSSZ in UTC for a timed Event and
// YYYYMMDD for an all-day one, and an exception uses the same form. A reference
// depends on no zone and on no title. It is unsigned and opaque to Consumers.
// This file is the only encoder and decoder.

const (
	eventRefPrefix = "ev1."
	timedKeyLayout = "20060102T150405Z"
	dayKeyLayout   = "20060102"
	idSeparator    = "|"
)

// EventRef is a decoded Event reference: the Backend's event ID (the Series' ID
// for an Occurrence) and, for an Occurrence, its key.
type EventRef struct {
	ID  string
	Key string // empty for a one-off Event
}

// IsOccurrence reports whether the reference names an Occurrence of a Series.
func (r EventRef) IsOccurrence() bool { return r.Key != "" }

// TimedKey is the key of a timed Occurrence: its original start in UTC.
func TimedKey(start time.Time) string { return start.UTC().Format(timedKeyLayout) }

// AllDayKey is the key of an all-day Occurrence: its date.
func AllDayKey(day Date) string { return day.t.Format(dayKeyLayout) }

// ParseKey reads an Occurrence key back: the original start as an instant for a
// timed key, and the date (00:00 UTC of it) with allDay true for an all-day one.
func ParseKey(key string) (t time.Time, allDay, ok bool) {
	if !validKey(key) {
		return time.Time{}, false, false
	}
	if t, err := time.Parse(timedKeyLayout, key); err == nil {
		return t, false, true
	}
	t, _ = time.Parse(dayKeyLayout, key)
	return t, true, true
}

var errEventRef = errors.New("not an Event reference")

// idChar is the character set of a Backend event ID: Proton's IDs are base64url
// with padding.
func idChar(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '='
}

func validID(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !idChar(id[i]) {
			return false
		}
	}
	return true
}

// validKey is the key grammar, checked as a date or a date-time that exists and
// reads back the same.
func validKey(key string) bool {
	for _, layout := range []string{timedKeyLayout, dayKeyLayout} {
		if t, err := time.Parse(layout, key); err == nil && t.Format(layout) == key {
			return true
		}
	}
	return false
}

// EncodeEventRef writes the reference for an ID and, for an Occurrence, its key.
// It refuses what DecodeEventRef would refuse, so no producer can write a
// reference that no Tool can read.
func EncodeEventRef(id, key string) (string, error) {
	if !validID(id) || key != "" && !validKey(key) {
		return "", errEventRef
	}
	raw := id
	if key != "" {
		raw += idSeparator + key
	}
	return eventRefPrefix + base64.RawURLEncoding.EncodeToString([]byte(raw)), nil
}

// DecodeEventRef reads a reference strictly: the prefix, the unpadded canonical
// base64url, the ID character set and the key grammar. A refusal is validation
// on the named field and never repeats the value.
func DecodeEventRef(field, ref string) (EventRef, *Error) {
	refuse := func() (EventRef, *Error) {
		return EventRef{}, invalid(field, ReasonInvalidInput, "the Event reference is not one this Server issued")
	}
	payload, ok := strings.CutPrefix(ref, eventRefPrefix)
	if !ok {
		return refuse()
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(payload)
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) != payload { // the decoder skips line breaks
		return refuse()
	}
	id, key, hasKey := strings.Cut(string(raw), idSeparator)
	if !validID(id) || hasKey && !validKey(key) {
		return refuse()
	}
	return EventRef{ID: id, Key: key}, nil
}
