package handlers

import (
	"encoding/json"
	"net/http"
)

// APIResponse is the envelope used by every endpoint, the same shape the other
// personal services return.
type APIResponse struct {
	Status  int         `json:"status"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

func JSONResponse(w http.ResponseWriter, status int, message string, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(APIResponse{
		Status:  status,
		Message: message,
		Data:    data,
	})
}

func JSONError(w http.ResponseWriter, status int, message string) {
	JSONResponse(w, status, message, nil)
}
