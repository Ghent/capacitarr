package routes

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"capacitarr/internal/services"
)

// RegisterDiagnosticsRoutes sets up the diagnostics report endpoint on the protected group.
func RegisterDiagnosticsRoutes(g *echo.Group, reg *services.Registry, build services.BuildInfo) {
	g.GET("/diagnostics", func(c echo.Context) error {
		return c.JSON(http.StatusOK, reg.Diagnostics.Generate(build))
	})
}
