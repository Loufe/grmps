package job

import (
	"errors"
	"time"

	"github.com/Loufe/grmps/internal/fault"
)

func ValidateMaxWait(limit time.Duration) error {
	if limit <= 0 {
		return fault.InvalidInput(errors.New("--max-wait must be positive"))
	}
	return nil
}

// ValidateLimits checks the --max-wait and --poll-interval pair shared by
// commands that observe native jobs.
func ValidateLimits(maxWait, pollInterval time.Duration) error {
	if err := ValidateMaxWait(maxWait); err != nil {
		return err
	}
	if pollInterval <= 0 {
		return fault.InvalidInput(errors.New("--poll-interval must be positive"))
	}
	return nil
}

func (options NativeOptions) Validate() error {
	return ValidateLimits(options.MaxWait, options.PollInterval)
}
