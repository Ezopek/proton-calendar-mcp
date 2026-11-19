// Package live holds the opt-in live tier: the harness that records fixtures
// from the real locked Backend on the dev Profile, first the reads and then, as a
// stage of its own, event_create.
//
// Nothing here runs against Proton by default. The checks and the recording
// logic (refuse.go, parse.go, harness.go, write.go) are plain code with offline tests that
// use synthetic input and a fake Backend, so default CI covers them on Linux and
// Windows. The one test that starts the real thing, TestRecordFirstFixtures
// (live_test.go), needs the build tag live and PROTON_CALENDAR_MANAGER_LIVE=1; without them it
// does not exist or skips, and starts no Backend.
//
// Every Backend invocation goes through internal/runner: a runner.Host
// with a closed list of commands (Allowed), one call Session per invocation, the
// read kind for reads. The first recording (Run) uses no other kind: it records nothing
// that writes, not even a dry run. The write stage (RunWrites, TestRecordCreateFixtures)
// is a second, separate opt-in: PROTON_CALENDAR_MANAGER_LIVE_WRITE=1 and a configuration
// in read-write mode. It runs only on the dev Profile and in the test Calendar, creates a
// few synthetic Events (titles starting pcm-live-), reads them back, and deletes every
// Event it made, recorded or not; the only writes it may run are `calendar events create`
// and `calendar events delete`. Raw Backend output is held in memory only and
// reaches disk through tools/fixturerecord, scrubbed.
package live
