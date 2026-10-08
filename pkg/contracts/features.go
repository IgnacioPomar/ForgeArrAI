package contracts

// DecisionRequest approves or rejects one exact artifact version. It is sent
// with Idempotency-Key and If-Match carrying the expected feature version.
type DecisionRequest struct {
	ArtifactKind string `json:"artifact_kind"`
	Version      int    `json:"version"`
	Verdict      string `json:"verdict"` // approve | reject
	Comment      string `json:"comment,omitempty"`
}

type DecisionResponse struct {
	FeatureID      string `json:"feature_id"`
	FeatureVersion int    `json:"feature_version"`
}
