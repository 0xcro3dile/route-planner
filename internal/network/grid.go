package network

import "math"

// grid finds the roads near a point. Every cell knows the segments that touch it.
type grid struct {
	minLat, minLon int32
	rows, columns  int
	start, list    []uint32 // The segments of cell i are list[start[i]:start[i+1]]
}

const cellSize = 50000 // 0.005 degrees, about 500 m

func newGrid(n *Network) grid {
	if len(n.Lat) == 0 {
		return grid{}
	}
	maxLat, maxLon := n.Lat[0], n.Lon[0]
	g := grid{minLat: maxLat, minLon: maxLon}
	for i := range n.Lat {
		g.minLat, maxLat = min(g.minLat, n.Lat[i]), max(maxLat, n.Lat[i])
		g.minLon, maxLon = min(g.minLon, n.Lon[i]), max(maxLon, n.Lon[i])
	}
	g.rows, g.columns = g.row(maxLat)+1, g.column(maxLon)+1
	g.start = make([]uint32, g.rows*g.columns+1)
	last := make([]uint32, g.rows*g.columns)
	forCells := func(use func(cell int, segment uint32)) {
		clear(last)
		for segment := range n.Class {
			for i := n.Shape[segment] + 1; i < n.Shape[segment+1]; i++ {
				row1, row2 := g.row(min(n.Lat[i-1], n.Lat[i])), g.row(max(n.Lat[i-1], n.Lat[i]))
				column1, column2 := g.column(min(n.Lon[i-1], n.Lon[i])), g.column(max(n.Lon[i-1], n.Lon[i]))
				for row := row1; row <= row2; row++ {
					for column := column1; column <= column2; column++ {
						if cell := row*g.columns + column; last[cell] != uint32(segment)+1 {
							last[cell] = uint32(segment) + 1
							use(cell, uint32(segment))
						}
					}
				}
			}
		}
	}
	forCells(func(cell int, _ uint32) { g.start[cell+1]++ })
	for i := 1; i < len(g.start); i++ {
		g.start[i] += g.start[i-1]
	}
	g.list = make([]uint32, g.start[len(g.start)-1])
	next := append([]uint32{}, g.start...)
	forCells(func(cell int, segment uint32) {
		g.list[next[cell]] = segment
		next[cell]++
	})
	return g
}

func (g *grid) row(lat int32) int {
	return int(math.Floor((float64(lat) - float64(g.minLat)) / cellSize))
}
func (g *grid) column(lon int32) int {
	return int(math.Floor((float64(lon) - float64(g.minLon)) / cellSize))
}

func (g *grid) cell(row, column int) []uint32 {
	if row < 0 || row >= g.rows || column < 0 || column >= g.columns {
		return nil
	}
	i := row*g.columns + column
	return g.list[g.start[i]:g.start[i+1]]
}

// Near calls use for all segments that touch the cells of a box. A segment can come more than once.
func (n *Network) Near(minLat, minLon, maxLat, maxLon int32, use func(segment uint32)) {
	g := &n.cells
	for row := max(0, g.row(minLat)); row <= min(g.rows-1, g.row(maxLat)); row++ {
		for column := max(0, g.column(minLon)); column <= min(g.columns-1, g.column(maxLon)); column++ {
			for _, segment := range g.cell(row, column) {
				use(segment)
			}
		}
	}
}

// Point is a position on a road.
type Point struct {
	Segment  uint32
	Offset   uint32 // Centimeters from the beginning of the segment
	Lat, Lon int32
	Meters   float64 // Distance to the point that was asked for
}

// Nearest finds the closest road that is not farther away than limit meters.
func (n *Network) Nearest(lat, lon int32, limit float64) (Point, bool) {
	return n.nearest(lat, lon, limit, 0)
}

// NearestStart finds the closest road from which a car can drive away. It skips small pieces without a
// way out, like a yard behind a track for tractors, as long as there is another road within the limit.
func (n *Network) NearestStart(lat, lon int32, limit float64) (Point, bool) {
	if p, ok := n.nearest(lat, lon, limit, noExit); ok {
		return p, true
	}
	return n.Nearest(lat, lon, limit)
}

// NearestEnd finds the closest road that a car can reach, in the same way.
func (n *Network) NearestEnd(lat, lon int32, limit float64) (Point, bool) {
	if p, ok := n.nearest(lat, lon, limit, noEntry); ok {
		return p, true
	}
	return n.Nearest(lat, lon, limit)
}

// nearest finds the closest road without one of the flags in skip.
func (n *Network) nearest(lat, lon int32, limit float64, skip uint8) (Point, bool) {
	north, east := metersPerDegree(float64(lat) / 1e7)
	cellMeters := min(north, east) * cellSize / 1e7
	row, column := n.cells.row(lat), n.cells.column(lon)
	// Near the poles the cells are so narrow that the search below would not end
	if rows := int(limit/(north*cellSize/1e7)) + 1; row < -rows || row >= n.cells.rows+rows {
		return Point{}, false
	}
	best, found := Point{Meters: limit}, false
	look := func(row, column int) {
		for _, segment := range n.cells.cell(row, column) {
			if n.flags[segment]&skip != 0 {
				continue
			}
			if p, ok := n.closest(segment, lat, lon, north, east, best, found); ok {
				best, found = p, true
			}
		}
	}
	// Look at the cell of the point first, then at the ring around it, and so on
	for ring := 0; float64(ring-1)*cellMeters <= best.Meters; ring++ {
		for i := -ring; i <= ring; i++ {
			look(row-ring, column+i)
			if ring > 0 {
				look(row+ring, column+i)
			}
			if i > -ring && i < ring {
				look(row+i, column-ring)
				look(row+i, column+ring)
			}
		}
	}
	return best, found
}

// closest returns the closest point of a segment if it is better than the best point so far.
func (n *Network) closest(segment uint32, lat, lon int32, north, east float64, best Point, found bool) (Point, bool) {
	first, last := n.Shape[segment], n.Shape[segment+1]
	better := false
	piece, part := first, 0.0
	for i := first; i+1 < last; i++ {
		x1, y1 := (float64(n.Lon[i])-float64(lon))/1e7*east, (float64(n.Lat[i])-float64(lat))/1e7*north
		x2, y2 := (float64(n.Lon[i+1])-float64(lon))/1e7*east, (float64(n.Lat[i+1])-float64(lat))/1e7*north
		dx, dy := x2-x1, y2-y1
		t := 0.0
		if square := dx*dx + dy*dy; square > 0 {
			t = min(1, max(0, -(x1*dx+y1*dy)/square))
		}
		x, y := x1+t*dx, y1+t*dy
		distance := math.Sqrt(x*x + y*y)
		if distance < best.Meters || distance == best.Meters && (!found || segment < best.Segment) {
			best.Meters, better, found = distance, true, true
			best.Segment = segment
			piece, part = i, t
		}
	}
	if !better {
		return best, false
	}
	best.Lat = n.Lat[piece] + int32(math.Round(part*(float64(n.Lat[piece+1])-float64(n.Lat[piece]))))
	best.Lon = n.Lon[piece] + int32(math.Round(part*(float64(n.Lon[piece+1])-float64(n.Lon[piece]))))
	before, total := 0.0, 0.0
	for i := first; i+1 < last; i++ {
		d := meters(n.Lat[i], n.Lon[i], n.Lat[i+1], n.Lon[i+1])
		total += d
		if i < piece {
			before += d
		} else if i == piece {
			before += part * d
		}
	}
	best.Offset = 0
	if total > 0 {
		best.Offset = min(n.length[segment], uint32(math.Round(before/total*float64(n.length[segment]))))
	}
	return best, true
}
