package network

import (
	"strconv"
	"strings"
)

// Road classes, the most important first
const (
	Motorway uint8 = iota
	Trunk
	Primary
	Ramp
	Secondary
	Tertiary
	Minor
	Service
)

// road is what a car needs to know about a road.
type road struct {
	class     uint8
	speed     [2]uint8 // km/h forwards and backwards, 0 = not allowed
	residents bool     // Only to reach a place on this road
}

// Typical speeds in Germany where no sign is in the map
var roadTypes = map[string]road{
	"motorway":       {class: Motorway, speed: [2]uint8{120, 0}},
	"trunk":          {class: Trunk, speed: [2]uint8{90, 90}},
	"primary":        {class: Primary, speed: [2]uint8{70, 70}},
	"motorway_link":  {class: Ramp, speed: [2]uint8{60, 60}},
	"trunk_link":     {class: Ramp, speed: [2]uint8{50, 50}},
	"primary_link":   {class: Ramp, speed: [2]uint8{50, 50}},
	"secondary":      {class: Secondary, speed: [2]uint8{65, 65}},
	"secondary_link": {class: Secondary, speed: [2]uint8{45, 45}},
	"tertiary":       {class: Tertiary, speed: [2]uint8{55, 55}},
	"tertiary_link":  {class: Tertiary, speed: [2]uint8{40, 40}},
	"unclassified":   {class: Minor, speed: [2]uint8{45, 45}},
	"residential":    {class: Minor, speed: [2]uint8{30, 30}},
	"road":           {class: Minor, speed: [2]uint8{40, 40}},
	"living_street":  {class: Minor, speed: [2]uint8{walking, walking}},
	"service":        {class: Service, speed: [2]uint8{15, 15}},
	"track":          {class: Service, speed: [2]uint8{15, 15}}, // Only with a sign that allows cars
}

const walking = 7

type tagger interface{ Get(key string) string }

type access uint8

const (
	unknown access = iota
	open
	residents
	closed
)

// carAccess reads the access rules. The rule that is most exact for a car wins.
func carAccess(tags tagger) access {
	for _, key := range []string{"motorcar", "motor_vehicle", "vehicle", "access"} {
		switch value := tags.Get(key); value {
		case "", "unknown":
		case "yes", "permissive", "designated", "official", "public", "discouraged":
			return open
		case "destination", "customers", "delivery", "residents":
			return residents
		case "no", "private", "agricultural", "forestry", "emergency", "military", "bus", "psv", "permit", "use_sidepath":
			return closed
		default:
			if key != "access" || strings.Contains(value, ";") {
				if strings.Contains(value, "destination") || strings.Contains(value, "customers") || strings.Contains(value, "delivery") {
					return residents
				}
				return closed
			}
		}
	}
	return unknown
}

// carRoad returns false if a car cannot use the way.
func carRoad(tags tagger) (road, bool) {
	kind := tags.Get("highway")
	if kind == "" {
		return road{}, false
	}
	r, ok := roadTypes[kind]
	if !ok || tags.Get("area") == "yes" || tags.Get("impassable") == "yes" || tags.Get("smoothness") == "impassable" ||
		tags.Get("service") == "emergency_access" {
		return road{}, false
	}
	allowed := carAccess(tags)
	if allowed == closed || kind == "track" && allowed == unknown {
		return road{}, false
	}
	r.residents = allowed == residents

	forwards, backwards := directions(tags, kind)
	speed := r.speed[0]
	if v := signedSpeed(tags, "maxspeed", "maxspeed:type", "source:maxspeed", "zone:maxspeed", "zone:traffic"); v > 0 {
		speed = v
	}
	r.speed = [2]uint8{}
	for i, allowed := range []bool{forwards, backwards} {
		if !allowed {
			continue
		}
		r.speed[i] = speed
		if v := signedSpeed(tags, []string{"maxspeed:forward", "maxspeed:backward"}[i]); v > 0 {
			r.speed[i] = v
		}
	}
	return r, forwards || backwards
}

func directions(tags tagger, kind string) (forwards, backwards bool) {
	for _, key := range []string{"oneway:motorcar", "oneway:motor_vehicle", "oneway:vehicle", "oneway"} {
		switch tags.Get(key) {
		case "yes", "true", "1":
			return true, false
		case "-1", "reverse":
			return false, true
		case "no", "false", "0", "alternating":
			return true, true
		case "reversible": // The direction changes and is not in the map
			return false, false
		}
	}
	junction := tags.Get("junction")
	return true, kind != "motorway" && junction != "roundabout" && junction != "circular"
}

// signedSpeed returns the first speed in km/h that one of the tags contains, or 0.
func signedSpeed(tags tagger, keys ...string) uint8 {
	for _, key := range keys {
		if v := parseSpeed(tags.Get(key)); v > 0 {
			return v
		}
	}
	return 0
}

func parseSpeed(value string) uint8 {
	if value == "" {
		return 0
	}
	switch value {
	case "none", "DE:motorway":
		return roadTypes["motorway"].speed[0]
	case "walk", "DE:walk", "DE:living_street":
		return walking
	case "DE:urban":
		return 50
	case "DE:rural":
		return 100
	}
	if zone := strings.TrimPrefix(value, "DE:zone"); zone != value {
		value = strings.TrimPrefix(zone, ":")
	}
	digits := 0
	for digits < len(value) && value[digits] >= '0' && value[digits] <= '9' {
		digits++
	}
	v, err := strconv.Atoi(value[:digits])
	if err != nil {
		return 0
	}
	if v > 250 {
		v = 250
	}
	if strings.HasSuffix(value, "mph") {
		v = (v*1609 + 500) / 1000
	}
	return uint8(min(v, 250))
}

// Barriers that stop cars if the map does not say anything else
var closedBarriers = map[string]bool{
	"bollard": true, "block": true, "chain": true, "jersey_barrier": true, "log": true, "debris": true, "planter": true,
	"cycle_barrier": true, "motorcycle_barrier": true, "stile": true, "turnstile": true, "full-height_turnstile": true,
	"kissing_gate": true, "horse_stile": true, "rope": true, "fence": true, "wall": true, "hedge": true, "barrier_board": true,
}

func isBlocked(tags tagger) bool {
	barrier := tags.Get("barrier")
	if barrier == "" {
		return false
	}
	switch carAccess(tags) {
	case closed:
		return true
	case unknown:
		return closedBarriers[barrier]
	}
	return false
}
