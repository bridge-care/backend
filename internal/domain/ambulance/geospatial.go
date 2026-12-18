package ambulance

import (
	"math"
	"time"

	"github.com/shopspring/decimal"
)

const earthRadiusKM = 6371.0
const defaultSpeedKMPH = 40.0

type GeoPoint struct {
	Lat float64
	Lon float64
}

func DefaultDKIPolygon() []GeoPoint {
	return []GeoPoint{
		{Lat: -6.30, Lon: 106.75},
		{Lat: -6.30, Lon: 106.90},
		{Lat: -6.15, Lon: 106.90},
		{Lat: -6.15, Lon: 106.75},
	}
}

func PointInPolygon(lat, lon float64, polygon []GeoPoint) bool {
	if len(polygon) < 3 {
		return false
	}
	inside := false
	j := len(polygon) - 1
	for i := 0; i < len(polygon); i++ {
		yi, xi := polygon[i].Lat, polygon[i].Lon
		yj, xj := polygon[j].Lat, polygon[j].Lon

		minLat, maxLat := math.Min(yi, yj), math.Max(yi, yj)
		minLon, maxLon := math.Min(xi, xj), math.Max(xi, xj)
		if lat >= minLat && lat <= maxLat && lon >= minLon && lon <= maxLon {
			if math.Abs((xj-xi)*(lat-yi)-(yj-yi)*(lon-xi)) < 1e-12 {
				return true
			}
		}

		intersects := ((yi > lat) != (yj > lat)) && (lon < (xj-xi)*(lat-yi)/(yj-yi)+xi)
		if intersects {
			inside = !inside
		}
		j = i
	}
	return inside
}

func HaversineKM(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180.0
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	rLat1 := lat1 * rad
	rLat2 := lat2 * rad

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rLat1)*math.Cos(rLat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return earthRadiusKM * c
}

func EstimateETAMinutes(distanceKM float64) int {
	if distanceKM <= 0 {
		return 1
	}
	minutes := int(math.Ceil((distanceKM / defaultSpeedKMPH) * 60.0))
	if minutes < 1 {
		return 1
	}
	return minutes
}

func AccumulateTelemetryDistanceKM(points []TelemetryPoint) decimal.Decimal {
	if len(points) < 2 {
		return decimal.Zero
	}
	total := 0.0
	for i := 1; i < len(points); i++ {
		total += HaversineKM(points[i-1].Latitude, points[i-1].Longitude, points[i].Latitude, points[i].Longitude)
	}
	return decimal.NewFromFloat(total).Round(2)
}

func IsRecentLocation(recordedAt time.Time, maxAge time.Duration) bool {
	return time.Since(recordedAt) <= maxAge
}
