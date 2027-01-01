package services

import (
	"fmt"
	"strings"

	"capacitarr/internal/db"
)

// PauseReason says why the cleanup of a disk group is paused, for the summary of a run.
// It is empty if there is no reason. The alerts at the start of a pause say more.
func PauseReason(group db.DiskGroup) string {
	var reasons []string
	if group.AwaitingDiskChoice {
		reasons = append(reasons, "it is unclear which disk each app uses")
	}
	if n := len(group.StuckDeletions); n > 0 {
		names := fmt.Sprintf("%q", group.StuckDeletions[0].MediaName)
		if n > 1 {
			names += fmt.Sprintf(" and %d more", n-1)
		}
		reasons = append(reasons, "it is unclear whether the files of "+names+" were deleted")
	}
	if len(group.RecycleBins) > 0 {
		reasons = append(reasons, recycleBinOnEvent(group, group.RecycleBins).Reason())
	}
	if len(group.MissingData) > 0 {
		reasons = append(reasons, dataMissingEvent(group.MissingData).Reason())
	}
	return strings.Join(reasons, ", and ")
}
