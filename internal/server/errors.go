package server

import (
	"encoding/json"
	"net/http"

	"dor/pkg/contracts"
)

func writeError(w http.ResponseWriter, status int, code, requestID string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", requestID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contracts.ErrorResponse{Code: code, RequestID: requestID})
}
