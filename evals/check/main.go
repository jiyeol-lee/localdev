package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"log"
	"os"
	"strings"
	"time"
)

func contains(ctx context.Context, endpoint, expected string) {
	text, err := lab.Records(ctx, endpoint)
	if err != nil {
		log.Fatal(err)
	}
	if !strings.Contains(text, expected) {
		log.Fatalf("%s is missing %q", endpoint, expected)
	}
}

func post(ctx context.Context, address string, input lab.Job) lab.Job {
	out, err := lab.Post(ctx, address, input)
	if err != nil {
		log.Fatal(err)
	}
	return out
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if len(os.Args) != 2 {
		log.Fatal("expected one check name")
	}
	switch role := os.Args[1]; role {
	case "web":
		contains(ctx, "http://127.0.0.1:18430/_localdev", os.Getenv("LOCALDEV_WORKSPACE_ID"))
		contains(ctx, "http://127.0.0.1:18430/", "Customer directory")
		contains(ctx, "http://127.0.0.1:18430/src/main.js", "customers")
	case "browser":
		contains(ctx, "http://127.0.0.1:18430/_localdev", os.Getenv("LOCALDEV_WORKSPACE_ID"))
		contains(ctx, "http://127.0.0.1:18430/api/customers", "Ada@example.org")
	default:
		checks := map[string]struct {
			path  string
			input lab.Job
			want  string
		}{
			"planning": {"18436/pre-processing-aggregation", lab.Job{Score: 16}, `"plan":"plan-16"`},
		}
		c, ok := checks[role]
		if !ok {
			log.Fatal("unknown check")
		}
		out := post(ctx, "http://127.0.0.1:"+c.path, c.input)
		b, err := json.Marshal(out)
		if err != nil {
			log.Fatal(err)
		}
		if !strings.Contains(string(b), c.want) {
			log.Fatalf("got %s, missing %s", b, c.want)
		}
	}
	fmt.Println(os.Args[1], "passed")
}
