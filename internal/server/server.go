// Package server shows the map page and answers its questions.
package server

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"route-planner/internal/network"
	"route-planner/web"
)

// MaxMeters is how far away from a road a point can be.
const MaxMeters = 2000

type server struct {
	n       *network.Network
	tiles   tiler
	info    []byte
	routers chan *network.Router // A nil entry is a router that was not needed yet
}

// New returns the web server for a network.
func New(n *network.Network) http.Handler {
	s := &server{n: n, tiles: newTiler(n), info: info(n), routers: make(chan *network.Router, min(4, runtime.GOMAXPROCS(0)))}
	for i := 0; i < cap(s.routers); i++ {
		s.routers <- nil
	}
	mux := http.NewServeMux()
	for path, file := range map[string]struct{ kind, content string }{
		"/":          {"text/html; charset=utf-8", web.Page},
		"/app.js":    {"text/javascript; charset=utf-8", web.Script},
		"/style.css": {"text/css; charset=utf-8", web.Style},
	} {
		path, file := path, file
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", file.kind)
			w.Write([]byte(file.content))
		})
	}
	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(s.info)
	})
	mux.HandleFunc("/api/tile", s.tile)
	mux.HandleFunc("/api/route", s.route)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store") // The next network can be another one
		mux.ServeHTTP(w, r)
	})
}

func degrees(v int32) float64 { return float64(v) / 1e7 }

func info(n *network.Network) []byte {
	type place struct {
		Name       string  `json:"name"`
		Rank       uint8   `json:"rank"`
		Population uint32  `json:"population"`
		Lat        float64 `json:"lat"`
		Lon        float64 `json:"lon"`
	}
	result := struct {
		Box    [4]float64 `json:"box"` // West, south, east, north
		Date   string     `json:"date"`
		Places []place    `json:"places"`
	}{
		Box:    [4]float64{degrees(n.Box.MinLon), degrees(n.Box.MinLat), degrees(n.Box.MaxLon), degrees(n.Box.MaxLat)},
		Places: []place{},
	}
	if n.Timestamp != 0 {
		result.Date = time.Unix(n.Timestamp, 0).UTC().Format("2006-01-02")
	}
	for _, p := range n.Places {
		result.Places = append(result.Places, place{p.Name, p.Rank, p.Population, degrees(p.Lat), degrees(p.Lon)})
	}
	data, _ := json.Marshal(result) // Cannot fail with these types
	return data
}

func (s *server) tile(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var v [3]int
	for i, name := range []string{"z", "x", "y"} {
		number, err := strconv.Atoi(query.Get(name))
		if err != nil {
			number = -1
		}
		v[i] = number
	}
	zoom, x, y := v[0], v[1], v[2]
	if zoom < 0 || zoom > maxZoom || x < 0 || y < 0 || x >= 1<<zoom || y >= 1<<zoom {
		http.Error(w, "this tile does not exist", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(s.tiles.tile(zoom, x, y))
}

func (s *server) route(w http.ResponseWriter, r *http.Request) {
	var points [2]network.Point
	for i, name := range []string{"from", "to"} {
		lat, lon, ok := ParsePoint(r.URL.Query().Get(name))
		if !ok {
			answer(w, http.StatusBadRequest, problem{name + " must be a latitude and a longitude, for example 49.1427,9.2205"})
			return
		}
		nearest := []func(lat, lon int32, limit float64) (network.Point, bool){s.n.NearestStart, s.n.NearestEnd}[i]
		if points[i], ok = nearest(lat, lon, MaxMeters); !ok {
			answer(w, http.StatusNotFound, problem{"There is no road for cars near the " + []string{"start", "destination"}[i] + "."})
			return
		}
	}

	var router *network.Router
	select {
	case router = <-s.routers:
	case <-r.Context().Done():
		return
	}
	if router == nil {
		router = network.NewRouter(s.n)
	}
	route, err := router.Route(points[0], points[1])
	s.routers <- router

	if errors.Is(err, network.ErrNoRoute) {
		answer(w, http.StatusNotFound, problem{"There is no way for a car between these two points."})
		return
	}
	result := struct {
		Meters   float64      `json:"meters"`
		Seconds  float64      `json:"seconds"`
		FromRoad float64      `json:"fromRoad"` // Meters between the start and the road
		ToRoad   float64      `json:"toRoad"`   // Meters between the road and the destination
		Points   [][2]float64 `json:"points"`
	}{
		float64(route.Centimeters) / 100, float64(route.Milliseconds) / 1000,
		points[0].Meters, points[1].Meters, make([][2]float64, len(route.Lat)),
	}
	for i := range route.Lat {
		result.Points[i] = [2]float64{degrees(route.Lat[i]), degrees(route.Lon[i])}
	}
	answer(w, http.StatusOK, result)
}

type problem struct {
	Error string `json:"error"`
}

func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// ParsePoint reads "latitude,longitude" in degrees.
func ParsePoint(text string) (lat, lon int32, ok bool) {
	first, second, _ := strings.Cut(text, ",")
	var values [2]int32
	for i, part := range []string{first, second} {
		v, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if limit := []float64{90, 180}[i]; err != nil || !(v >= -limit && v <= limit) {
			return 0, 0, false
		}
		values[i] = int32(math.Round(v * 1e7))
	}
	return values[0], values[1], true
}
