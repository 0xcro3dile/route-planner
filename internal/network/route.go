package network

import (
	"errors"
	"math"
	"slices"
)

var ErrNoRoute = errors.New("there is no way for a car between these two points")

// Route is the fastest way between two points.
type Route struct {
	Centimeters  uint64
	Milliseconds uint64
	Lat, Lon     []int32
}

// Router searches routes with Dijkstra's algorithm. It can be used again, but not at the same time.
//
// The search does not walk over crossings but over edges, because the allowed turns depend on the
// road the car comes from. A state is 2*edge, or 2*edge+1 for roads that are only allowed at the end
// of the route. So a route can be: inside roads, normal roads, inside roads, but never inside roads
// in the middle.
type Router struct {
	n      *Network
	round  uint32
	seen   []uint32 // Round in which the state was reached
	cost   []uint32 // Milliseconds from the start to the end of the edge
	before []uint32 // State before this one
	queue  queue
}

func NewRouter(n *Network) *Router {
	states := 4 * len(n.Class)
	return &Router{n: n, seen: make([]uint32, states), cost: make([]uint32, states), before: make([]uint32, states)}
}

// Route finds the fastest route. If two routes are equally fast, it always takes the same one.
func (r *Router) Route(from, to Point) (Route, error) {
	n := r.n
	r.round++
	if r.round == 0 { // After 4 billion routes the numbers start again
		clear(r.seen)
		r.round = 1
	}
	r.queue = r.queue[:0]
	best, bestLast, bestEdge := uint64(math.MaxUint64), uint32(none), uint32(none)

	for edge := 2 * from.Segment; edge <= 2*from.Segment+1; edge++ {
		if !n.allowed(edge) {
			continue
		}
		start := r.position(edge, from)
		if from.Segment == to.Segment {
			if end := r.position(edge, to); end >= start && uint64(end-start) < best {
				best, bestEdge = uint64(end-start), edge
			}
		}
		r.reach(2*edge, n.time[edge&1][edge>>1]-start, none)
	}

	endInside := n.flags[to.Segment]&inside != 0
	for len(r.queue) > 0 {
		cost, state := r.queue.pop()
		if uint64(cost) >= best {
			break
		}
		if cost > r.cost[state] {
			continue // A faster way to this state was found later
		}
		edge, atEnd := state>>1, state&1 == 1
		isInside := n.flags[edge>>1]&inside != 0
		crossing := n.end(edge)
		for _, next := range n.exits[n.exitStart[crossing]:n.exitStart[crossing+1]] {
			nextState := 2 * next
			if n.flags[next>>1]&inside != 0 {
				if !isInside && !endInside {
					continue
				}
				if !isInside || atEnd {
					nextState++
				}
			} else if atEnd {
				continue
			}
			if !n.canTurn(edge, next) {
				continue
			}
			if next>>1 == to.Segment {
				if total := uint64(cost) + uint64(r.position(next, to)); total < best {
					best, bestLast, bestEdge = total, state, next
				}
			}
			r.reach(nextState, cost+n.time[next&1][next>>1], state)
		}
	}
	if bestEdge == none {
		return Route{}, ErrNoRoute
	}
	return r.collect(from, to, best, bestLast, bestEdge), nil
}

// position returns how many milliseconds of an edge lie before a point.
func (r *Router) position(edge uint32, p Point) uint32 {
	offset, length := uint64(p.Offset), uint64(r.n.length[edge>>1])
	if edge&1 == 1 {
		offset = length - offset
	}
	return uint32(uint64(r.n.time[edge&1][edge>>1]) * offset / length)
}

func (r *Router) reach(state, cost, before uint32) {
	if r.seen[state] == r.round && r.cost[state] <= cost {
		return
	}
	r.seen[state], r.cost[state], r.before[state] = r.round, cost, before
	r.queue.push(cost, state)
}

// collect puts the route together from its last edge back to the first one.
func (r *Router) collect(from, to Point, milliseconds uint64, last, lastEdge uint32) Route {
	edges := []uint32{lastEdge}
	for state := last; state != none; state = r.before[state] {
		edges = append(edges, state>>1)
	}
	slices.Reverse(edges)

	route := Route{Milliseconds: milliseconds}
	add := func(lat, lon int32) {
		if k := len(route.Lat); k > 0 && route.Lat[k-1] == lat && route.Lon[k-1] == lon {
			return
		}
		route.Lat, route.Lon = append(route.Lat, lat), append(route.Lon, lon)
	}
	for i, edge := range edges {
		length := r.n.length[edge>>1]
		start, end := uint32(0), length // Used part of the segment, seen in the direction of the edge
		if i == 0 {
			if start = from.Offset; edge&1 == 1 {
				start = length - start
			}
			add(from.Lat, from.Lon)
		}
		if i == len(edges)-1 {
			if end = to.Offset; edge&1 == 1 {
				end = length - end
			}
		}
		route.Centimeters += uint64(end - start)
		r.addShape(edge, start, end, add)
	}
	add(to.Lat, to.Lon)
	return route
}

// addShape adds the points of an edge that lie between start and end.
func (r *Router) addShape(edge, start, end uint32, add func(lat, lon int32)) {
	n := r.n
	first, last := n.Shape[edge>>1], n.Shape[edge>>1+1]
	total := 0.0
	for i := first; i+1 < last; i++ {
		total += meters(n.Lat[i], n.Lon[i], n.Lat[i+1], n.Lon[i+1])
	}
	scale := 0.0
	if total > 0 {
		scale = float64(n.length[edge>>1]) / total
	}
	position := 0.0
	for k := uint32(0); k < last-first; k++ {
		i := first + k
		if edge&1 == 1 {
			i = last - 1 - k
		}
		if k > 0 {
			before := i - 1
			if edge&1 == 1 {
				before = i + 1
			}
			position += scale * meters(n.Lat[before], n.Lon[before], n.Lat[i], n.Lon[i])
		}
		if p := math.Round(position); p >= float64(start) && p <= float64(end) {
			add(n.Lat[i], n.Lon[i])
		}
	}
}

// queue returns the smallest number first (a binary heap). An entry is cost<<32 | state, so entries
// with the same cost always come in the same order.
type queue []uint64

func (q *queue) push(cost, state uint32) {
	h := append(*q, 0)
	entry := uint64(cost)<<32 | uint64(state)
	i := len(h) - 1
	for i > 0 {
		parent := (i - 1) / 2
		if h[parent] <= entry {
			break
		}
		h[i] = h[parent]
		i = parent
	}
	h[i] = entry
	*q = h
}

func (q *queue) pop() (cost, state uint32) {
	h := *q
	top, entry := h[0], h[len(h)-1]
	h = h[:len(h)-1]
	for i := 0; len(h) > 0; {
		child := 2*i + 1
		if child+1 < len(h) && h[child+1] < h[child] {
			child++
		}
		if child >= len(h) || h[child] >= entry {
			h[i] = entry
			break
		}
		h[i] = h[child]
		i = child
	}
	*q = h
	return uint32(top >> 32), uint32(top)
}
