package runner

import "github.com/Ezopek/proton-calendar-manager/internal/backendlock"

// Gate and Accepted name the types of the Host's gate fields. The command may
// import the gate but not the runner, and the adapter may import the runner but
// not the gate (the layering rules); the adapter's constructor takes these
// aliases, so the command can hand it a backendlock.Gate and the Result the
// startup check accepted without either package importing the other's side.
type (
	Gate     = backendlock.Gate
	Accepted = backendlock.Result
)
