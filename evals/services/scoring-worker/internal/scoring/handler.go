package scoring

import (
	"context"
	"errors"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
)

func Process(_ context.Context, job *lab.Job) error {
	if job.Amount <= 0 || job.Amount > 1000000 {
		return errors.New("expected a normalized amount")
	}
	job.Score = job.Amount * job.Amount
	return nil
}
