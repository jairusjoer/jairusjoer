// Package api serves the server's state to clients over HTTP.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jairusjoer/jairusjoer/apps/jjjunior/protocol"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/config"
	"github.com/jairusjoer/jairusjoer/apps/jjjunior/server/loop"
)

// Handler serves the API. Access control is the socket's file permissions.
func Handler(store *config.Store, l *loop.Loop, hub *Hub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) { reply(w, l.Status()) })
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) { reply(w, store.Get()) })
	mux.HandleFunc("GET /issues", func(w http.ResponseWriter, _ *http.Request) { reply(w, l.Issues()) })
	mux.HandleFunc("PUT /config", func(w http.ResponseWriter, r *http.Request) {
		// Keys that are left out keep their value.
		c := store.Get()
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := store.Save(c); err != nil {
			status := http.StatusInternalServerError
			if invalid := (*config.Invalid)(nil); errors.As(err, &invalid) {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}
		l.Wake()
		reply(w, store.Get())
	})
	mux.HandleFunc("POST /issues/{id}/abort", func(w http.ResponseWriter, r *http.Request) {
		if !l.Abort(r.PathValue("id")) {
			http.Error(w, "no run for this issue", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// Checks for issues now instead of at the next interval.
	mux.HandleFunc("POST /refresh", func(w http.ResponseWriter, _ *http.Request) {
		l.Wake()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) { stream(w, r, hub) })
	return mux
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body) // the client has gone if this fails
}

// stream sends the history and then every event as server-sent events.
func stream(w http.ResponseWriter, r *http.Request, hub *Hub) {
	backlog, events, stop := hub.Subscribe()
	defer stop()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	flusher := http.NewResponseController(w)
	send := func(e protocol.Event) bool {
		data, err := json.Marshal(e)
		if err == nil {
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data)
		}
		return err == nil
	}
	for _, e := range backlog {
		if !send(e) {
			return
		}
	}
	for flusher.Flush() == nil {
		select {
		case e, ok := <-events:
			if !ok || !send(e) {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}
