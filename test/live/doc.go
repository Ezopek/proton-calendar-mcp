// Package live holds the opt-in live tier: the harness that records fixtures
// from the real locked Backend on the dev Profile, first the reads and then, as
// stages of their own, event_create, event_update and event_delete.
//
// Nothing here runs against Proton by default. The checks and the recording
// logic (refuse.go, parse.go, harness.go, write.go) are plain code with offline tests that
// use synthetic input and a fake Backend, so the default gate runs them on every
// supported platform. The one test that starts the real thing, TestRecordFirstFixtures
// (live_test.go), needs the build tag live and PROTON_CALENDAR_MCP_LIVE=1; without them it
// does not exist or skips, and starts no Backend.
//
// Every Backend invocation goes through internal/runner: a runner.Host
// with a closed list of commands (Allowed), one call Session per invocation, the
// read kind for reads. The first recording (Run) uses no other kind: it records nothing
// that writes, not even a dry run. The one dry run the live tier runs is that of `calendar events update`, in the drop stage, which records the `removed_exceptions` of an update. The write stages (RunWrites, TestRecordCreateFixtures; RunUpdates, TestRecordUpdateFixtures; RunDeletes, TestRecordDeleteFixtures; RunDrops, TestRecordDropFixtures)
// are a second, separate opt-in: PROTON_CALENDAR_MCP_LIVE_WRITE=1 and a configuration
// in read-write mode. They run only on the dev Profile and in the test Calendar, create a
// few synthetic Events (titles starting pcm-live-), change them, read them back, and delete every
// Event they made, recorded or not; the only writes they may run are `calendar events create`,
// `calendar events update` and `calendar events delete`. Raw Backend output is held in memory only and
// reaches disk through tools/fixturerecord, scrubbed.
//
// The acceptance run (TestAcceptWrites, accept_live_test.go; guards in accept.go) is a third,
// separate thing: it records nothing. It starts the shipped Server as an MCP server and
// drives its Tools as a client would, in read-write mode and then in read-only mode, on the
// dev Profile and in the test Calendar, with the same opt-in as the write stages plus a
// read-only configuration of the same Profile. It creates only Events whose title starts
// with AcceptPrefix and this run's stamp, and deletes only those.
package live
