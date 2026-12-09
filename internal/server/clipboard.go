package server

import (
	"encoding/json"
	"net/http"
)

const maxClipboardWriteBytes = 128 * 1024

func (s *Server) handleAPIClipboardWrite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	s.mu.RLock()
	writer := s.clipboardWriter
	s.mu.RUnlock()
	if writer == nil {
		writeJSONError(w, http.StatusNotImplemented, "Native clipboard bridge is unavailable")
		return
	}

	bodyBytes, err := readBoundedBody(w, r, maxClipboardWriteBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body")
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	if req.Text == "" {
		writeJSONError(w, http.StatusBadRequest, "text must not be empty")
		return
	}
	if err := writer(req.Text); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to write clipboard")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
