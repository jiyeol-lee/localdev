package main

import (
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"github.com/jiyeol-lee/localdev/evals/services/event-worker/internal/events"
)

func main() { lab.Consume("events", "", events.Process) }
