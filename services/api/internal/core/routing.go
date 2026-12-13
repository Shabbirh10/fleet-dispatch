package core

import (
	"math"
	"time"
)

const (
	EarthRadiusMeters = 6371000.0
	// RoadFactor converts great-circle distance to an approximate road distance.
	// It is deliberately deterministic: no external routing provider is required
	// for matching, ETA or fare estimates.
	RoadFactor    = 1.35
	minRoadMeters = 50.0
	// PickupOverheadSeconds covers parking/walking time at pickup.
	PickupOverheadSeconds = 30
	minDriverSpeedMPS     = 4.0
	maxDriverSpeedMPS     = 22.0
	defaultDriverSpeedMPS = 9.0
)

// HaversineMeters returns the great-circle distance between two WGS84 points.
func HaversineMeters(a, b Point) float64 {
	lat1 := a.Lat * math.Pi / 180
	lat2 := b.Lat * math.Pi / 180
	dLat := (b.Lat - a.Lat) * math.Pi / 180
	dLng := (b.Lng - a.Lng) * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * EarthRadiusMeters * math.Asin(math.Min(1, math.Sqrt(h)))
}

// RoadDistanceMeters returns the deterministic road-distance estimate.
func RoadDistanceMeters(a, b Point) float64 {
	return math.Max(HaversineMeters(a, b)*RoadFactor, minRoadMeters)
}

// clampSpeedMPS sanitizes a reported speed.
func clampSpeedMPS(speed float64) float64 {
	if math.IsNaN(speed) || speed <= 0 {
		return defaultDriverSpeedMPS
	}
	return math.Min(math.Max(speed, minDriverSpeedMPS), maxDriverSpeedMPS)
}

// EstimateETA computes pickup ETA from driver to pickup under deterministic
// assumptions. speedMPS <= 0 falls back to the default urban speed.
func EstimateETA(driverToPickupMeters, driverSpeedMPS float64) int {
	seconds := driverToPickupMeters*RoadFactor/clampSpeedMPS(driverSpeedMPS) + PickupOverheadSeconds
	return int(math.Ceil(seconds))
}

// SurgeFactor derives a demand/supply multiplier, clamped to [1, 3].
// demand is the number of active orders near the pickup (including the new one),
// supply the number of fresh available drivers nearby. Deterministic rounding to
// two decimals keeps API responses and tests stable.
func SurgeFactor(demand, supply int) float64 {
	if demand <= 0 {
		demand = 1
	}
	if supply < 1 {
		supply = 1
	}
	if demand <= supply {
		return 1.00
	}
	raw := 1.0 + 0.25*(float64(demand)/float64(supply)-1.0)
	if raw < 1.0 {
		raw = 1.0
	}
	if raw > 3.0 {
		raw = 3.0
	}
	return math.Round(raw*100) / 100
}

// FareEstimateCents prices a trip using configured rates.
func FareEstimateCents(tripMeters float64, etaSeconds int, surge float64, baseCents, perKMCents, perMinCents int64) int64 {
	if surge < 1 {
		surge = 1
	}
	km := tripMeters / 1000.0
	minutes := float64(etaSeconds) / 60.0
	total := float64(baseCents) + km*float64(perKMCents) + minutes*float64(perMinCents)
	total *= surge
	if total < float64(baseCents) {
		total = float64(baseCents)
	}
	return int64(math.Round(total))
}

// BuildQuote assembles the deterministic dispatch quote.
func BuildQuote(driverID string, driverPoint Point, driverSpeed float64, order Order, demand, supply int, baseCents, perKMCents, perMinCents int64) DispatchQuote {
	driverDistance := RoadDistanceMeters(driverPoint, order.Pickup)
	tripDistance := RoadDistanceMeters(order.Pickup, order.Dropoff)
	surge := SurgeFactor(demand, supply)
	eta := EstimateETA(driverDistance, driverSpeed)
	fare := FareEstimateCents(tripDistance, eta, surge, baseCents, perKMCents, perMinCents)
	return DispatchQuote{
		DriverID:             driverID,
		DriverDistanceMeters: math.Round(driverDistance),
		TripDistanceMeters:   int(math.Round(tripDistance)),
		ETASeconds:           eta,
		SurgeMultiplier:      surge,
		FareCents:            fare,
	}
}

// PingFresh reports whether a location timestamp is within the staleness window.
func PingFresh(pingAt, now time.Time, staleAfter time.Duration) bool {
	if pingAt.IsZero() {
		return false
	}
	return now.Sub(pingAt) <= staleAfter
}
