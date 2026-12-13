// Command seed provisions a demo tenant with drivers, API keys and orders.
// It is for local development only; never run it against production.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/waypoint/fleet-dispatch/services/api/internal/app"
	"github.com/waypoint/fleet-dispatch/services/api/internal/config"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/dispatch"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		os.Exit(1)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	application, err := app.Build(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "startup failed:", err)
		os.Exit(1)
	}
	defer application.Close()

	tenant, adminKey, _, err := application.Tenants.CreateTenant(ctx, "demo-fleet", "Demo Fleet Co", "growth", 600)
	if err != nil {
		if errors.Is(err, core.ErrConflict) {
			fmt.Fprintln(os.Stderr, "demo tenant already exists; run `make clean && make up` to rebuild it from scratch")
			return
		}
		fmt.Fprintln(os.Stderr, "create tenant failed:", err)
		os.Exit(1)
	}

	drivers := []struct {
		Name, Phone, Vehicle string
		Lat, Lng             float64
	}{
		{"Ava Chen", "+14155550101", "sedan", 25.206400, 55.273331},
		{"Ben Ortiz", "+14155550102", "suv", 25.208900, 55.275071},
		{"Carla Nunez", "+14155550103", "sedan", 25.201900, 55.268743},
		{"Dev Patel", "+14155550104", "van", 25.210900, 55.279817},
		{"Elena Rossi", "+14155550105", "sedan", 25.198900, 55.265579},
		{"Femi Adeyemi", "+14155550106", "suv", 25.213900, 55.270325},
	}

	type driverOut struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"api_key"`
	}
	out := make([]driverOut, 0, len(drivers))
	for _, spec := range drivers {
		driver, err := application.Tenants.CreateDriver(ctx, tenant.ID, spec.Name, spec.Phone, spec.Vehicle)
		if err != nil {
			fmt.Fprintln(os.Stderr, "create driver failed:", err)
			os.Exit(1)
		}
		key, _, err := application.Tenants.CreateAPIKey(ctx, tenant.ID, spec.Name+" driver key", core.RoleDriver, driver.ID)
		if err != nil {
			fmt.Fprintln(os.Stderr, "create driver key failed:", err)
			os.Exit(1)
		}
		if _, err := application.Fleet.IngestLocation(ctx, tenant.ID, "", core.LocationPing{
			DriverID: driver.ID, Lat: spec.Lat, Lng: spec.Lng,
			Heading: 90, SpeedMPS: 8, Timestamp: time.Now().UTC(),
		}); err != nil {
			fmt.Fprintln(os.Stderr, "seed location failed:", err)
			os.Exit(1)
		}
		out = append(out, driverOut{ID: driver.ID, Name: spec.Name, Token: key})
	}

	dispatcherKey, _, err := application.Tenants.CreateAPIKey(ctx, tenant.ID, "dispatch desk", core.RoleDispatcher, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create dispatcher key failed:", err)
		os.Exit(1)
	}
	viewerKey, _, err := application.Tenants.CreateAPIKey(ctx, tenant.ID, "read-only board", core.RoleViewer, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create viewer key failed:", err)
		os.Exit(1)
	}

	orderIDs := []string{}
	orderSpecs := []struct {
		Name    string
		Pickup  core.Point
		Dropoff core.Point
	}{
		{"Ada Lovelace", core.Point{Lat: 25.205100, Lng: 55.271907}, core.Point{Lat: 25.231900, Lng: 55.271907}},
		{"Alan Turing", core.Point{Lat: 25.207900, Lng: 55.278235}, core.Point{Lat: 25.189900, Lng: 55.262415}},
	}
	for _, spec := range orderSpecs {
		order, _, err := application.Engine.CreateOrder(ctx, tenant.ID, dispatch.CreateOrderInput{
			CustomerName: spec.Name, Pickup: spec.Pickup, Dropoff: spec.Dropoff,
		}, core.Actor{Role: core.RoleDispatcher, ID: "seed"})
		if err != nil {
			fmt.Fprintln(os.Stderr, "create order failed:", err)
			os.Exit(1)
		}
		orderIDs = append(orderIDs, order.ID)
	}

	summary := map[string]any{
		"tenant_id":      tenant.ID,
		"tenant_slug":    tenant.Slug,
		"admin_api_key":  adminKey,
		"dispatcher_key": dispatcherKey,
		"viewer_key":     viewerKey,
		"drivers":        out,
		"order_ids":      orderIDs,
		"api_base":       "http://localhost:8080",
		"dashboard":      "http://localhost:3000",
		"next_steps":     "export WAYPOINT_API_KEY=<admin_api_key> and open the dashboard, or use curl examples in README.md",
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
