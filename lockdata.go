// Package lockdata embeds backend.lock.json, the file that names the official proton-cli
// release the Server trusts as its Backend. The package exists only
// because an embed directive cannot reach a file in a parent directory: the
// lock lives at the repository root, and internal/backendlock parses these
// bytes.
package lockdata

import _ "embed"

// Data is the content of backend.lock.json, compiled into the program.
//
//go:embed backend.lock.json
var Data []byte
