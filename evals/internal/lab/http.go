package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

type Job struct {
	ID      string `json:"id,omitempty"`
	Budget  string `json:"budget"`
	Amount  int    `json:"amount,omitempty"`
	Score   int    `json:"score,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Summary string `json:"summary,omitempty"`
	Event   string `json:"event,omitempty"`
	Client  int    `json:"client,omitempty"`
	User    int    `json:"user_id,omitempty"`
	Scope   string `json:"scope,omitempty"`
}

var client = http.Client{
	Timeout:       8 * time.Second,
	Transport:     &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func Post(ctx context.Context, address string, job Job) (Job, error) {
	return Request(ctx, http.MethodPost, address, job)
}
func Request(ctx context.Context, method, address string, job Job) (Job, error) {
	data, err := json.Marshal(job)
	if err != nil {
		return Job{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(data))
	if err != nil {
		return Job{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return Job{}, err
	}
	defer closeResponse(resp.Body)
	if resp.StatusCode != http.StatusOK {
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		if readErr != nil {
			return Job{}, fmt.Errorf("%s returned %d: %w", address, resp.StatusCode, readErr)
		}
		return Job{}, fmt.Errorf("%s returned %d: %s", address, resp.StatusCode, b)
	}
	var out Job
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

func Records(ctx context.Context, address string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	r, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer closeResponse(r.Body)
	if r.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s returned %d", address, r.StatusCode)
	}
	b, err := io.ReadAll(r.Body)
	return string(b), err
}

func closeResponse(body io.ReadCloser) {
	if err := body.Close(); err != nil {
		log.Printf("close response body: %v", err)
	}
}

func writeResponse(w http.ResponseWriter, data []byte) {
	if _, err := w.Write(data); err != nil {
		log.Printf("write response: %v", err)
	}
}

func Save(value string) error {
	f, err := os.OpenFile("/data/records", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, value)
	return errors.Join(err, f.Close())
}

func Handle(mux *http.ServeMux, route string, process func(context.Context, *Job) error) {
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		var job Job
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&job) != nil {
			http.Error(w, "invalid job", http.StatusBadRequest)
			return
		}
		if err := process(r.Context(), &job); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		data, err := json.Marshal(job)
		if err != nil || Save(string(data)) != nil {
			http.Error(w, "could not store result", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		writeResponse(w, data)
	})
}

func Serve(mux *http.ServeMux) {
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeResponse(w, []byte("ready")) })
	mux.HandleFunc("GET /records", func(w http.ResponseWriter, r *http.Request) {
		data, err := os.ReadFile("/data/records")
		if err != nil && !os.IsNotExist(err) {
			http.Error(w, "records unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		writeResponse(w, data)
	})
	server := http.Server{Addr: ":" + os.Getenv("PORT"), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner := r.Header.Get("X-Localdev-Workspace"); owner != "" && owner != os.Getenv("LOCALDEV_WORKSPACE_ID") {
			http.Error(w, "API belongs to another workspace", http.StatusConflict)
			return
		}
		mux.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
