package routes

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/services"
)

// parseDuration parses shorthand duration strings like "1h", "24h", "7d", "30d".
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}

	suffix := s[len(s)-1:]
	numStr := s[:len(s)-1]

	n, err := strconv.Atoi(numStr)
	if err != nil {
		return 0, fmt.Errorf("invalid duration number: %s", numStr)
	}

	switch suffix {
	case "h":
		return time.Duration(n) * time.Hour, nil
	case "d":
		return time.Duration(n) * 24 * time.Hour, nil
	case "m":
		return time.Duration(n) * time.Minute, nil
	default:
		return 0, fmt.Errorf("unsupported duration suffix: %s", suffix)
	}
}

// RegisterEngineRoutes registers engine history and control endpoints on the protected group.
func RegisterEngineRoutes(g *echo.Group, reg *services.Registry) {
	g.GET("/engine/history", func(c echo.Context) error {
		rangeParam := c.QueryParam("range")
		if rangeParam == "" {
			rangeParam = "7d"
		}

		var dur time.Duration
		if rangeParam == "all" {
			// "All Time" — a 10-year window, so only the limit of GetHistory applies
			dur = 10 * 365 * 24 * time.Hour
		} else {
			var err error
			dur, err = parseDuration(rangeParam)
			if err != nil {
				return apiError(c, http.StatusBadRequest, "invalid range parameter")
			}
		}

		points, err := reg.Engine.GetHistory(dur)
		if err != nil {
			return apiError(c, http.StatusInternalServerError, "failed to query engine history")
		}

		return c.JSON(http.StatusOK, points)
	})

	// Engine Run Now - trigger an immediate evaluation cycle
	// Rate-limited: 5 attempts per IP per 5-minute window to prevent engine spamming
	engineRunRL := newIPRateLimiter(5, 5*time.Minute)
	g.POST("/engine/run", func(c echo.Context) error {
		status := reg.Engine.TriggerRun()
		return c.JSON(http.StatusOK, map[string]string{"status": status})
	}, IPRateLimit(engineRunRL))
}
