package server

import (
	"encoding/binary"
	"math"

	"route-planner/internal/network"
)

// The map is sent in square tiles, like on other web maps: zoom z has 2^z x 2^z tiles. A tile is a
// list of lines in 32-bit little-endian numbers: kind, number of points, x1, y1, x2, y2, ...
const (
	maxZoom  = 14   // The page enlarges these tiles if the user zooms in further
	tileSize = 4096 // Units of the coordinates in a tile
	margin   = 128  // Lines are a bit longer than the tile, so that no gaps are visible

	// Kinds of lines. Roads have the number of their class.
	riverKind = 100
	lakeKind  = 101
)

// lastClass returns the least important road class that a zoom shows.
func lastClass(zoom int) uint8 {
	switch {
	case zoom <= 7:
		return network.Trunk
	case zoom == 8:
		return network.Primary
	case zoom <= 11:
		return network.Secondary
	case zoom == 12:
		return network.Tertiary
	case zoom == 13:
		return network.Minor
	}
	return network.Service
}

type tiler struct {
	n     *network.Network
	major []uint32 // Segments of big roads, for small zooms
}

func newTiler(n *network.Network) tiler {
	t := tiler{n: n}
	for segment, class := range n.Class {
		if class <= network.Secondary {
			t.major = append(t.major, uint32(segment))
		}
	}
	return t
}

// projection turns coordinates into positions in one tile (Web Mercator).
type projection struct{ scale, x, y float64 }

func newProjection(zoom, x, y int) projection {
	return projection{math.Ldexp(tileSize, zoom), float64(x) * tileSize, float64(y) * tileSize}
}

func (p projection) apply(lat, lon int32) (x, y float64) {
	sin := math.Sin(float64(lat) / 1e7 * math.Pi / 180)
	return (float64(lon)/1e7+180)/360*p.scale - p.x, (0.5-math.Atanh(sin)/(2*math.Pi))*p.scale - p.y
}

// reverse returns the coordinates of a position in the tile.
func (p projection) reverse(x, y float64) (lat, lon int32) {
	angle := math.Atan(math.Sinh((0.5 - (y+p.y)/p.scale) * 2 * math.Pi))
	return int32(angle * 180 / math.Pi * 1e7), int32(((x+p.x)/p.scale*360 - 180) * 1e7)
}

func (t *tiler) tile(zoom, x, y int) []byte {
	n, p := t.n, newProjection(zoom, x, y)
	w := lineWriter{zoom: zoom, p: p}

	for i, kind := range n.WaterKind {
		first, last := n.WaterShape[i], n.WaterShape[i+1]
		if kind == network.Lake {
			w.area(lakeKind, n.WaterLat[first:last], n.WaterLon[first:last])
		} else {
			w.line(riverKind, n.WaterLat[first:last], n.WaterLon[first:last])
		}
	}

	last := lastClass(zoom)
	road := func(segment uint32) {
		if class := n.Class[segment]; class <= last {
			first, end := n.Shape[segment], n.Shape[segment+1]
			w.line(int32(class), n.Lat[first:end], n.Lon[first:end])
		}
	}
	if last <= network.Secondary {
		for _, segment := range t.major {
			road(segment)
		}
		return w.out
	}
	north, west := p.reverse(-margin, -margin)
	south, east := p.reverse(tileSize+margin, tileSize+margin)
	done := map[uint32]bool{}
	n.Near(south, west, north, east, func(segment uint32) {
		if !done[segment] {
			done[segment] = true
			road(segment)
		}
	})
	return w.out
}

type lineWriter struct {
	zoom  int
	p     projection
	out   []byte
	start int // Position of the current line in out, or -1
	count int
	x, y  float64 // Last point that was written
}

func (w *lineWriter) begin(kind int32) {
	w.start, w.count = len(w.out), 0
	w.number(kind)
	w.number(0)
}

func (w *lineWriter) number(v int32) { w.out = binary.LittleEndian.AppendUint32(w.out, uint32(v)) }

func (w *lineWriter) point(x, y float64) {
	w.number(int32(math.Round(x)))
	w.number(int32(math.Round(y)))
	w.count++
	w.x, w.y = x, y
}

func (w *lineWriter) finish(minimum int) {
	if w.count < minimum {
		w.out = w.out[:w.start]
		return
	}
	binary.LittleEndian.PutUint32(w.out[w.start+4:], uint32(w.count))
}

// isClose says whether a point can be left out because nobody would see the difference.
func (w *lineWriter) isClose(x, y float64) bool {
	const limit = 12 // Less than one pixel on the screen
	return w.zoom < maxZoom && math.Abs(x-w.x) < limit && math.Abs(y-w.y) < limit
}

// line writes the parts of a line that touch the tile.
func (w *lineWriter) line(kind int32, lat, lon []int32) {
	x1, y1 := w.p.apply(lat[0], lon[0])
	open := false
	for i := 1; i < len(lat); i++ {
		x2, y2 := w.p.apply(lat[i], lon[i])
		if max(x1, x2) < -margin || min(x1, x2) > tileSize+margin || max(y1, y2) < -margin || min(y1, y2) > tileSize+margin {
			if open {
				w.finish(2)
				open = false
			}
		} else {
			if !open {
				w.begin(kind)
				w.point(x1, y1)
				open = true
			}
			if i == len(lat)-1 && (x2 != w.x || y2 != w.y) || !w.isClose(x2, y2) {
				w.point(x2, y2)
			}
		}
		x1, y1 = x2, y2
	}
	if open {
		w.finish(2)
	}
}

// area writes a whole lake if a part of it could be in the tile and if it is big enough to see.
func (w *lineWriter) area(kind int32, lat, lon []int32) {
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	w.begin(kind)
	for i := range lat {
		x, y := w.p.apply(lat[i], lon[i])
		minX, maxX, minY, maxY = min(minX, x), max(maxX, x), min(minY, y), max(maxY, y)
		if i == 0 || !w.isClose(x, y) {
			w.point(x, y)
		}
	}
	if maxX < 0 || minX > tileSize || maxY < 0 || minY > tileSize || max(maxX-minX, maxY-minY) < 24 {
		w.count = 0
	}
	w.finish(3)
}
