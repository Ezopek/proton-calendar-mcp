package protoncli

import (
	"fmt"
	"strings"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// humanVerificationWords are how the pinned build (v5.6.0) words a
// CAPTCHA demand that reached the top unanswered (internal/cli/root.go,
// hvFinalError): "Proton wants to confirm you are human…", "Proton did not
// accept the verification." It gives such a demand the same exit status, 2, as a
// missing or expired session, so the words are the only thing that tells them
// apart. If the words change, a CAPTCHA demand is reported as auth_required,
// which is still the safe and actionable answer: the sign-in the message points
// to is where a person can act on it. What the sign-in will then show is not
// promised: the pinned build prints a verification page to solve when it can
// build one, and otherwise says that the verification cannot be done from a
// terminal and to sign in to the account in a web browser once
// (internal/cli/root.go, hvFinalError). A run that cannot wait while a person
// solves the page (v5.6.0: "...and this run cannot wait while you do.") also
// contains "confirm you are human" and is read the same way.
var humanVerificationWords = []string{"confirm you are human", "did not accept the verification"}

// authFailure is the failure of a Backend run that exited with status 2. What
// the Backend printed decides only which of two codes it is; none of its text
// reaches the message. The message names the Profile and the exact command to
// run in a terminal.
func (a *Adapter) authFailure(stderr []byte) *port.Failure {
	details := domain.AuthDetails{Profile: a.profile, Command: a.loginCommand}
	low := strings.ToLower(string(stderr))
	for _, w := range humanVerificationWords {
		if strings.Contains(low, w) {
			return &port.Failure{
				Code: string(domain.CodeHumanVerificationNeeded), Details: details,
				Message: fmt.Sprintf("Proton asked to confirm you are human before it would continue for Profile %q. "+
					"Run this in a terminal: %s. If it shows a verification page, solve the CAPTCHA there. "+
					"If it says the verification cannot be done from a terminal, sign in to your Proton account in a web browser once. "+
					"Then try again.", a.profile, a.loginCommand),
			}
		}
	}
	return &port.Failure{
		Code: string(domain.CodeAuthRequired), Details: details,
		Message: fmt.Sprintf("The Backend session of Profile %q is missing or has expired. "+
			"Run this in a terminal to sign in: %s", a.profile, a.loginCommand),
	}
}
