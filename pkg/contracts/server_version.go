package contracts

// HeaderChecksumSHA256 carries the SHA-256, in lowercase hex, of the body of a
// runner binary download.
const HeaderChecksumSHA256 = "X-Checksum-Sha256"

// ServerVersionResponse is the answer of GET /runner/v1/version.
type ServerVersionResponse struct {
	// Version is the version the server binary was built with.
	Version string `json:"version"`
	// Major is the major of Version; null when it has none ("dev").
	Major *int `json:"major"`
	// Runners are the runner binaries the server offers; empty, never null,
	// when it has none.
	Runners []RunnerBinary `json:"runners"`
}

// RunnerBinary describes a runner binary the server serves.
type RunnerBinary struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Path is where to download it from, relative to the server URL.
	Path string `json:"path"`
}
