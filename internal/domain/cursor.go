package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"strings"
	"time"
)

// The keyset cursor: "cur1." plus unpadded base64url of the JSON
// {q, after}. q is a hash of the normalized query; after is the sort key of the
// last row served. One format serves every listing Tool; this file is the only
// encoder and decoder.

const cursorPrefix = "cur1."

// EventPosition is the sort key of an Event row: its start, compared in
// UTC, and then its reference. An all-day row starts at 00:00 of its date in the
// request zone.
type EventPosition struct {
	Start time.Time
	Ref   string
}

// CompareEventPositions orders two rows: by start instant, then by reference,
// byte by byte. The Backend's own order (start, title) is not used.
func CompareEventPositions(a, b EventPosition) int {
	if c := a.Start.Compare(b.Start); c != 0 {
		return c
	}
	return strings.Compare(a.Ref, b.Ref)
}

// QueryHash is the q of a cursor: a digest of the parts that make a query the
// same query. Each part is length-prefixed, so no two part lists give one input.
func QueryHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte{byte(len(p) >> 24), byte(len(p) >> 16), byte(len(p) >> 8), byte(len(p))})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

type cursorWire struct {
	Q     string    `json:"q"`
	After afterWire `json:"after"`
}

type afterWire struct {
	Start string `json:"start"`
	Ref   string `json:"ref"`
}

// EncodeCursor writes the cursor that resumes after the given row.
func EncodeCursor(q string, after EventPosition) string {
	b, _ := json.Marshal(cursorWire{Q: q, After: afterWire{Start: after.Start.UTC().Format(time.RFC3339Nano), Ref: after.Ref}})
	return cursorPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor reads a cursor strictly: prefix, canonical unpadded base64url,
// exactly the members q and after.{start, ref}, a start written in UTC and a
// reference that DecodeEventRef accepts. A refusal is validation on the named
// field and never repeats the value.
func DecodeCursor(field, cur string) (q string, after EventPosition, e *Error) {
	refuse := func() (string, EventPosition, *Error) {
		return "", EventPosition{}, invalid(field, ReasonInvalidInput, "the cursor is not one this Server issued")
	}
	payload, ok := strings.CutPrefix(cur, cursorPrefix)
	if !ok {
		return refuse()
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(payload)
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) != payload {
		return refuse()
	}
	var w cursorWire
	if err := json.Unmarshal(raw, &w, json.RejectUnknownMembers(true)); err != nil || w.Q == "" {
		return refuse()
	}
	start, err := time.Parse(time.RFC3339Nano, w.After.Start)
	if err != nil || start.Location() != time.UTC || start.Format(time.RFC3339Nano) != w.After.Start {
		return refuse()
	}
	if _, bad := DecodeEventRef(field, w.After.Ref); bad != nil {
		return refuse()
	}
	return w.Q, EventPosition{Start: start, Ref: w.After.Ref}, nil
}
