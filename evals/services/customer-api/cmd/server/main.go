package main

import (
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"github.com/jiyeol-lee/localdev/evals/services/customer-api/internal/directory"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "postprocess":
			lab.Consume("dataproc-results", "algo", directory.Forward)
		case "planning":
			lab.Consume("planning-results", "", directory.Plan)
		}
		return
	}
	mux := http.NewServeMux()
	directory.Register(mux)
	lab.Serve(mux)
}
