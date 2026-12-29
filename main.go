// Route-planner is an offline map and route planner for cars.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"route-planner/internal/network"
	"route-planner/internal/osm"
	"route-planner/internal/server"
)

const usage = `Offline map and route planner for cars

  route-planner import [--bbox west,south,east,north] [--out map.network] map.osm.pbf
        Reads a map file and saves the road network.
        --bbox uses only an area, for example 9.10,49.08,9.35,49.21 for Heilbronn.

  route-planner serve [--addr 127.0.0.1:8080] [map.network]
        Starts the map page.

  route-planner route map.network 49.1427,9.2205 48.7758,9.1829
        Finds a route between two points (latitude,longitude).

  route-planner count map.osm.pbf
        Counts what is in a map file.
`

const defaultNetwork = "map.network"

func main() {
	err := run(os.Args[1:], os.Stdout)
	if errors.Is(err, errUsage) {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("wrong usage")

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch args[0] {
	case "import":
		box := flags.String("bbox", "", "")
		target := flags.String("out", defaultNetwork, "")
		files, err := parse(flags, args[1:])
		if err != nil || len(files) != 1 {
			return errUsage
		}
		return importMap(out, files[0], *target, *box)
	case "serve":
		address := flags.String("addr", "127.0.0.1:8080", "")
		files, err := parse(flags, args[1:])
		if err != nil || len(files) > 1 {
			return errUsage
		}
		return serve(out, append(files, defaultNetwork)[0], *address)
	case "route":
		files, err := parse(flags, args[1:])
		if err != nil || len(files) != 3 {
			return errUsage
		}
		return route(out, files[0], files[1:])
	case "count":
		files, err := parse(flags, args[1:])
		if err != nil || len(files) != 1 {
			return errUsage
		}
		return count(out, files[0])
	}
	return errUsage
}

// parse allows options before and after the file names.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var files []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return files, nil
		}
		files, args = append(files, flags.Arg(0)), flags.Args()[1:]
	}
}

func parseBox(text string) (*osm.Box, error) {
	if text == "" {
		return nil, nil
	}
	parts := strings.Split(text, ",")
	if len(parts) != 4 {
		return nil, fmt.Errorf("--bbox needs four numbers: west,south,east,north")
	}
	var v [4]int32
	for i, part := range parts {
		number, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if limit := []float64{180, 90, 180, 90}[i]; err != nil || !(number >= -limit && number <= limit) {
			return nil, fmt.Errorf("--bbox: %q is not a possible number here. The order is west,south,east,north", part)
		}
		v[i] = int32(math.Round(number * 1e7))
	}
	box := &osm.Box{MinLon: v[0], MinLat: v[1], MaxLon: v[2], MaxLat: v[3]}
	if box.MinLon >= box.MaxLon || box.MinLat >= box.MaxLat {
		return nil, errors.New("--bbox: west must be smaller than east and south smaller than north")
	}
	return box, nil
}

func importMap(out io.Writer, source, target, area string) error {
	start := time.Now()
	box, err := parseBox(area)
	if err != nil {
		return err
	}
	file, err := osm.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	n, report, err := network.Build(file, box)
	if err != nil {
		return err
	}
	if n.Segments() == 0 {
		return errors.New("there are no roads for cars in this area")
	}
	if err := n.Save(target); err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	r := report.Restrictions
	fmt.Fprintf(out, "Road pieces:        %d\n", n.Segments())
	fmt.Fprintf(out, "Turn restrictions:  %d used\n", r.Used)
	fmt.Fprintf(out, "                    %d not used, they go over a whole road\n", r.OverRoads)
	fmt.Fprintf(out, "                    %d not used, they depend on the time\n", r.WithTimes)
	fmt.Fprintf(out, "                    %d not used, they are incomplete or their roads are not in the network\n", r.NotUsable)
	fmt.Fprintf(out, "Saved in %s (%.1f MB) after %.1f s\n", target, float64(info.Size())/1e6, time.Since(start).Seconds())
	return nil
}

func load(path string) (*network.Network, error) {
	n, err := network.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s does not exist. Make it with: route-planner import map.osm.pbf", path)
	}
	return n, err
}

func serve(out io.Writer, path, address string) error {
	start := time.Now()
	n, err := load(path)
	if err != nil {
		return err
	}
	s := &http.Server{Handler: server.New(n), ReadHeaderTimeout: 5 * time.Second}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Network loaded in %.2f s. Open http://%s in the browser, stop with Ctrl+C.\n", time.Since(start).Seconds(), listener.Addr())
	return s.Serve(listener)
}

func route(out io.Writer, path string, texts []string) error {
	n, err := load(path)
	if err != nil {
		return err
	}
	var points [2]network.Point
	for i, text := range texts {
		lat, lon, ok := server.ParsePoint(text)
		if !ok {
			return fmt.Errorf("%q is not a point. Write latitude,longitude, for example 49.1427,9.2205", text)
		}
		nearest := []func(lat, lon int32, limit float64) (network.Point, bool){n.NearestStart, n.NearestEnd}[i]
		if points[i], ok = nearest(lat, lon, server.MaxMeters); !ok {
			return fmt.Errorf("there is no road for cars near %s", text)
		}
	}
	router := network.NewRouter(n)
	start := time.Now()
	r, err := router.Route(points[0], points[1])
	if err != nil {
		return err
	}
	took := time.Since(start)
	fmt.Fprintf(out, "Distance: %.2f km\n", float64(r.Centimeters)/1e5)
	fmt.Fprintf(out, "Time:     %s\n", (time.Duration(r.Milliseconds) * time.Millisecond).Round(time.Second))
	for i, word := range []string{"starts", "ends"} {
		if points[i].Meters >= 100 {
			fmt.Fprintf(out, "The route %s %.0f m from your point.\n", word, points[i].Meters)
		}
	}
	fmt.Fprintf(out, "Search:   %.1f ms\n", float64(took.Microseconds())/1000)
	return nil
}

func count(out io.Writer, path string) error {
	file, err := osm.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	c, err := osm.Count(file)
	if err != nil {
		return err
	}
	for _, line := range []struct {
		name  string
		value int64
	}{
		{"nodes", c.Nodes}, {"ways", c.Ways}, {"relations", c.Relations},
		{"tags", c.Tags}, {"tag_bytes", c.TagBytes}, {"refs", c.Refs}, {"members", c.Members},
		{"id_sum", c.IDSum}, {"ref_sum", c.RefSum}, {"member_sum", c.MemberSum},
		{"lat_sum", c.LatSum}, {"lon_sum", c.LonSum},
	} {
		fmt.Fprintln(out, line.name, line.value)
	}
	return nil
}
