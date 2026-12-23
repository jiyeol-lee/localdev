package main

import (
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"github.com/jiyeol-lee/localdev/evals/services/summary-service/internal/summary"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		lab.Consume("ai", "events", summary.Process)
		return
	}
	mux := http.NewServeMux()
	summary.Register(mux)
	lab.Serve(mux)
}
