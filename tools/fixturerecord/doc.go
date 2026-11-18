// Package fixturerecord is the single writer of the fixture manifest: {argv minus volatile parts -> stdout, stderr, exit}, which the fake
// Backend replays and the Contract tests read. It also holds the scrub lint.
//
// The seam for the live recording: the only way in is
// Recorder.Record(argv, stdout, stderr, exit) with the raw Backend output as
// bytes. Whoever runs the real Backend does it through internal/runner,
// not here, and hands the result over. Record scrubs in memory; nothing but
// scrubbed text is ever held for writing, and Write puts a whole fixture set
// (testdata/backend/<fork-tag>/fixtures) on disk only after checking it again
// with the same rules the lint applies.
//
// Scrubbing. IDs, UIDs, e-mails, names, tokens and URLs become deterministic
// placeholders that keep the length and the character classes of the original
// (letters stay letters of the same case, digits stay digits, separators stay),
// so a placeholder ID still passes the ID charset and the decoders. A
// placeholder is a pure function of kind and value, so the same value is the
// same placeholder in every command's fixture. Placeholder e-mails and URLs sit
// on the reserved host example.test. The manifest lists every placeholder it
// uses; the lint treats a listed placeholder as scrubbed and anything else that
// looks like one of the kinds as a leak.
//
// What is recognised: values under JSON keys that name an ID, a UID, a name or
// a secret; e-mail and URL shapes; token shapes and secret contexts (found by
// asking the single redactor, internal/redact); quoted strings in non-JSON
// text; and every other occurrence of a value already seen. Detection that
// depends on a key table (see keyKind) is meant to be extended when the first
// real output shows the Backend's field names.
package fixturerecord
