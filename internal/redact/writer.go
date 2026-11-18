package redact

import "io"

type writer struct{ w io.Writer }

// Writer returns an io.Writer that masks secrets in everything written to w.
// Each Write is redacted on its own, so a secret split across two Writes is
// not seen; callers that format a whole line first (fmt.Fprintf does) are safe.
// It reports the length of the caller's data, not of the masked text.
func Writer(w io.Writer) io.Writer { return writer{w} }

func (x writer) Write(p []byte) (int, error) {
	if _, err := x.w.Write([]byte(String(string(p)))); err != nil {
		return 0, err
	}
	return len(p), nil
}
