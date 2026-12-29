// Package network builds, saves and searches a road network for cars.
package network

import (
	"math"
	"sort"

	"route-planner/internal/osm"
)

// Network is a road network. It consists of segments: pieces of road between two crossings.
// Every segment i has two edges: 2*i goes forwards and 2*i+1 backwards.
type Network struct {
	Box       osm.Box
	Timestamp int64 // Date of the map data in Unix seconds, or 0

	// One entry for every segment
	from, to []uint32    // Crossings at the ends
	length   []uint32    // Centimeters
	time     [2][]uint32 // Milliseconds forwards and backwards, 0 = not allowed
	flags    []uint8
	Class    []uint8

	// The points of segment i are Lat[Shape[i]:Shape[i+1]], in units of 0.0000001 degrees
	Shape    []uint32
	Lat, Lon []int32

	// The edges that leave crossing i are exits[exitStart[i]:exitStart[i+1]]
	exitStart, exits []uint32
	banned           []uint64 // Turns that are not allowed: from edge<<32 | to edge, sorted

	// Lakes and rivers for the map, like the segments
	WaterKind          []uint8
	WaterShape         []uint32
	WaterLat, WaterLon []int32
	Places             []Place

	cells grid
}

// Place is the name of a town or village on the map.
type Place struct {
	Name       string
	Rank       uint8 // 0 = city, higher numbers are less important
	Population uint32
	Lat, Lon   int32
}

const (
	River uint8 = iota
	Lake
)

// Flags of a segment. The flags with two values are for the forward and the backward edge.
const (
	inside     uint8 = 1      // Only for the start and the end of a route
	turnsBack0 uint8 = 1 << 1 // At the end of the edge there is no other exit
	turnsBack1 uint8 = 1 << 2
	hasBanned0 uint8 = 1 << 3 // Some turns at the end of the edge are not allowed
	hasBanned1 uint8 = 1 << 4
	noEntry    uint8 = 1 << 5 // Small piece that no car can reach from the rest of the network
	noExit     uint8 = 1 << 6 // Small piece from which no car can reach the rest of the network
)

func (n *Network) allowed(edge uint32) bool { return n.time[edge&1][edge>>1] > 0 }

// end returns the crossing where an edge arrives.
func (n *Network) end(edge uint32) uint32 {
	if edge&1 == 0 {
		return n.to[edge>>1]
	}
	return n.from[edge>>1]
}

// canTurn says whether a car can go from one edge to the next one. Both must meet in a crossing.
func (n *Network) canTurn(from, to uint32) bool {
	flags := n.flags[from>>1] >> (from & 1)
	if to == from^1 && flags&turnsBack0 == 0 {
		return false
	}
	return flags&hasBanned0 == 0 || !n.isBanned(uint64(from)<<32|uint64(to))
}

func (n *Network) isBanned(turn uint64) bool {
	i := sort.Search(len(n.banned), func(i int) bool { return n.banned[i] >= turn })
	return i < len(n.banned) && n.banned[i] == turn
}

// Segments returns the number of road pieces.
func (n *Network) Segments() int { return len(n.Class) }

const radian = math.Pi / 180

// metersPerDegree returns the size of one degree on the WGS84 ellipsoid.
func metersPerDegree(lat float64) (north, east float64) {
	const a, e2 = 6378137.0, 0.00669437999014
	sin, cos := math.Sincos(lat * radian)
	w := 1 - e2*sin*sin
	return radian * a * (1 - e2) / (w * math.Sqrt(w)), radian * a * cos / math.Sqrt(w)
}

// meters returns the distance between two points that are not far from each other.
func meters(lat1, lon1, lat2, lon2 int32) float64 {
	north, east := metersPerDegree((float64(lat1) + float64(lat2)) / 2e7)
	y, x := (float64(lat2)-float64(lat1))/1e7*north, (float64(lon2)-float64(lon1))/1e7*east
	return math.Sqrt(x*x + y*y)
}
