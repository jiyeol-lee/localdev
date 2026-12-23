package main

import (
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"github.com/jiyeol-lee/localdev/evals/services/scoring-worker/internal/scoring"
)

func main() { lab.Consume("algo", "planning-results", scoring.Process) }
