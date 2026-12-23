package main

import (
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"github.com/jiyeol-lee/localdev/evals/services/planning-service/internal/planning"
	"net/http"
)

func main() {
	mux := http.NewServeMux()
	planning.Register(mux)
	lab.Serve(mux)
}
