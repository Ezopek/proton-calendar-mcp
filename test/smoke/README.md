# Client smoke test

A fake-backed MCP server for pointing real clients at, to see whether they accept
an `isError` result whose body is the `ok: false` envelope, which protocol version
they negotiate, and how long they wait for a tool. It is not shipped and is not the
product. It uses no Proton account, no credential and no network.

`smoke` serves the Tools of the registry (`health`, the Calendar Tools
`calendars_list` and `calendar_get`, and the Event Tools `events_list` and
`event_get`, which read the fake and are not what the tests exercise; the smoke
Server is read-only, so the write Tools `event_create`, `event_update` and `event_delete` are registered and not served), plus two
Tools of its own (`smoke_probe`, which does
nothing, and `smoke_sleep`, which waits), through the same packages the product
uses: the serving gate, the redacting transport, the real version gate on a **lock
built for the fake**. The product's embedded lock and its binary are not touched.

```
smoke --fake <fakeproton> --work <new dir> --mode ok|version|checksum --log <file>
```

- `ok`: the fake is the locked Backend. `version`: it reports 5.1.0, so the gate
  fails and every Tool but `health` answers `backend_version_mismatch`.
  `checksum`: the lock names another checksum, so the fake is never started.
- `--log` gets the negotiation (read from the frames) and one line per tool call
  (name, milliseconds, whether it was an error); never arguments or results.

`go test ./test/smoke` drives it with the Go SDK's client over real pipes. That is
the only thing the test run proves; what the real clients do was recorded by hand,
once, with the commands below (and was not rerun when this file was last edited).

## What the real-client runs did and did not isolate

- **Server registration.** The server is given to each client for one invocation
  only (an explicit MCP configuration file for Claude Code, `-c` overrides for
  Codex). In the checks made after the runs, none of `~/.claude.json`,
  `~/.claude/settings.json` and `~/.codex/config.toml` mentions it.
- **Claude Code still read and wrote its own state.** It read the user's global
  settings and it updated `~/.claude.json` during the run. `--strict-mcp-config`
  kept the user's other MCP servers out; `--tools ""` removed the built-in tools.
  `--allowedTools` did **not** limit what was exposed: all three smoke Tools were
  offered to the model under `bypassPermissions`; the prompt asked for two and only
  those two were called. Exclusive two-tool enforcement was not demonstrated.
- **Codex** was run with `--ignore-user-config`, so none of the user's configuration
  or MCP servers was loaded, plus `--ephemeral` and a read-only sandbox.
  `default_tools_approval_mode="approve"` pre-approves every tool of the smoke server.
- Both clients were run **headless** (`claude -p`, `codex exec --json`). No
  interactive screen of either was seen, so nothing here says how either looks to a
  person.
- Results are one sample each. Codex completed a 75 s call (75 066 ms at the Server):
  that shows it tolerated more than 60 s and gives no upper bound. Claude Code's
  tool timeout is unknown.

## Reproducing the real-client runs (instructions; bounded, one call each)

These spend model quota. Check it first. Run from the repository
root. The scratch directory is created under `$TMPDIR`, which must be set to your
approved scratch directory (there is deliberately no `/tmp` fallback), and is removed
at the end.

```sh
umask 077
T=$(mktemp -d "${TMPDIR:?set TMPDIR to your approved scratch directory}/pcm-smoke-XXXXXX") &&
mkdir -p "$T/cwd-claude" "$T/cwd-codex" "$T/out" &&
go build -o "$T/smoke" ./test/smoke &&
go build -o "$T/fakeproton" ./internal/backend/protoncli/testdata/fakeproton
```

The prompts, exactly as used:

```sh
cat > "$T/prompt-claude.txt" <<'EOF'
You are a test harness. Do exactly this and nothing else.
1. Call the MCP tool mcp__smoke__health with the single argument {"verbose": true}.
2. Call the MCP tool mcp__smoke__smoke_probe with no arguments.
After each call, print one line: "CALL <tool>: error=<true|false>" and then the complete raw tool result text exactly as you received it.
Do not retry, do not call any other tool, do not interpret or fix anything. Then stop.
EOF
cat > "$T/prompt-codex.txt" <<'EOF'
You are a test harness. Do exactly this and nothing else.
1. Call the MCP tool "health" of the MCP server "smoke" with the single argument {"verbose": true}.
2. Call the MCP tool "smoke_probe" of the MCP server "smoke" with no arguments.
After each call, print one line: "CALL <tool>: error=<true|false>" and then the complete raw tool result text exactly as you received it.
Do not retry, do not call any other tool, do not run shell commands, do not interpret or fix anything. Then stop.
EOF
cat > "$T/prompt-codex-timeout.txt" <<'EOF'
You are a test harness. Do exactly this and nothing else.
Call the MCP tool "smoke_sleep" of the MCP server "smoke" once, with the single argument {"seconds": 75}.
Then print one line "CALL smoke_sleep:" followed by the complete raw tool result or error text exactly as you received it.
Do not retry, do not call any other tool, do not run shell commands. Then stop.
EOF
```

**Claude Code** (the process limit was 200 s; `--model sonnet`; `--mode version` so
the gate fails and `smoke_probe` is refused):

```sh
cat > "$T/claude-mcp.json" <<JSON
{"mcpServers":{"smoke":{"type":"stdio","command":"$T/smoke",
 "args":["--fake","$T/fakeproton","--work","$T/work-claude","--mode","version","--log","$T/out/claude-server.log"]}}}
JSON
cd "$T/cwd-claude" && timeout 200 \
  claude -p --model sonnet --mcp-config "$T/claude-mcp.json" --strict-mcp-config --tools "" \
  --allowedTools mcp__smoke__health mcp__smoke__smoke_probe --max-turns 5 --max-budget-usd 0.50 \
  --output-format stream-json --verbose --no-session-persistence --disable-slash-commands \
  < "$T/prompt-claude.txt" > "$T/out/claude-stream.jsonl" 2> "$T/out/claude-stderr.txt"; cd - >/dev/null
```

**Codex** (process limit 240 s; model `gpt-5.6-sol`, reasoning effort `low`). A
non-interactive run cannot ask, so the server's tools are pre-approved; with
`approval_policy="never"` and no approval mode Codex refuses the call itself and the
Server never sees it (that was the first, discarded attempt).

```sh
timeout 240 codex exec --json --ephemeral --ignore-user-config --skip-git-repo-check \
  --sandbox read-only -C "$T/cwd-codex" -m gpt-5.6-sol -c 'model_reasoning_effort="low"' \
  -c 'approval_policy="never"' -c "mcp_servers.smoke.command=\"$T/smoke\"" \
  -c "mcp_servers.smoke.args=[\"--fake\",\"$T/fakeproton\",\"--work\",\"$T/work-codex\",\"--mode\",\"version\",\"--log\",\"$T/out/codex-server.log\"]" \
  -c 'mcp_servers.smoke.default_tools_approval_mode="approve"' \
  - < "$T/prompt-codex.txt" > "$T/out/codex-stream.jsonl" 2> "$T/out/codex-stderr.txt"
```

**Codex timeout scenario** (the Server's `smoke_sleep` for 75 s, gate open: `--mode ok`;
same limits and flags):

```sh
timeout 240 codex exec --json --ephemeral --ignore-user-config --skip-git-repo-check \
  --sandbox read-only -C "$T/cwd-codex" -m gpt-5.6-sol -c 'model_reasoning_effort="low"' \
  -c 'approval_policy="never"' -c "mcp_servers.smoke.command=\"$T/smoke\"" \
  -c "mcp_servers.smoke.args=[\"--fake\",\"$T/fakeproton\",\"--work\",\"$T/work-codex-timeout\",\"--mode\",\"ok\",\"--log\",\"$T/out/codex-timeout-server.log\"]" \
  -c 'mcp_servers.smoke.default_tools_approval_mode="approve"' \
  - < "$T/prompt-codex-timeout.txt" > "$T/out/codex-timeout-stream.jsonl" 2> "$T/out/codex-timeout-stderr.txt"
```

Keep `$T/out` if the output is to be kept (it holds session ids and the user's hook
activity, so keep it private); then `rm -rf "$T"`.

Do not repeat these without a reason: the envelope has not changed since the last
recorded run unless `domain.Envelope` or the registry's output schema has.
