package core

import (
	"math"
	"testing"
	"time"
)

func TestHaversineKnownDistance(t *testing.T) {
	sf := Point{Lat: 37.7749, Lng: -122.4194}
	oakland := Point{Lat: 37.8044, Lng: -122.2712}
	got := HaversineMeters(sf, oakland)
	want := 13300.0
	if math.Abs(got-want) > want*0.05 {
		t.Fatalf("distance = %.0f, want ~%.0f", got, want)
	}
	if RoadDistanceMeters(sf, sf) != 50 {
		t.Fatal("minimum road distance should be 50m")
	}
}

func TestEstimateETA(t *testing.T) {
	// 1000m at 10 m/s => 135s road + 30s overhead = 165s.
	if got := EstimateETA(1000, 10); got != 165 {
		t.Fatalf("ETA = %d, want 165", got)
	}
	// Invalid speed falls back to 9 m/s: 1000*1.35/9 = 150 + 30 = 180.
	if got := EstimateETA(1000, 0); got != 180 {
		t.Fatalf("ETA fallback = %d, want 180", got)
	}
	// Reported speed is clamped to sane urban bounds.
	if EstimateETA(1000, 500) != EstimateETA(1000, maxDriverSpeedMPS) {
		t.Fatal("speed should clamp to max")
	}
}

func TestSurgeFactor(t *testing.T) {
	tests := []struct {
		demand, supply int
		want           float64
	}{
		{1, 1, 1.00},
		{3, 6, 1.00},
		{10, 5, 1.25},
		{10, 10, 1.00},
		{100, 1, 3.00},
		{5, 0, 2.00}, // supply floored to 1
		{0, 0, 1.00},
	}
	for _, tc := range tests {
		if got := SurgeFactor(tc.demand, tc.supply); got != tc.want {
			t.Errorf("SurgeFactor(%d,%d) = %.2f, want %.2f", tc.demand, tc.supply, got, tc.want)
		}
	}
}

func TestFareDeterminism(t *testing.T) {
	a := FareEstimateCents(5000, 600, 1.25, 250, 120, 25)
	b := FareEstimateCents(5000, 600, 1.25, 250, 120, 25)
	if a != b {
		t.Fatal("fare must be deterministic")
	}
	// (250 + 5*120 + 10*25) * 1.25 = 1375
	if a != 1375 {
		t.Fatalf("fare = %d, want 1375", a)
	}
}

func TestBuildQuote(t *testing.T) {
	order := Order{
		Pickup:  Point{Lat: 37.7749, Lng: -122.4194},
		Dropoff: Point{Lat: 37.8044, Lng: -122.2712},
	}
	driver := Point{Lat: 37.7750, Lng: -122.4195}
	q := BuildQuote("d1", driver, 10, order, 6, 3, 250, 120, 25)
	if q.DriverID != "d1" || q.ETASeconds <= 0 || q.TripDistanceMeters <= 0 {
		t.Fatalf("unexpected quote: %+v", q)
	}
	if q.SurgeMultiplier != 1.25 {
		t.Fatalf("surge = %v, want 1.25", q.SurgeMultiplier)
	}
}

func TestPingFresh(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if PingFresh(now.Add(-30*time.Second), now, time.Minute) != true {
		t.Fatal("30s old ping should be fresh")
	}
	if PingFresh(now.Add(-2*time.Minute), now, time.Minute) != false {
		t.Fatal("2m old ping should be stale")
	}
	if PingFresh(time.Time{}, now, time.Minute) != false {
		t.Fatal("zero timestamp is stale")
	}
}

func TestTenantKeysAreIsolated(t *testing.T) {
	a := DriverLockKey("tenant-a", "driver-1")
	b := DriverLockKey("tenant-b", "driver-1")
	if a == b {
		t.Fatal("driver locks must be tenant scoped")
	}
	if GeoKey("a") == GeoKey("b") || RateLimitKey("a", 1) == RateLimitKey("b", 1) {
		t.Fatal("redis keys must be tenant scoped")
	}
	if RateLimitKey("a", 2) != "t:a:rl:2" {
		t.Fatalf("unexpected rate limit key: %s", RateLimitKey("a", 2))
	}
}
