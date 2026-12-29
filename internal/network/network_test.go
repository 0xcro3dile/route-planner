package network

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"route-planner/internal/osm"
	"route-planner/internal/osm/osmtest"
)

func build(t testing.TB, text string, box *osm.Box) (*Network, Report) {
	t.Helper()
	file, err := osm.Open(osmtest.Write(t, text))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	n, report, err := Build(file, box)
	if err != nil {
		t.Fatal(err)
	}
	return n, report
}

func at(lat, lon float64) (int32, int32) {
	return int32(math.Round(lat * 1e7)), int32(math.Round(lon * 1e7))
}

func find(t testing.TB, n *Network, from, to [2]float64) (Route, error) {
	t.Helper()
	var points [2]Point
	for i, p := range [][2]float64{from, to} {
		lat, lon := at(p[0], p[1])
		point, ok := n.Nearest(lat, lon, 2000)
		if !ok {
			t.Fatalf("no road near %v", p)
		}
		points[i] = point
	}
	return NewRouter(n).Route(points[0], points[1])
}

// nodes returns the IDs of the map nodes that the route passes, for example "1 2 3".
func nodes(t testing.TB, text string, route Route) string {
	t.Helper()
	ids := map[[2]int32]string{}
	for _, line := range strings.Split(text, "\n") {
		var id string
		var lat, lon float64
		if k, _ := fmt.Sscanf(line, "node %s %f %f", &id, &lat, &lon); k == 3 {
			a, b := at(lat, lon)
			ids[[2]int32{a, b}] = id
		}
	}
	var list []string
	for i := range route.Lat {
		if id := ids[[2]int32{route.Lat[i], route.Lon[i]}]; id != "" && (len(list) == 0 || list[len(list)-1] != id) {
			list = append(list, id)
		}
	}
	return strings.Join(list, " ")
}

// A square. Points on the left side (way 14) and on the right side (way 12) are start and end.
//
//	4 ------ 3
//	|        |
//	W        E
//	|        |
//	1 ------ 2
const square = `
node 1 49.000 9.000
node 2 49.000 9.004
node 3 49.004 9.004
node 4 49.004 9.000
way 11 1,2 highway=residential BOTTOM
way 12 2,3 highway=residential
way 13 3,4 highway=residential
way 14 4,1 highway=residential
`

var west, east = [2]float64{49.001, 9.000}, [2]float64{49.001, 9.004}

const bottom, bottomBack, top, topBack = "1 2", "2 1", "4 3", "3 4"

func TestOneWayAndClosedRoads(t *testing.T) {
	for _, test := range []struct{ tags, there, back string }{
		{"", bottom, bottomBack},
		{"oneway=no", bottom, bottomBack},

		// One-way streets
		{"oneway=yes", bottom, topBack},
		{"oneway=-1", top, bottomBack},
		{"junction=roundabout", bottom, topBack},
		{"junction=roundabout oneway=no", bottom, bottomBack},
		{"oneway=yes oneway:motor_vehicle=no", bottom, bottomBack},
		{"oneway=reversible", top, topBack},

		// Closed roads
		{"access=no", top, topBack},
		{"access=private", top, topBack},
		{"vehicle=no", top, topBack},
		{"motor_vehicle=forestry", top, topBack},
		{"motorcar=no", top, topBack},
		{"motor_vehicle=agricultural;forestry", top, topBack},
		{"impassable=yes", top, topBack},
		{"access=no motorcar=yes", bottom, bottomBack},
		{"access=yes motor_vehicle=no", top, topBack},
		{"access=permissive", bottom, bottomBack},
		{"access=destination", top, topBack},
		{"motor_vehicle=customers", top, topBack},
	} {
		t.Run(test.tags, func(t *testing.T) {
			text := strings.Replace(square, "BOTTOM", test.tags, 1)
			n, _ := build(t, text, nil)
			for _, way := range []struct {
				from, to [2]float64
				want     string
			}{{west, east, test.there}, {east, west, test.back}} {
				route, err := find(t, n, way.from, way.to)
				if err != nil {
					t.Fatal(err)
				}
				if got := nodes(t, text, route); got != way.want {
					t.Errorf("from %v to %v: route over %q, want %q", way.from, way.to, got, way.want)
				}
			}
		})
	}
}

func TestRoadTypesWithoutCars(t *testing.T) {
	for _, kind := range []string{"footway", "cycleway", "path", "pedestrian", "steps", "track", "construction", "proposed", "bus_guideway"} {
		text := strings.Replace(square, "highway=residential BOTTOM", "highway="+kind, 1)
		n, _ := build(t, text, nil)
		route, err := find(t, n, west, east)
		if err != nil || nodes(t, text, route) != top {
			t.Errorf("a car uses highway=%s", kind)
		}
	}
}

func TestBarriers(t *testing.T) {
	for tags, want := range map[string]string{
		"barrier=bollard":                  top,
		"barrier=gate access=private":      top,
		"barrier=lift_gate motorcar=no":    top,
		"barrier=gate":                     bottom,
		"barrier=bollard motorcar=yes":     bottom,
		"barrier=cattle_grid":              bottom,
		"barrier=bollard access=permitted": top,
	} {
		text := strings.Replace(square, "way 11 1,2", "way 11 1,5,2", 1) + "\nnode 5 49.000 9.002 " + tags
		n, _ := build(t, text, nil)
		route, err := find(t, n, west, east)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Replace(nodes(t, text, route), "1 5 2", bottom, 1); got != want {
			t.Errorf("%s: route over %q, want %q", tags, got, want)
		}
	}
}

// A crossing in the middle (5) with a detour from the south over the east to the west. The dead end 3
// is far away, so that nobody turns around there.
//
//	      3
//	      |
//	4 --- 5 --- 2
//	|     |     |
//	8 --- 1 --- 7
const crossing = `
node 1 49.000 9.004
node 2 49.004 9.008
node 3 49.060 9.004
node 4 49.004 9.000
node 5 49.004 9.004
node 7 49.000 9.008
node 8 49.000 9.000
way 21 1,5 highway=residential
way 22 5,2 highway=residential
way 23 5,3 highway=residential
way 24 5,4 highway=residential
way 25 2,7 highway=residential
way 26 7,1 highway=residential
`

var south, west2, north, east2 = [2]float64{49.002, 9.004}, [2]float64{49.004, 9.002}, [2]float64{49.006, 9.004}, [2]float64{49.004, 9.006}

func TestTurnRestrictions(t *testing.T) {
	const left = "relation 1 way:21:from node:5:via way:24:to type=restriction "
	const straight = "relation 1 way:21:from node:5:via way:23:to type=restriction "
	const detour = "1 7 2 5"
	for _, test := range []struct {
		restriction string
		to          [2]float64
		want        string
	}{
		{"", west2, "5"},
		{left + "restriction=no_left_turn", west2, detour},
		{left + "restriction=no_left_turn", north, "5"},
		{left + "restriction=no_left_turn", east2, "5"},
		{straight + "restriction=only_straight_on", west2, detour},
		{straight + "restriction=only_straight_on", north, "5"},
		{left + "restriction:motorcar=no_left_turn", west2, detour},
		{left + "restriction=no_left_turn except=bicycle;motorcar", west2, "5"},
		{left + "restriction=no_left_turn except=bus", west2, detour},
		{left + "restriction:hgv=no_left_turn", west2, "5"},
		{left + "restriction:conditional=no_left_turn_@_(Mo-Fr)", west2, "5"},
		{"relation 1 way:21:from way:26:from node:5:via way:24:to type=restriction restriction=no_entry", west2, detour},
		{"relation 1 way:21:from node:5:via way:24:to way:23:to type=restriction restriction=no_exit", north, detour},
	} {
		text := crossing + test.restriction
		n, _ := build(t, text, nil)
		route, err := find(t, n, south, test.to)
		if err != nil {
			t.Errorf("%s: %v", test.restriction, err)
			continue
		}
		if got := nodes(t, text, route); got != test.want {
			t.Errorf("%s: route over %q, want %q", test.restriction, got, test.want)
		}
	}
}

func TestReportCountsRestrictions(t *testing.T) {
	_, report := build(t, crossing+`
relation 1 way:21:from node:5:via way:24:to type=restriction restriction=no_left_turn
relation 2 way:21:from way:22:via way:25:to type=restriction restriction=no_u_turn
relation 3 way:21:from node:5:via way:24:to type=restriction restriction:conditional=no_left_turn_@_(Mo-Fr)
relation 4 way:21:from node:5:via way:99:to type=restriction restriction=no_left_turn
relation 5 way:21:from node:5:via way:24:to type=restriction restriction:hgv=no_left_turn`, nil)
	if want := (Restrictions{Used: 1, OverRoads: 1, WithTimes: 1, NotUsable: 1}); report.Restrictions != want {
		t.Errorf("got %+v, want %+v", report.Restrictions, want)
	}
}

func TestUnreachablePoints(t *testing.T) {
	const island = "\nnode 20 49.010 9.000\nnode 21 49.010 9.004\nway 30 20,21 highway=residential"
	n, _ := build(t, square+island, nil)
	if _, err := find(t, n, west, [2]float64{49.010, 9.002}); !errors.Is(err, ErrNoRoute) {
		t.Errorf("road without a connection: got %v, want ErrNoRoute", err)
	}

	const trap = "\nnode 20 49.000 9.010\nway 30 2,20 highway=residential oneway=yes"
	n, _ = build(t, square+trap, nil)
	end := [2]float64{49.000, 9.008}
	if _, err := find(t, n, west, end); err != nil {
		t.Errorf("into a one-way street: %v", err)
	}
	if _, err := find(t, n, end, west); !errors.Is(err, ErrNoRoute) {
		t.Errorf("out of a one-way street without an exit: got %v, want ErrNoRoute", err)
	}

	lat, lon := at(49.5, 9.5)
	if _, ok := n.Nearest(lat, lon, 2000); ok {
		t.Error("found a road that is 60 km away")
	}
}

func TestClicksSkipSmallRoadsWithoutAConnection(t *testing.T) {
	const more = `
node 20 49.010 9.000
node 21 49.010 9.004
way 30 20,21 highway=residential
node 22 49.000 9.010
way 31 2,22 highway=residential oneway=yes
node 23 49.000 8.994
way 32 23,1 highway=residential oneway=yes
`
	n, _ := build(t, square+more, nil)
	island, into, out := [2]float64{49.010, 9.002}, [2]float64{49.000, 9.008}, [2]float64{49.000, 8.996}
	for _, test := range []struct {
		name       string
		click      [2]float64
		start, end [2]float64 // Where a route that starts or ends at the click should do so
	}{
		{"road with a connection", west, west, west},
		{"island", island, [2]float64{49.004, 9.002}, [2]float64{49.004, 9.002}},
		{"only a way in", into, [2]float64{49.000, 9.004}, into},
		{"only a way out", out, out, [2]float64{49.000, 9.000}},
	} {
		lat, lon := at(test.click[0], test.click[1])
		start, _ := n.NearestStart(lat, lon, 2000)
		end, _ := n.NearestEnd(lat, lon, 2000)
		for i, got := range []Point{start, end} {
			want := [][2]float64{test.start, test.end}[i]
			if a, b := at(want[0], want[1]); math.Abs(float64(got.Lat-a)) > 5 || math.Abs(float64(got.Lon-b)) > 5 {
				t.Errorf("%s: %s at %d %d, want %d %d", test.name, []string{"start", "end"}[i], got.Lat, got.Lon, a, b)
			}
		}
	}

	// If there is nothing better, the closest road is taken, so that the user hears that there is no way
	lat, lon := at(island[0], island[1])
	if p, ok := n.NearestEnd(lat, lon, 100); !ok || p.Lat != lat {
		t.Errorf("only an island is near: got %v %v", p, ok)
	}
}

func TestClicksKeepBigAreasWithoutAConnection(t *testing.T) {
	// Two towns without a road between them, for example because the --bbox cuts the road away
	var text strings.Builder
	town := func(first, size int, lat float64) {
		for i := 0; i < size*size; i++ {
			fmt.Fprintf(&text, "node %d %.4f %.4f\n", first+i, lat+float64(i/size)*0.001, 9+float64(i%size)*0.001)
		}
		for i := 0; i < size; i++ {
			row, column := []string{}, []string{}
			for k := 0; k < size; k++ {
				row, column = append(row, fmt.Sprint(first+i*size+k)), append(column, fmt.Sprint(first+k*size+i))
			}
			fmt.Fprintf(&text, "way %d %s highway=residential\nway %d %s highway=residential\n",
				first+2*i, strings.Join(row, ","), first+2*i+1, strings.Join(column, ","))
		}
	}
	town(1000, 12, 49.000)
	town(2000, 11, 49.013)
	n, _ := build(t, text.String(), nil)
	lat, lon := at(49.0135, 9.002)
	if p, _ := n.NearestStart(lat, lon, 2000); p.Lat < 490130000 {
		t.Errorf("the click went to the other town: %v", p)
	}
}

func TestPointsFarAwayAreRefusedQuickly(t *testing.T) {
	n, _ := build(t, square, nil)
	done := make(chan bool)
	go func() {
		for _, p := range [][2]float64{{90, 9}, {-90, 9}, {89.9999, -180}, {0, 0}, {49, -180}, {49, 180}, {50, 9}} {
			lat, lon := at(p[0], p[1])
			if _, ok := n.Nearest(lat, lon, 2000); ok {
				t.Errorf("found a road near %v", p)
			}
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the search takes too long")
	}
}

func TestResidentsOnlyRoads(t *testing.T) {
	// The shortcut 1-2 is for residents. The yard 5-6 can only be reached over it.
	text := strings.Replace(square, "way 11 1,2 highway=residential BOTTOM", "way 11 1,5,2 highway=residential access=destination", 1) +
		"\nnode 5 49.000 9.002\nnode 6 48.998 9.002\nway 31 5,6 highway=service"
	n, _ := build(t, text, nil)
	yard, shortcut := [2]float64{48.999, 9.002}, [2]float64{49.000, 9.001}
	for _, test := range []struct {
		from, to [2]float64
		want     string
	}{
		{west, east, top},
		{west, shortcut, "1"},
		{shortcut, west, "1"},
		{west, yard, "1 5"},
		{yard, east, "5 2"},
		{yard, shortcut, "5"},
	} {
		route, err := find(t, n, test.from, test.to)
		if err != nil {
			t.Errorf("%v to %v: %v", test.from, test.to, err)
			continue
		}
		if got := nodes(t, text, route); got != test.want {
			t.Errorf("%v to %v: route over %q, want %q", test.from, test.to, got, test.want)
		}
	}
}

func TestFastestIsNotAlwaysShortest(t *testing.T) {
	text := strings.Replace(square, "BOTTOM", "maxspeed=10", 1)
	n, _ := build(t, text, nil)
	route, err := find(t, n, west, east)
	if err != nil || nodes(t, text, route) != top {
		t.Errorf("the route uses the slow road, error %v", err)
	}
}

func TestDistanceAndTime(t *testing.T) {
	n, _ := build(t, "node 1 49.0 9.0\nnode 2 49.1 9.0\nway 1 1,2 highway=primary maxspeed=100", nil)
	route, err := find(t, n, [2]float64{49.0, 9.0}, [2]float64{49.1, 9.0})
	if err != nil {
		t.Fatal(err)
	}
	// 0.1 degrees to the north are 11120.6 m on the WGS84 ellipsoid at this latitude
	if d := float64(route.Centimeters) / 100; math.Abs(d-11120.6) > 0.5 {
		t.Errorf("distance is %.1f m", d)
	}
	if s := float64(route.Milliseconds) / 1000; math.Abs(s-400.3) > 0.1 {
		t.Errorf("time is %.1f s", s)
	}
}

func TestStartAndEndOnTheSameRoad(t *testing.T) {
	text := strings.Replace(square, "BOTTOM", "oneway=yes", 1)
	n, _ := build(t, text, nil)
	a, b := [2]float64{49.000, 9.001}, [2]float64{49.000, 9.003}
	for _, test := range []struct {
		from, to [2]float64
		want     string
	}{{a, b, ""}, {b, a, "2 3 4 1"}, {a, a, ""}} {
		route, err := find(t, n, test.from, test.to)
		if err != nil {
			t.Fatal(err)
		}
		if got := nodes(t, text, route); got != test.want {
			t.Errorf("route over %q, want %q", got, test.want)
		}
	}
	if route, _ := find(t, n, a, a); route.Centimeters != 0 || route.Milliseconds != 0 {
		t.Errorf("a route to the same point is %d cm long", route.Centimeters)
	}
}

func TestTurningAroundOnlyInDeadEnds(t *testing.T) {
	// Leaving way 21 to the left is forbidden. Turning around in the dead end 3 is allowed, on the crossing 5 not.
	text := strings.Replace(crossing, "way 22 5,2 highway=residential\n", "", 1) +
		"relation 1 way:21:from node:5:via way:24:to type=restriction restriction=no_left_turn"
	n, _ := build(t, text, nil)
	route, err := find(t, n, south, west2)
	if err != nil {
		t.Fatal(err)
	}
	if got := nodes(t, text, route); got != "5 3 5" {
		t.Errorf("route over %q", got)
	}
}

func TestSpeeds(t *testing.T) {
	for text, want := range map[string][2]uint8{
		"highway=residential":                             {30, 30},
		"highway=residential maxspeed=50":                 {50, 50},
		"highway=motorway":                                {120, 0},
		"highway=motorway maxspeed=none":                  {120, 0},
		"highway=motorway maxspeed=80":                    {80, 0},
		"highway=primary maxspeed=DE:urban":               {50, 50},
		"highway=primary maxspeed=DE:rural":               {100, 100},
		"highway=primary maxspeed:type=DE:urban":          {50, 50},
		"highway=primary source:maxspeed=DE:zone:30":      {30, 30},
		"highway=primary maxspeed=30_mph":                 {48, 48},
		"highway=primary maxspeed=walk":                   {7, 7},
		"highway=primary maxspeed=signals":                {70, 70},
		"highway=primary maxspeed=0":                      {70, 70},
		"highway=living_street":                           {7, 7},
		"highway=primary maxspeed:forward=60 maxspeed=80": {60, 80},
		"highway=primary maxspeed=9999":                   {250, 250},
		"highway=track motor_vehicle=yes":                 {15, 15},
	} {
		tags := map[string]string{}
		for _, tag := range strings.Fields(text) {
			key, value, _ := strings.Cut(tag, "=")
			tags[key] = strings.ReplaceAll(value, "_mph", " mph")
		}
		if got, _ := carRoad(mapTags(tags)); got.speed != want {
			t.Errorf("%s: speed is %v, want %v", text, got.speed, want)
		}
	}
}

type mapTags map[string]string

func (m mapTags) Get(key string) string { return m[key] }

// The road 1-2-3-4 leaves the area between 2 and 3 and comes back.
const edge = `
node 1 49.000 9.000
node 2 49.000 9.002
node 3 49.020 9.002
node 4 49.000 9.004
node 5 49.000 9.006
node 6 49.030 9.004
way 1 1,2,3,4,5 highway=residential
way 2 3,6 highway=residential
`

func TestBoxCutsRoadsWithoutBreakingThem(t *testing.T) {
	box := osm.Box{MinLat: 489900000, MinLon: 89900000, MaxLat: 490100000, MaxLon: 90100000}
	n, _ := build(t, edge, &box)
	route, err := find(t, n, [2]float64{49.000, 9.001}, [2]float64{49.000, 9.005})
	if err != nil {
		t.Fatal(err)
	}
	// Both parts still meet in node 3, just outside of the area. A direct line from 2 to 4 would be wrong.
	if got := nodes(t, edge, route); got != "2 3 4" {
		t.Errorf("route over %q", got)
	}
	for i := range n.Lat {
		if n.Lat[i] == 490300000 {
			t.Error("node 6 is far outside but still in the network")
		}
	}

	// Now the road is only connected outside of the area, so there is no way
	far := strings.Replace(edge, "way 1 1,2,3,4,5", "way 1 1,2,3,6,7,4,5", 1) + "node 7 49.030 9.006"
	n, _ = build(t, far, &box)
	if _, err := find(t, n, [2]float64{49.000, 9.001}, [2]float64{49.000, 9.005}); !errors.Is(err, ErrNoRoute) {
		t.Errorf("got %v, want ErrNoRoute", err)
	}
}

func TestBoxKeepsTheRestrictionsAtItsEdge(t *testing.T) {
	// The crossing 2 is outside of the area. From way 1 a car must go straight on into way 2, which was
	// cut away. So it must not turn into way 3, which comes back.
	const text = `
node 1 49.000 9.000
node 2 49.020 9.002
node 3 49.040 9.002
node 4 49.000 9.004
way 1 1,2 highway=residential
way 2 2,3 highway=residential
way 3 2,4 highway=residential
`
	const only = "relation 1 way:1:from node:2:via way:2:to type=restriction restriction=only_straight_on"
	box := osm.Box{MinLat: 489900000, MinLon: 89900000, MaxLat: 490100000, MaxLon: 90100000}
	from, to := [2]float64{49.000, 9.000}, [2]float64{49.000, 9.004}
	n, _ := build(t, text, &box)
	if _, err := find(t, n, from, to); err != nil {
		t.Errorf("without the restriction: %v", err)
	}
	n, _ = build(t, text+only, &box)
	if _, err := find(t, n, from, to); !errors.Is(err, ErrNoRoute) {
		t.Errorf("with the restriction: got %v, want ErrNoRoute", err)
	}
}

func TestBoxKeepsRoadsThatOnlyPassThrough(t *testing.T) {
	box := osm.Box{MinLat: 489900000, MinLon: 89900000, MaxLat: 490100000, MaxLon: 90100000}
	n, _ := build(t, "node 1 49.0 8.9\nnode 2 49.0 9.1\nnode 3 49.1 8.9\nnode 4 49.1 9.1\nway 1 1,2 highway=primary\nway 2 3,4 highway=primary", &box)
	if got := len(n.Class); got != 1 {
		t.Errorf("%d roads, want only the one that crosses the area", got)
	}
}

func TestMapsWithMissingNodes(t *testing.T) {
	n, _ := build(t, square+"\nway 40 1,777,2 highway=motorway\nway 41 3,778 highway=motorway\nway 42 779 highway=motorway", nil)
	if got := len(n.Class); got != 4 {
		t.Errorf("%d roads, want the 4 of the square", got)
	}
}

func save(t testing.TB, n *Network) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "map.network")
	if err := n.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

const withWater = square + `
node 30 49.001 9.001
node 31 49.002 9.002
node 32 49.001 9.003
node 40 49.002 9.002 place=village name=Musterdorf
way 50 30,31 waterway=river
way 51 30,31,32,30 natural=water
relation 1 way:14:from node:1:via way:11:to type=restriction restriction=no_left_turn`

func TestSavedNetworkIsTheSame(t *testing.T) {
	n, _ := build(t, withWater, nil)
	path := save(t, n)
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path)
	second, _ := os.ReadFile(save(t, loaded))
	if !bytes.Equal(first, second) {
		t.Error("saving a loaded network gives another file")
	}
	if len(loaded.Places) != 1 || loaded.Places[0].Name != "Musterdorf" || len(loaded.WaterKind) != 2 {
		t.Errorf("places %v, water %v", loaded.Places, loaded.WaterKind)
	}
	a, errA := find(t, n, west, east)
	b, errB := find(t, loaded, west, east)
	if errA != nil || errB != nil || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("different routes: %v %v", errA, errB)
	}
}

func TestLoadRefusesDamagedFiles(t *testing.T) {
	n, _ := build(t, withWater, nil)
	good, _ := os.ReadFile(save(t, n))
	path := filepath.Join(t.TempDir(), "bad.network")
	for i := range good {
		damaged := bytes.Clone(good)
		damaged[i] ^= 64
		os.WriteFile(path, damaged, 0o600)
		if _, err := Load(path); err == nil {
			t.Fatalf("a wrong byte at position %d was accepted", i)
		}
		os.WriteFile(path, good[:i], 0o600)
		if _, err := Load(path); err == nil {
			t.Fatalf("a file with only %d bytes was accepted", i)
		}
	}
	os.WriteFile(path, append(bytes.Clone(good), 0), 0o600)
	if _, err := Load(path); err == nil {
		t.Error("a file with too many bytes was accepted")
	}
}

func TestSameInputGivesTheSameFile(t *testing.T) {
	text, _ := randomMap(rand.New(rand.NewSource(7)), 14)
	path := osmtest.Write(t, strings.ReplaceAll(text, "\nway", "\n\nway")) // Many blocks, so that work is parallel
	var first []byte
	for _, processors := range []int{1, 2, 16, 16} {
		old := runtime.GOMAXPROCS(processors)
		file, err := osm.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		n, _, err := Build(file, nil)
		file.Close()
		runtime.GOMAXPROCS(old)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(save(t, n))
		if first == nil {
			first = data
		} else if !bytes.Equal(first, data) {
			t.Fatalf("another file with %d processors", processors)
		}
	}
}

// link is one straight piece of road in one direction.
type link struct {
	from, to, way int
	ms            float64
}

// randomMap returns a grid of streets with random one-way streets, speeds and turn restrictions,
// and the same map as a plain list for the slow comparison search.
func randomMap(random *rand.Rand, size int) (string, reference) {
	var text strings.Builder
	ref := reference{banned: map[[3]int]bool{}}
	id := func(row, column int) int { return row*size + column + 1 }
	for row := 0; row < size; row++ {
		for column := 0; column < size; column++ {
			lat, lon := 49+float64(row)*0.002+random.Float64()*0.001, 9+float64(column)*0.003+random.Float64()*0.001
			lat, lon = math.Round(lat*1e7)/1e7, math.Round(lon*1e7)/1e7
			ref.places = append(ref.places, [2]float64{lat, lon})
			fmt.Fprintf(&text, "node %d %.7f %.7f\n", id(row, column), lat, lon)
		}
	}
	ways := map[int][]int{} // Ways at a node
	way := 0
	street := func(a, b int) {
		if random.Intn(100) < 15 {
			return
		}
		way++
		speed := 10 + 10*random.Intn(10)
		oneway := random.Intn(4) == 0
		fmt.Fprintf(&text, "way %d %d,%d highway=residential maxspeed=%d", way, a, b, speed)
		if oneway {
			text.WriteString(" oneway=yes")
		}
		text.WriteString("\n")
		p, q := ref.places[a-1], ref.places[b-1]
		lat1, lon1 := at(p[0], p[1])
		lat2, lon2 := at(q[0], q[1])
		ms := meters(lat1, lon1, lat2, lon2) * 3600 / float64(speed)
		ref.links = append(ref.links, link{a, b, way, ms})
		if !oneway {
			ref.links = append(ref.links, link{b, a, way, ms})
		}
		ways[a] = append(ways[a], way)
		ways[b] = append(ways[b], way)
	}
	for row := 0; row < size; row++ {
		for column := 0; column < size; column++ {
			if column+1 < size {
				street(id(row, column), id(row, column+1))
			}
			if row+1 < size {
				street(id(row, column), id(row+1, column))
			}
		}
	}
	for i := 1; i <= size*size; i++ {
		if list := ways[i]; len(list) > 2 && random.Intn(2) == 0 {
			from, to := list[random.Intn(len(list))], list[random.Intn(len(list))]
			if from == to {
				continue
			}
			kind := "no_left_turn"
			if random.Intn(4) == 0 && ref.leaves(to, i) {
				kind = "only_straight_on"
				for _, other := range list {
					if other != to {
						ref.banned[[3]int{from, i, other}] = true
					}
				}
			} else {
				ref.banned[[3]int{from, i, to}] = true
			}
			fmt.Fprintf(&text, "relation %d way:%d:from node:%d:via way:%d:to type=restriction restriction=%s\n", i, from, i, to, kind)
		}
	}
	return text.String(), ref
}

type reference struct {
	places [][2]float64
	links  []link
	banned map[[3]int]bool
}

func (r reference) leaves(way, node int) bool {
	for _, l := range r.links {
		if l.way == way && l.from == node {
			return true
		}
	}
	return false
}

// fastest tries every turn again and again until nothing gets better. It is slow but very simple.
// The route starts at the beginning of the first link and ends at the end of the last link.
func (r reference) fastest(start, end int) float64 {
	exits := map[int]int{}
	for _, l := range r.links {
		exits[l.from]++
	}
	cost := make([]float64, len(r.links))
	for i := range cost {
		cost[i] = math.Inf(1)
	}
	for i, l := range r.links {
		if l.way == r.links[start].way { // The start is in the middle of this road
			cost[i] = l.ms / 2
		}
	}
	best := math.Inf(1)
	if r.links[start].way == r.links[end].way {
		return 0
	}
	for changed := true; changed; {
		changed = false
		for i, a := range r.links {
			for j, b := range r.links {
				if a.to != b.from || r.banned[[3]int{a.way, a.to, b.way}] {
					continue
				}
				if a.way == b.way && exits[a.to] > 1 { // Turning around
					continue
				}
				if b.way == r.links[end].way {
					best = math.Min(best, cost[i]+b.ms/2)
				}
				if c := cost[i] + b.ms; c < cost[j]-1e-9 {
					cost[j], changed = c, true
				}
			}
		}
	}
	return best
}

func TestRandomMapsAgainstASimpleSearch(t *testing.T) {
	random := rand.New(rand.NewSource(3))
	reachable, unreachable := 0, 0
	for i := 0; i < 60; i++ {
		text, ref := randomMap(random, 5)
		n, _ := build(t, text, nil)
		router := NewRouter(n)
		for j := 0; j < 10; j++ {
			start, end := random.Intn(len(ref.links)), random.Intn(len(ref.links))
			var points [2]Point
			for k, l := range []link{ref.links[start], ref.links[end]} {
				a, b := ref.places[l.from-1], ref.places[l.to-1]
				lat, lon := at((a[0]+b[0])/2, (a[1]+b[1])/2)
				points[k], _ = n.Nearest(lat, lon, 1000)
			}
			want := ref.fastest(start, end)
			route, err := router.Route(points[0], points[1])
			if math.IsInf(want, 1) {
				unreachable++
				if !errors.Is(err, ErrNoRoute) {
					t.Fatalf("map %d: got %v, want ErrNoRoute\n%s", i, err, text)
				}
				continue
			}
			reachable++
			if err != nil {
				t.Fatalf("map %d: %v, but there is a way with %.0f ms\n%s", i, err, want, text)
			}
			if got := float64(route.Milliseconds); math.Abs(got-want) > 20 {
				t.Fatalf("map %d: %.0f ms, want %.0f ms\n%s", i, got, want, text)
			}
		}
	}
	if reachable < 300 || unreachable < 10 {
		t.Errorf("the random maps are not useful: %d reachable, %d unreachable", reachable, unreachable)
	}
}
