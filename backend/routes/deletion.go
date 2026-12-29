package routes

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/integrations"
	"capacitarr/internal/services"
)

// RegisterDeletionQueueRoutes registers deletion queue management endpoints.
func RegisterDeletionQueueRoutes(g *echo.Group, reg *services.Registry) {
	g.GET("/deletion-queue", handleListDeletionQueue(reg))
	g.DELETE("/deletion-queue", handleCancelDeletion(reg))
	g.POST("/deletion-queue/snooze", handleSnoozeDeletion(reg))
	g.POST("/deletion-queue/clear", handleClearDeletionQueue(reg))
	g.GET("/deletion-queue/grace-period", handleGracePeriodState(reg))
	g.POST("/delete", handleManualDelete(reg))
}

func handleListDeletionQueue(reg *services.Registry) echo.HandlerFunc {
	return func(c echo.Context) error {
		items := reg.Deletion.ListQueuedItems()
		return c.JSON(http.StatusOK, items)
	}
}

// queuedItemRef identifies a queued item in cancel and snooze requests.
type queuedItemRef struct {
	DiskGroupID   *uint  `query:"diskGroupId" json:"diskGroupId"`
	IntegrationID uint   `query:"integrationId" json:"integrationId"`
	ExternalID    string `query:"externalId" json:"externalId"`

	// Deprecated: titles are not unique. Remove in the next major version.
	MediaName string `query:"mediaName" json:"mediaName"`
	MediaType string `query:"mediaType" json:"mediaType"`
}

// resolveQueuedItem fills in the identity of a request that only has the
// deprecated name and type. If it returns false, it has sent the response.
func resolveQueuedItem(c echo.Context, reg *services.Registry, ref *queuedItemRef) (bool, error) {
	if ref.IntegrationID != 0 && ref.ExternalID != "" {
		return true, nil
	}
	if ref.MediaName == "" || ref.MediaType == "" {
		return false, apiError(c, http.StatusBadRequest, "integrationId and externalId are required")
	}
	c.Response().Header().Set("Deprecation", "true")
	item, err := reg.Deletion.FindQueuedByTitle(ref.MediaName, ref.MediaType)
	if errors.Is(err, services.ErrDeletionAmbiguous) {
		return false, apiError(c, http.StatusConflict, "Several queued items have this name and type. Send integrationId, externalId, and diskGroupId instead.")
	}
	if err != nil {
		return false, apiError(c, http.StatusNotFound, "Item not found in deletion queue")
	}
	ref.DiskGroupID, ref.IntegrationID, ref.ExternalID = item.DiskGroupID, item.IntegrationID, item.ExternalID
	return true, nil
}

func handleCancelDeletion(reg *services.Registry) echo.HandlerFunc {
	return func(c echo.Context) error {
		var ref queuedItemRef
		if err := (&echo.DefaultBinder{}).BindQueryParams(c, &ref); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid query parameters")
		}
		if ok, err := resolveQueuedItem(c, reg, &ref); !ok {
			return err
		}

		cancelled := reg.Deletion.CancelDeletion(ref.DiskGroupID, ref.IntegrationID, ref.ExternalID)
		if !cancelled {
			return apiError(c, http.StatusNotFound, "item not found in deletion queue")
		}

		return c.JSON(http.StatusOK, map[string]string{"status": "cancelled"})
	}
}

func handleSnoozeDeletion(reg *services.Registry) echo.HandlerFunc {
	return func(c echo.Context) error {
		var ref queuedItemRef
		if err := c.Bind(&ref); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}
		if ok, err := resolveQueuedItem(c, reg, &ref); !ok {
			return err
		}

		snoozedUntil, err := reg.Deletion.SnoozeDeletionItem(ref.DiskGroupID, ref.IntegrationID, ref.ExternalID)
		if errors.Is(err, services.ErrDeletionNotQueued) {
			return apiError(c, http.StatusNotFound, "Item not found in deletion queue")
		}
		if err != nil {
			slog.Error("Failed to snooze item", "component", "api", "error", err)
			return apiError(c, http.StatusInternalServerError, "Failed to snooze item")
		}

		return c.JSON(http.StatusOK, map[string]any{
			"snoozed":      true,
			"snoozedUntil": snoozedUntil,
		})
	}
}

func handleClearDeletionQueue(reg *services.Registry) echo.HandlerFunc {
	return func(c echo.Context) error {
		count := reg.Deletion.ClearQueue()
		return c.JSON(http.StatusOK, map[string]any{"status": "cleared", "cancelled": count})
	}
}

func handleGracePeriodState(reg *services.Registry) echo.HandlerFunc {
	return func(c echo.Context) error {
		active, remaining, queueSize := reg.Deletion.GracePeriodState()
		return c.JSON(http.StatusOK, map[string]any{
			"active":           active,
			"remainingSeconds": remaining,
			"queueSize":        queueSize,
		})
	}
}

// handleManualDelete processes user-initiated deletions. Behaviour depends on
// the current execution mode:
//   - auto/dry-run: items are queued to the DeletionService immediately
//   - approval: items are upserted as pending approval queue entries
func handleManualDelete(reg *services.Registry) echo.HandlerFunc {
	return func(c echo.Context) error {
		var items []struct {
			MediaName     string  `json:"mediaName"`
			MediaType     string  `json:"mediaType"`
			IntegrationID uint    `json:"integrationId"`
			ExternalID    string  `json:"externalId"`
			SizeBytes     int64   `json:"sizeBytes"`
			ScoreDetails  string  `json:"scoreDetails"`
			PosterURL     string  `json:"posterUrl"`
			Score         float64 `json:"score"`
		}
		if err := c.Bind(&items); err != nil {
			return apiError(c, http.StatusBadRequest, "Invalid request body")
		}
		if len(items) == 0 {
			return apiError(c, http.StatusBadRequest, "No items provided")
		}

		// Convert request items to ManualDeleteRequest
		deleteItems := make([]services.ManualDeleteRequest, 0, len(items))
		for _, item := range items {
			if item.MediaName == "" || !integrations.MediaType(item.MediaType).Valid() {
				return apiError(c, http.StatusBadRequest, "Each item needs a mediaName and a valid mediaType")
			}
			deleteItems = append(deleteItems, services.ManualDeleteRequest{
				MediaName:     item.MediaName,
				MediaType:     item.MediaType,
				IntegrationID: item.IntegrationID,
				ExternalID:    item.ExternalID,
				SizeBytes:     item.SizeBytes,
				ScoreDetails:  item.ScoreDetails,
				PosterURL:     item.PosterURL,
				Score:         item.Score,
			})
		}

		// Delegate to DeletionService via ApprovalService — QueueManual
		// handles mode resolution, approval routing, and dry-run determination.
		result, err := reg.Approval.ManualDelete(deleteItems, services.ManualDeleteDeps{
			Deletion: reg.Deletion,
		})
		if err != nil {
			slog.Error("Manual delete failed", "error", err)
			return apiError(c, http.StatusInternalServerError, "Failed to process delete request")
		}

		return c.JSON(http.StatusOK, result)
	}
}
