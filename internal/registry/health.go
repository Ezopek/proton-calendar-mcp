package registry

import "github.com/Ezopek/proton-calendar-manager/internal/app"

// ContractVersion is the version of the Tool contract, independent of
// the Pinned version and of the Server version. It stays below 1.0 until the
// Backend release that carries structured errors exists; health reports it.
const ContractVersion = "0.1.0"

// Phase is the active Release phase, a build-time constant. Only Tools of
// released phases are registered.
const Phase = "R1"

// HealthTool is the served name of the health check.
const HealthTool = "health"

// Health is the declaration of the health check. It is the one
// Tool that the version gate does not close.
var Health = Descriptor{
	Name: HealthTool,
	Description: "Report the Server's status: Server and Tool contract versions, the pinned and the detected Backend version " +
		"and whether the checksum matches, any gate override with its expiry, the Profile and whether its Backend session " +
		"is usable (one authenticated read), the audit state, the effective policies, the Write allowlist, whether Global " +
		"mutations are enabled and the active Release phase. An expired session is reported here, not as an error.",
	Input:  app.HealthInput{},
	Output: app.HealthReport{},
}
