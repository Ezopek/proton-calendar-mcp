// Package redact is the one place that decides what may leave the process: String masks JSON-quoted
// secrets, bearer and token-shaped strings, session identifiers and link or booking URLs, plus every URL the process
// has been told about. Writer and NewSlogHandler put the same function in front of an io.Writer and a slog handler.
package redact
