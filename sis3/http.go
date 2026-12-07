package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

type taskResponse struct {
	ID     int     `json:"id,omitempty"`
	Status string  `json:"status,omitempty"`
	Result *Report `json:"result,omitempty"`
	Error  string  `json:"error,omitempty"`
}

func taskHandler(pool *WorkerPool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks", func(w http.ResponseWriter, r *http.Request) {
		matches, err := DecodeSession(r.Body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, taskResponse{Error: err.Error()})
			return
		}
		id, err := pool.submitSession(r.Context(), matches)
		if err != nil {
			status := http.StatusRequestTimeout
			if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrPoolStopped) {
				status = http.StatusServiceUnavailable
			}
			writeJSON(w, status, taskResponse{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusAccepted, taskResponse{ID: id, Status: StatusQueued})
	})

	mux.HandleFunc("GET /tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || id < 1 {
			writeJSON(w, http.StatusBadRequest, taskResponse{Error: "task ID must be a positive integer"})
			return
		}
		task, err := pool.store.Get(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, taskResponse{Error: err.Error()})
			return
		}
		response := taskResponse{ID: task.ID, Status: task.Status, Error: task.Error}
		if task.Status == StatusCompleted {
			response.Result = &task.Result
		}
		writeJSON(w, http.StatusOK, response)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, response taskResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// If the client disconnected, there is no connection left to report a write error.
	_ = json.NewEncoder(w).Encode(response)
}
