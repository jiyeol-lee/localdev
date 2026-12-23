package directory

import (
	"log"
	"net/http"
	"os/exec"
)

func customers(mux *http.ServeMux) {
	mux.HandleFunc("GET /customers", func(w http.ResponseWriter, r *http.Request) {
		query := `SELECT json_agg(customers ORDER BY id)
 FROM customers`
		body, err := exec.CommandContext(r.Context(), "psql", "-XAt", "-c", query).Output()
		if err != nil {
			http.Error(w, "directory unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err = w.Write(body); err != nil {
			log.Print(err)
		}
	})
}
