// Package live holds the opt-in live tier and, for now, only its first
// part: the harness that records the first fixtures from the real locked Backend
// on the dev Profile.
//
// Nothing here runs against Proton by default. The checks and the recording
// logic (refuse.go, parse.go, harness.go) are plain code with offline tests that
// use synthetic input and a fake Backend, so default CI covers them on Linux and
// Windows. The one test that starts the real thing, TestRecordFirstFixtures
// (live_test.go), needs the build tag live and PROTON_CALENDAR_MANAGER_LIVE=1; without them it
// does not exist or skips, and starts no Backend.
//
// Every Backend invocation goes through internal/runner: a runner.Host
// with a closed list of commands (Allowed), one call Session per invocation, the
// read kind for reads and the preview_dryrun kind for the one dry-run probe. The
// execution kind is never used. Raw Backend output is held in memory only and
// reaches disk through tools/fixturerecord, scrubbed.
package live
