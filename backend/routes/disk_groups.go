package routes

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/db"
	"capacitarr/internal/services"
)

// RegisterDiskGroupRoutes registers disk group management endpoints on the protected group.
func RegisterDiskGroupRoutes(g *echo.Group, reg *services.Registry) {
	g.GET("/disk-groups", func(c echo.Context) error {
		groups, err := reg.DiskGroup.ListWithIntegrations()
		if err != nil {
			return apiError(c, http.StatusInternalServerError, "Failed to fetch disk groups")
		}
		return c.JSON(http.StatusOK, groups)
	})

	g.PUT("/disk-groups/:id", func(c echo.Context) error {
		id := c.Param("id")
		idNum, convErr := strconv.ParseUint(id, 10, 64)
		if convErr != nil {
			return apiError(c, http.StatusBadRequest, "Invalid ID")
		}

		group, err := reg.DiskGroup.GetByID(uint(idNum))
		if errors.Is(err, services.ErrNotFound) {
			return apiError(c, http.StatusNotFound, "Disk group not found")
		}
		if err != nil {
			slog.Error("Failed to load disk group", "component", "api", "groupID", id, "error", err)
			return apiError(c, http.StatusInternalServerError, "Failed to load disk group")
		}

		var req struct {
			ThresholdPct       float64  `json:"thresholdPct"`
			TargetPct          float64  `json:"targetPct"`
			TotalBytesOverride *int64   `json:"totalBytesOverride"`
			Mode               string   `json:"mode"`
			SunsetPct          *float64 `json:"sunsetPct"`
		}
		if err := c.Bind(&req); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}

		// Log parsed request for diagnostics (DEBUG level, no-op in production).
		slog.Debug("PUT /disk-groups parsed request",
			"component", "disk_groups_route",
			"groupID", id,
			"thresholdPct", req.ThresholdPct,
			"targetPct", req.TargetPct,
			"mode", req.Mode,
			"sunsetPct", req.SunsetPct,
			"totalBytesOverride", req.TotalBytesOverride,
			"existingMode", group.Mode,
		)

		// Validate thresholds
		if req.ThresholdPct < 1 || req.ThresholdPct > 99 || req.TargetPct < 1 || req.TargetPct > 99 {
			return apiError(c, http.StatusBadRequest, "Threshold and target must be between 1 and 99")
		}
		if req.ThresholdPct <= req.TargetPct {
			return apiError(c, http.StatusBadRequest, "Threshold must be greater than target")
		}

		// Validate override: negative values are not allowed
		if req.TotalBytesOverride != nil && *req.TotalBytesOverride < 0 {
			return apiError(c, http.StatusBadRequest, "Total bytes override must not be negative")
		}

		// Validate mode if provided (empty string preserves existing mode)
		if req.Mode != "" {
			if !db.ValidExecutionModes[req.Mode] {
				return apiError(c, http.StatusBadRequest, "Mode must be one of: "+db.FormatValidKeys(db.ValidExecutionModes))
			}
		}

		// Sunset threshold validation (sunsetPct < targetPct < thresholdPct, nil
		// rejection for sunset mode) is handled in the service layer by
		// ValidateSunsetConfig, called inside UpdateThresholds.

		updated, err := reg.DiskGroup.UpdateThresholds(group.ID, req.ThresholdPct, req.TargetPct, req.TotalBytesOverride, req.Mode, req.SunsetPct)
		if err != nil {
			slog.Warn("PUT /disk-groups update failed",
				"component", "disk_groups_route",
				"groupID", id,
				"error", err.Error(),
			)
			if errors.Is(err, services.ErrInvalidSunsetConfig) {
				return apiError(c, http.StatusBadRequest, err.Error())
			}
			return apiError(c, http.StatusInternalServerError, "Failed to update disk group")
		}

		return c.JSON(http.StatusOK, updated)
	})

	g.POST("/disk-groups/:id/resume", func(c echo.Context) error {
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid ID")
		}
		err = reg.DiskGroup.ResumeCleanup(uint(id))
		if errors.Is(err, services.ErrNotFound) {
			return apiError(c, http.StatusNotFound, "Disk group not found")
		}
		if err != nil {
			slog.Error("Failed to resume cleanup", "component", "api", "groupID", id, "error", err)
			return apiError(c, http.StatusInternalServerError, "Failed to resume cleanup")
		}
		return c.NoContent(http.StatusNoContent)
	})

	g.GET("/disk-groups/:id/disks", func(c echo.Context) error {
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid ID")
		}
		users, err := reg.DiskGroup.ListDiskUsers(uint(id))
		if err != nil {
			return diskChoiceError(c, err)
		}
		return c.JSON(http.StatusOK, users)
	})

	g.PUT("/disk-groups/:id/disks", func(c echo.Context) error {
		id, err := strconv.ParseUint(c.Param("id"), 10, 64)
		if err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid ID")
		}
		var req []struct {
			IntegrationID uint `json:"integrationId"`
			DiskNumber    int  `json:"diskNumber"`
		}
		if err := c.Bind(&req); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}
		disks := make(map[uint]int, len(req))
		for _, r := range req {
			if _, twice := disks[r.IntegrationID]; twice {
				return apiError(c, http.StatusBadRequest, "An app can only use one disk at a path")
			}
			disks[r.IntegrationID] = r.DiskNumber
		}
		if err := reg.DiskGroup.ChooseDisks(uint(id), disks); err != nil {
			return diskChoiceError(c, err)
		}
		// The given group may be gone, so return them all.
		groups, err := reg.DiskGroup.ListWithIntegrations()
		if err != nil {
			return apiError(c, http.StatusInternalServerError, "Failed to fetch disk groups")
		}
		return c.JSON(http.StatusOK, groups)
	})
}

func diskChoiceError(c echo.Context, err error) error {
	switch {
	case errors.Is(err, services.ErrNotFound):
		return apiError(c, http.StatusNotFound, "Disk group not found")
	case errors.Is(err, services.ErrInvalidDiskChoice):
		return apiError(c, http.StatusBadRequest, err.Error())
	default:
		slog.Error("Failed to handle disk choices", "component", "api", "error", err)
		return apiError(c, http.StatusInternalServerError, "Failed to handle disk choices")
	}
}
