package main

import (
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"github.com/jiyeol-lee/localdev/evals/services/batch-worker/internal/batches"
)

func main() { lab.Consume("dataproc", "dataproc-results", batches.Process) }
