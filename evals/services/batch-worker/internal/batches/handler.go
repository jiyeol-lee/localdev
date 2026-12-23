package batches

import (
	"context"
	"errors"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"

	"os/exec"
	"strconv"
	"strings"
)

func Process(ctx context.Context, job *lab.Job) error {
	amount, err := strconv.Atoi(strings.TrimSpace(job.Budget))
	if err != nil || amount <= 0 || amount > 1000000 {
		return errors.New("expected a positive budget up to 1000000")
	}
	if err := exec.CommandContext(ctx, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-c", "INSERT INTO batches DEFAULT VALUES").Run(); err != nil {
		return err
	}
	job.Amount = amount
	return nil
}
