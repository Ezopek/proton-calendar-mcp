// Package config reads the Operator's one TOML file at startup and builds the effective
// configuration. Decoding is strict: an unknown key, a wrong type, an out-of-range value, a loosened gated policy
// without its flag, or a key about the Pinned version or a checksum refuses start, naming the key and never a value.
// A PROTON_CALENDAR_MANAGER_<KEY> environment variable counts only for a key the file lists in allow_env_overrides. Nothing here
// opens a second file or reloads; nothing starts a server.
package config
