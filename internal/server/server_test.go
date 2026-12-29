package server

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"route-planner/internal/network"
	"route-planner/internal/osm"
	"route-planner/internal/osm/osmtest"
)

const town = `
node 1 49.140 9.210
node 2 49.140 9.220
node 3 49.145 9.220
node 4 49.300 9.500
node 5 49.300 9.510
node 6 49.142 9.212 place=city name=Heilbronn population=130000
node 7 49.142 9.214
way 1 1,2 highway=primary maxspeed=50
way 2 2,3 highway=residential oneway=yes
way 3 4,5 highway=primary
way 4 1,3,7,1 natural=water
way 5 1,7 waterway=river
`

func newServer(t testing.TB) http.Handler {
	t.Helper()
	file, err := osm.Open(osmtest.Write(t, town))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	n, _, err := network.Build(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	return New(n)
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestPages(t *testing.T) {
	h := newServer(t)
	for path, want := range map[string]string{"/": "© OpenStreetMap contributors", "/app.js": "canvas", "/style.css": "{"} {
		if w := get(h, path); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: status %d, or %q is missing", path, w.Code, want)
		}
	}
	for path, want := range map[string]int{"/none": 404, "/app.ts": 404, "/api/none": 404, "/embed.go": 404} {
		if w := get(h, path); w.Code != want {
			t.Errorf("%s: status %d, want %d", path, w.Code, want)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/info", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d", w.Code)
	}
}

func TestRoute(t *testing.T) {
	h := newServer(t)
	w := get(h, "/api/route?from=49.1401,9.212&to=49.143,9.2201")
	var route struct {
		Meters, Seconds, FromRoad, ToRoad float64
		Points                            [][2]float64
	}
	if err := json.Unmarshal(w.Body.Bytes(), &route); err != nil || w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if math.Abs(route.Meters-918) > 3 || math.Abs(route.Seconds-82) > 1 {
		t.Errorf("%.0f m in %.0f s", route.Meters, route.Seconds)
	}
	if math.Abs(route.FromRoad-11) > 1 || math.Abs(route.ToRoad-7) > 1 {
		t.Errorf("the points are %.0f m and %.0f m from the road", route.FromRoad, route.ToRoad)
	}
	if len(route.Points) != 3 || route.Points[1] != [2]float64{49.14, 9.22} {
		t.Errorf("points: %v", route.Points)
	}
}

func TestRouteErrors(t *testing.T) {
	h := newServer(t)
	for query, want := range map[string]int{
		"from=49.14,9.212&to=49.3,9.505": 404, // Not connected, and no other road is near
		"from=48,8&to=49.14,9.212":       404, // No road near the start
		"from=49.14,9.212&to=48,8":       404,
		"":                               400,
		"from=49.14,9.212":               400,
		"from=a,b&to=49.14,9.212":        400,
		"from=NaN,9&to=49.14,9.212":      400,
		"from=1e99,9&to=49.14,9.212":     400,
		"from=91,9&to=49.14,9.212":       400,
		"from=49.14,9.212,3&to=49,9":     400,
	} {
		w := get(h, "/api/route?"+query)
		var body struct{ Error string }
		json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != want || body.Error == "" {
			t.Errorf("%s: status %d with message %q, want %d", query, w.Code, body.Error, want)
		}
	}
}

func TestManyRoutesAtTheSameTime(t *testing.T) {
	h := newServer(t)
	const path = "/api/route?from=49.1401,9.212&to=49.143,9.2201"
	want := get(h, path).Body.String()
	var running sync.WaitGroup
	for i := 0; i < 50; i++ {
		running.Add(1)
		go func() {
			defer running.Done()
			if got := get(h, path).Body.String(); got != want {
				t.Errorf("another answer: %s", got)
			}
		}()
	}
	running.Wait()
}

func TestInfo(t *testing.T) {
	w := get(newServer(t), "/api/info")
	var info struct {
		Box    [4]float64
		Date   string
		Places []struct {
			Name     string
			Rank     int
			Lat, Lon float64
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.Box != [4]float64{8, 48, 10, 50} || info.Date != "2023-11-14" || len(info.Places) != 1 || info.Places[0].Name != "Heilbronn" {
		t.Errorf("%+v", info)
	}
}

// tile returns how many lines of every kind are in a tile.
func tile(t *testing.T, h http.Handler, path string) map[int32]int {
	t.Helper()
	w := get(h, path)
	if w.Code != 200 {
		t.Fatalf("%s: status %d", path, w.Code)
	}
	data := w.Body.Bytes()
	lines := map[int32]int{}
	for len(data) > 0 {
		kind, count := int32(binary.LittleEndian.Uint32(data)), int(binary.LittleEndian.Uint32(data[4:]))
		if count < 2 {
			t.Errorf("%s: a line with %d points", path, count)
		}
		lines[kind]++
		data = data[8+8*count:]
	}
	return lines
}

func TestTile(t *testing.T) {
	h := newServer(t)
	x, y := tileAt(49.141, 9.212, 14)
	near := tile(t, h, tilePath(14, x, y))
	if near[int32(network.Primary)] != 1 || near[int32(network.Minor)] != 1 || near[riverKind] != 1 || near[lakeKind] != 1 {
		t.Errorf("zoom 14: %v", near)
	}
	x, y = tileAt(49.141, 9.212, 9)
	if far := tile(t, h, tilePath(9, x, y)); far[int32(network.Primary)] == 0 || far[int32(network.Minor)] != 0 {
		t.Errorf("zoom 9 must show big roads only: %v", far)
	}
	if empty := tile(t, h, "/api/tile?z=14&x=0&y=0"); len(empty) != 0 {
		t.Errorf("a tile far away: %v", empty)
	}
	for _, path := range []string{"/api/tile", "/api/tile?z=15&x=1&y=1", "/api/tile?z=3&x=8&y=1", "/api/tile?z=3&x=-1&y=1", "/api/tile?z=a&x=1&y=1"} {
		if w := get(h, path); w.Code != 400 {
			t.Errorf("%s: status %d, want 400", path, w.Code)
		}
	}
}

func tileAt(lat, lon float64, zoom int) (x, y int) {
	px, py := newProjection(zoom, 0, 0).apply(int32(lat*1e7), int32(lon*1e7))
	return int(px / tileSize), int(py / tileSize)
}

func tilePath(zoom, x, y int) string { return fmt.Sprintf("/api/tile?z=%d&x=%d&y=%d", zoom, x, y) }
