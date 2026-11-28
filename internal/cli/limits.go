package cli

import (
	"errors"
	"math"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/spf13/cobra"
)

const planLimitHelp = "--max-record-changes and --max-image-uploads cover the whole plan, including completed work (see grmps help writes)."

// checkPlanLimits marks a command that checks a whole plan against the write
// limits, so its help lists them even when it writes nothing.
func checkPlanLimits(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations["limits"] = "true"
	cmd.Long += "\n\n" + planLimitHelp
}

// limitFlags registers the write limits every command accepts.
func (a *app) limitFlags(root *cobra.Command) {
	flags := root.PersistentFlags()
	intRangeFlag(flags, &a.limits.MaxRecordChanges, "max-record-changes", 0, 0, math.MaxInt, "must be nonnegative (0 means no limit)", "Refuse a write that may change more records than this (or GRAMPS_MAX_RECORD_CHANGES; 0 means no limit)")
	intRangeFlag(flags, &a.limits.MaxImageUploads, "max-image-uploads", 0, 0, math.MaxInt, "must be nonnegative (0 means no limit)", "Refuse a saved plan that uploads more images than this (or GRAMPS_MAX_IMAGE_UPLOADS; 0 means no limit)")
	// A remote caller keeps the limits of the environment that started it.
	localFlag(flags, "max-record-changes", false)
	localFlag(flags, "max-image-uploads", false)
}

// resolveLimits reads each limit not given as a flag from its environment
// variable; the write runtime bounds the command's writes by them.
func (a *app) resolveLimits(cmd *cobra.Command) error {
	for _, limit := range []struct {
		flag, env string
		value     *int
	}{{"max-record-changes", "GRAMPS_MAX_RECORD_CHANGES", &a.limits.MaxRecordChanges}, {"max-image-uploads", "GRAMPS_MAX_IMAGE_UPLOADS", &a.limits.MaxImageUploads}} {
		text := a.getenv(limit.env)
		if cmd.Flags().Changed(limit.flag) || text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			return fault.InvalidInput(errors.New(limit.env + " must be a nonnegative integer (0 means no limit)"))
		}
		*limit.value = n
	}
	return nil
}
