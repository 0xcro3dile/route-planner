package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"route-planner/internal/osm"
	"route-planner/internal/osm/osmtest"
)

const town = `
node 1 49.140 9.210
node 2 49.140 9.220
node 3 49.145 9.220
node 4 49.300 9.500
node 5 49.300 9.510
way 1 1,2 highway=primary maxspeed=50
way 2 2,3 highway=residential oneway=yes
way 3 4,5 highway=primary
relation 1 way:1:from node:2:via way:2:to type=restriction restriction=no_left_turn
`

func TestImportAndRoute(t *testing.T) {
	source, target := osmtest.Write(t, town), filepath.Join(t.TempDir(), "town.network")
	var out bytes.Buffer
	if err := run([]string{"import", source, "--out", target}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Road pieces:        3\n") || !strings.Contains(out.String(), "1 used") {
		t.Errorf("import says:\n%s", out.String())
	}
	out.Reset()
	if err := run([]string{"route", target, "49.14,9.212", "49.14,9.218"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Distance: 0.44 km\nTime:     32s\n") {
		t.Errorf("route says:\n%s", out.String())
	}

	// The start is in a one-way street without a way out, so the route begins at the next road
	out.Reset()
	if err := run([]string{"route", target, "49.142,9.22", "49.14,9.212"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "The route starts 222 m from your point.\n") {
		t.Errorf("route says:\n%s", out.String())
	}

	// Only the first road is in this area
	out.Reset()
	if err := run([]string{"import", "--bbox", "9.20,49.13,9.215,49.141", "--out", target, source}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Road pieces:        1\n") {
		t.Errorf("import with --bbox says:\n%s", out.String())
	}
}

func TestProblemsHaveAClearMessage(t *testing.T) {
	folder := t.TempDir()
	source, target := osmtest.Write(t, town), filepath.Join(folder, "town.network")
	other := filepath.Join(folder, "text.txt")
	if err := os.WriteFile(other, []byte("This is not a map."), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"import", "--out", target, source}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ args, want string }{
		{"", "wrong usage"},
		{"fly", "wrong usage"},
		{"import", "wrong usage"},
		{"import --fast " + source, "wrong usage"},
		{"import " + folder + "/none.osm.pbf", "no such file"},
		{"import --out " + target + " " + other, "not"},
		{"import --out " + target + " --bbox 1,2,3 " + source, "four numbers"},
		{"import --out " + target + " --bbox 9.3,49.1,9.2,49.2 " + source, "west must be smaller"},
		{"import --out " + target + " --bbox 9.2,49.1,9.3,99 " + source, "not a possible number"},
		{"import --out " + target + " --bbox 1,1,2,2 " + source, "no roads"},
		{"serve " + folder + "/none.network", "route-planner import"},
		{"serve " + other, "network"},
		{"route " + target + " 49.14 49.14,9.218", "not a point"},
		{"route " + target + " 49.14,9.212 50,10", "no road for cars near 50,10"},
		{"route " + target + " 49.3,9.505 49.14,9.212", "no way for a car"},
	} {
		err := run(strings.Fields(test.args), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: got %v, want a message with %q", test.args, err, test.want)
		}
		if errors.Is(err, errUsage) != (test.want == "wrong usage") {
			t.Errorf("%q: %v", test.args, err)
		}
	}
}

func TestParseBox(t *testing.T) {
	got, err := parseBox("9.10, 49.08,9.35,49.21")
	want := osm.Box{MinLon: 91000000, MinLat: 490800000, MaxLon: 93500000, MaxLat: 492100000}
	if err != nil || *got != want {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err := parseBox(""); got != nil || err != nil {
		t.Errorf("without a box: %v, %v", got, err)
	}
	for _, text := range []string{"NaN,1,2,3", "1,2,Inf,3", "1,1,1,2", "a,b,c,d"} {
		if _, err := parseBox(text); err == nil {
			t.Errorf("%q was accepted", text)
		}
	}
}
