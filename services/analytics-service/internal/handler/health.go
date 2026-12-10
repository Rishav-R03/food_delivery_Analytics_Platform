package handler

import "net/http"

// Health is a liveness check: it answers 200 as long as the process can serve
// HTTP. It deliberately does not query the database, so a database outage does
// not make an orchestrator restart a service that is otherwise fine.
func Health(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("healthy"))
}
