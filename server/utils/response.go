package utils

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Envelope is the JSON shape returned by every /api/evcc/* endpoint.
type Envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data"`
	Error string `json:"error"`
}

// WriteOK writes a 200 success envelope.
func WriteOK(w http.ResponseWriter, data any) {
	write(w, http.StatusOK, Envelope{OK: true, Data: data})
}

// WriteErr writes an error envelope with the given HTTP status.
func WriteErr(w http.ResponseWriter, status int, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	write(w, status, Envelope{OK: false, Data: nil, Error: msg})
}

func write(w http.ResponseWriter, status int, env Envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(env); err != nil {
		slog.Error("encoding response", "err", err)
	}
}
