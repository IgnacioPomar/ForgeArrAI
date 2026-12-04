package contracts

// Headers that every runner request carries (see pkg/client). The runner sends
// its version and whether it updates itself, so the server can decide if it
// may give it work; they are headers, not body fields, because decoding of
// request bodies rejects unknown fields.
const (
	// HeaderRunnerVersion carries the version the runner binary was built with.
	HeaderRunnerVersion = "X-Forge-Runner-Version"
	// HeaderRunnerUpdate is RunnerUpdateAuto when the runner updates itself
	// from the server, RunnerUpdateOff otherwise.
	HeaderRunnerUpdate = "X-Forge-Runner-Update"
)

const (
	RunnerUpdateAuto = "auto"
	RunnerUpdateOff  = "off"
)

// Error codes of the 409 answered by next-action when the server does not give
// work to the runner because of its version.
const (
	// CodeRunnerVersionIncompatible means the runner has no version or another
	// major than the server.
	CodeRunnerVersionIncompatible = "runner_version_incompatible"
	// CodeRunnerUpdateRequired means a runner that updates itself must update to
	// the server version first.
	CodeRunnerUpdateRequired = "runner_update_required"
)
