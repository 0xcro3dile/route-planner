package network

import (
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"route-planner/internal/osm"
)

// Report says what is in the network.
type Report struct {
	Roads        int // Ways in the map that cars can use
	Restrictions Restrictions
}

// Restrictions counts the turn restrictions of the map.
type Restrictions struct {
	Used      int
	OverRoads int // Go over a whole road, not only over one crossing
	WithTimes int // Only valid at some times
	NotUsable int // Incomplete or unclear, or the roads are not in the network
}

// rawRoad is a way of the map with its list of nodes.
type rawRoad struct {
	road
	id          int64
	first, last int // Position in the list of nodes
}

type rawWater struct {
	kind        uint8
	first, last int
}

type rawRestriction struct {
	from, to []int64 // Ways
	via      int64   // Node
	only     bool
}

// raw holds the parts of the map that are important for the network.
type raw struct {
	roads        []rawRoad
	roadNodes    []int64
	water        []rawWater
	waterNodes   []int64
	restrictions []rawRestriction
	counts       Restrictions
}

// Build makes a network from a map. With a box, only roads that touch the box are used.
func Build(file *osm.File, box *osm.Box) (*Network, Report, error) {
	var all raw
	err := osm.Scan(file, osm.Ways|osm.Relations, collectRaw, func(part raw) {
		for _, r := range part.roads {
			r.first += len(all.roadNodes)
			r.last += len(all.roadNodes)
			all.roads = append(all.roads, r)
		}
		for _, w := range part.water {
			w.first += len(all.waterNodes)
			w.last += len(all.waterNodes)
			all.water = append(all.water, w)
		}
		all.roadNodes = append(all.roadNodes, part.roadNodes...)
		all.waterNodes = append(all.waterNodes, part.waterNodes...)
		all.restrictions = append(all.restrictions, part.restrictions...)
		all.counts.OverRoads += part.counts.OverRoads
		all.counts.WithTimes += part.counts.WithTimes
		all.counts.NotUsable += part.counts.NotUsable
	})
	if err != nil {
		return nil, Report{}, err
	}
	b := builder{
		Network:  &Network{Box: file.Box, Timestamp: file.Timestamp, Shape: []uint32{0}, WaterShape: []uint32{0}},
		raw:      all,
		box:      box,
		segments: map[int64][]uint32{},
	}
	if box != nil {
		b.Box = *box
	}
	if err := b.readNodes(file); err != nil {
		return nil, Report{}, err
	}
	b.addSegments()
	b.addExits()
	b.addRestrictions()
	b.markInside()
	b.addWater()
	b.fixBox()
	b.cells = newGrid(b.Network)
	return b.Network, Report{Roads: len(b.roads), Restrictions: b.counts}, nil
}

func collectRaw(block *osm.Block) raw {
	var r raw
	for _, way := range block.Ways {
		if road, ok := carRoad(way.Tags); ok {
			first := len(r.roadNodes)
			r.roadNodes = append(r.roadNodes, way.Refs...)
			r.roads = append(r.roads, rawRoad{road, way.ID, first, len(r.roadNodes)})
			continue
		}
		kind := River
		switch closedLine := len(way.Refs) > 3 && way.Refs[0] == way.Refs[len(way.Refs)-1]; {
		case closedLine && way.Tags.Get("natural") == "water":
			kind = Lake
		case way.Tags.Get("waterway") == "river" || way.Tags.Get("waterway") == "canal":
		default:
			continue
		}
		first := len(r.waterNodes)
		r.waterNodes = append(r.waterNodes, way.Refs...)
		r.water = append(r.water, rawWater{kind, first, len(r.waterNodes)})
	}
	for _, relation := range block.Relations {
		if relation.Tags.Get("type") == "restriction" {
			r.addRestriction(relation)
		}
	}
	return r
}

func (r *raw) addRestriction(relation osm.Relation) {
	kind, hasTimes := "", false
	for _, key := range []string{"restriction:motorcar", "restriction:motor_vehicle", "restriction"} {
		if kind = relation.Tags.Get(key); kind != "" {
			break
		}
		hasTimes = hasTimes || relation.Tags.Get(key+":conditional") != ""
	}
	if kind == "" {
		if hasTimes {
			r.counts.WithTimes++
		}
		return // Not for cars
	}
	for _, except := range strings.Split(relation.Tags.Get("except"), ";") {
		if except = strings.TrimSpace(except); except == "motorcar" || except == "motor_vehicle" || except == "vehicle" {
			return
		}
	}
	result := rawRestriction{only: strings.HasPrefix(kind, "only_")}
	viaNodes, viaWays := 0, 0
	for _, member := range relation.Members {
		switch {
		case member.Role == "from" && member.Kind == osm.Ways:
			result.from = append(result.from, member.ID)
		case member.Role == "to" && member.Kind == osm.Ways:
			result.to = append(result.to, member.ID)
		case member.Role == "via" && member.Kind == osm.Nodes:
			viaNodes++
			result.via = member.ID
		case member.Role == "via" && member.Kind == osm.Ways:
			viaWays++
		}
	}
	isKnown := result.only || strings.HasPrefix(kind, "no_")
	switch {
	case viaWays > 0:
		r.counts.OverRoads++
	case !isKnown || viaNodes != 1 || len(result.from) == 0 || len(result.to) == 0 || result.only && len(result.to) > 1:
		r.counts.NotUsable++
	default:
		r.restrictions = append(r.restrictions, result)
	}
}

type builder struct {
	*Network
	raw
	box *osm.Box

	ids       []int64  // IDs of all nodes that are used, sorted. The position in this list is the number of a node.
	lat, lon  []int32  // Position of a node, lat is noPoint if the map does not have it
	blocked   []bool   // A barrier stands on the node
	crossing  []uint32 // Number of the crossing at a node, or none
	crossings uint32

	segments map[int64][]uint32 // Segments of the ways that have turn restrictions, empty if all are cut away
}

const (
	noPoint = math.MinInt32
	none    = math.MaxUint32
)

type nodeResult struct {
	number   []uint32
	lat, lon []int32
	blocked  []uint32
	places   []Place
}

// readNodes finds the coordinates of all nodes that are part of a road or of water.
func (b *builder) readNodes(file *osm.File) error {
	b.ids = make([]int64, 0, len(b.roadNodes)+len(b.waterNodes))
	b.ids = append(append(b.ids, b.roadNodes...), b.waterNodes...)
	slices.Sort(b.ids)
	b.ids = slices.Compact(b.ids)
	b.lat, b.lon = make([]int32, len(b.ids)), make([]int32, len(b.ids))
	b.blocked = make([]bool, len(b.ids))
	for i := range b.lat {
		b.lat[i] = noPoint
	}
	work := func(block *osm.Block) nodeResult {
		var r nodeResult
		next := 0
		for _, node := range block.Nodes {
			// Nodes are normally sorted, so the next one is close
			if next >= len(b.ids) || b.ids[next] > node.ID || next+32 < len(b.ids) && b.ids[next+32] < node.ID {
				next, _ = slices.BinarySearch(b.ids, node.ID)
			}
			for next < len(b.ids) && b.ids[next] < node.ID {
				next++
			}
			if next < len(b.ids) && b.ids[next] == node.ID {
				r.number = append(r.number, uint32(next))
				r.lat = append(r.lat, node.Lat)
				r.lon = append(r.lon, node.Lon)
				if isBlocked(node.Tags) {
					r.blocked = append(r.blocked, uint32(next))
				}
			}
			if place, ok := placeOf(node); ok && (b.box == nil || b.box.Contains(node.Lat, node.Lon)) {
				r.places = append(r.places, place)
			}
		}
		return r
	}
	return osm.Scan(file, osm.Nodes, work, func(r nodeResult) {
		for i, number := range r.number {
			b.lat[number], b.lon[number] = r.lat[i], r.lon[i]
		}
		for _, number := range r.blocked {
			b.blocked[number] = true
		}
		b.Places = append(b.Places, r.places...)
	})
}

var placeRanks = map[string]uint8{"city": 0, "town": 1, "village": 2, "suburb": 3, "hamlet": 4}

func placeOf(node osm.Node) (Place, bool) {
	if node.Tags.Len() == 0 {
		return Place{}, false
	}
	rank, ok := placeRanks[node.Tags.Get("place")]
	name := node.Tags.Get("name")
	if !ok || name == "" {
		return Place{}, false
	}
	population, _ := strconv.ParseUint(node.Tags.Get("population"), 10, 32)
	return Place{name, rank, uint32(population), node.Lat, node.Lon}, true
}

// numbers replaces node IDs by their position in b.ids.
func (b *builder) numbers(ids []int64) []uint32 {
	result := make([]uint32, len(ids))
	var running sync.WaitGroup
	part := len(ids)/runtime.GOMAXPROCS(0) + 1
	for start := 0; start < len(ids); start += part {
		running.Add(1)
		go func(start, end int) {
			defer running.Done()
			for i := start; i < end; i++ {
				number, _ := slices.BinarySearch(b.ids, ids[i])
				result[i] = uint32(number)
			}
		}(start, min(start+part, len(ids)))
	}
	running.Wait()
	return result
}

// pieces cuts a line where a node is missing or where it is outside of the box. A piece keeps the
// first node outside, so that roads still meet there. It never jumps over a part that was cut out.
func (b *builder) pieces(line []uint32, use func([]uint32)) {
	first, end := 0, 1
	for ; end < len(line); end++ {
		if !b.isVisible(line[end-1], line[end]) {
			if end-first > 1 {
				use(line[first:end])
			}
			first = end
		}
	}
	if end-first > 1 {
		use(line[first:end])
	}
}

func (b *builder) isVisible(p, q uint32) bool {
	if b.lat[p] == noPoint || b.lat[q] == noPoint {
		return false
	}
	return b.box == nil || touches(*b.box, b.lat[p], b.lon[p], b.lat[q], b.lon[q])
}

// touches says whether a line goes through a box.
func touches(box osm.Box, lat1, lon1, lat2, lon2 int32) bool {
	if box.Contains(lat1, lon1) || box.Contains(lat2, lon2) {
		return true
	}
	if max(lat1, lat2) < box.MinLat || min(lat1, lat2) > box.MaxLat || max(lon1, lon2) < box.MinLon || min(lon1, lon2) > box.MaxLon {
		return false
	}
	left, right := false, false // On which sides of the line are the corners of the box?
	for _, lat := range []int32{box.MinLat, box.MaxLat} {
		for _, lon := range []int32{box.MinLon, box.MaxLon} {
			side := (float64(lat2)-float64(lat1))*(float64(lon)-float64(lon1)) - (float64(lon2)-float64(lon1))*(float64(lat)-float64(lat1))
			left, right = left || side <= 0, right || side >= 0
		}
	}
	return left && right
}

// addSegments cuts the roads at all crossings.
func (b *builder) addSegments() {
	numbers := b.numbers(b.roadNodes)
	b.roadNodes = nil
	forPieces := func(use func(*rawRoad, []uint32)) {
		for i := range b.roads {
			r := &b.roads[i]
			line := slices.Compact(numbers[r.first:r.last])
			b.pieces(line, func(piece []uint32) { use(r, piece) })
		}
	}

	// A node is a crossing if two roads use it or if a road ends there
	uses := make([]uint8, len(b.ids))
	count := func(node uint32, n uint8) { uses[node] = min(uses[node]+n, 2) }
	segments, points := 0, 0
	forPieces(func(_ *rawRoad, piece []uint32) {
		count(piece[0], 2)
		count(piece[len(piece)-1], 2)
		for _, node := range piece[1 : len(piece)-1] {
			count(node, 1)
		}
	})
	forPieces(func(_ *rawRoad, piece []uint32) {
		segments++
		points += len(piece)
		for _, node := range piece[1 : len(piece)-1] {
			if uses[node] > 1 || b.blocked[node] {
				segments++
				points++
			}
		}
	})
	for _, list := range []*[]uint32{&b.from, &b.to, &b.length, &b.time[0], &b.time[1]} {
		*list = make([]uint32, 0, segments)
	}
	b.flags, b.Class = make([]uint8, 0, segments), make([]uint8, 0, segments)
	b.Shape = append(make([]uint32, 0, segments+1), 0)
	b.Lat, b.Lon = make([]int32, 0, points), make([]int32, 0, points)

	b.crossing = make([]uint32, len(b.ids))
	for i := range b.crossing {
		b.crossing[i] = none
	}
	restricted := map[int64]bool{}
	for _, r := range b.restrictions {
		for _, way := range append(slices.Clone(r.from), r.to...) {
			restricted[way] = true
		}
	}
	for _, r := range b.roads {
		if restricted[r.id] {
			b.segments[r.id] = nil
		}
	}
	forPieces(func(r *rawRoad, piece []uint32) {
		first := 0
		for i := 1; i < len(piece); i++ {
			if i == len(piece)-1 || uses[piece[i]] > 1 || b.blocked[piece[i]] {
				if restricted[r.id] {
					b.segments[r.id] = append(b.segments[r.id], uint32(len(b.Class)))
				}
				b.addSegment(r.road, piece[first:i+1])
				first = i
			}
		}
	})
}

func (b *builder) addSegment(r road, line []uint32) {
	length := 0.0
	for i, node := range line {
		b.Lat, b.Lon = append(b.Lat, b.lat[node]), append(b.Lon, b.lon[node])
		if i > 0 {
			before := line[i-1]
			length += meters(b.lat[before], b.lon[before], b.lat[node], b.lon[node])
		}
	}
	centimeters := uint32(max(1, math.Round(length*100)))
	b.Shape = append(b.Shape, uint32(len(b.Lat)))
	b.length = append(b.length, centimeters)
	b.Class = append(b.Class, r.class)
	b.from = append(b.from, b.crossingAt(line[0]))
	b.to = append(b.to, b.crossingAt(line[len(line)-1]))
	for i, speed := range r.speed {
		milliseconds := uint32(0)
		if speed > 0 {
			milliseconds = max(1, uint32(uint64(centimeters)*36/uint64(speed)))
		}
		b.time[i] = append(b.time[i], milliseconds)
	}
	flags := uint8(0)
	if r.residents {
		flags = inside
	}
	b.flags = append(b.flags, flags)
}

// crossingAt returns the crossing at a node. At a barrier every road gets an own end,
// so that no car can pass.
func (b *builder) crossingAt(node uint32) uint32 {
	if b.blocked[node] {
		b.crossings++
		return b.crossings - 1
	}
	if b.crossing[node] == none {
		b.crossing[node] = b.crossings
		b.crossings++
	}
	return b.crossing[node]
}

func (b *builder) addExits() {
	b.exitStart = make([]uint32, b.crossings+1)
	edges := uint32(2 * len(b.Class))
	for edge := uint32(0); edge < edges; edge++ {
		if b.allowed(edge) {
			b.exitStart[b.end(edge^1)+1]++
		}
	}
	for i := uint32(0); i < b.crossings; i++ {
		b.exitStart[i+1] += b.exitStart[i]
	}
	b.exits = make([]uint32, b.exitStart[b.crossings])
	next := slices.Clone(b.exitStart)
	for edge := uint32(0); edge < edges; edge++ {
		if b.allowed(edge) {
			crossing := b.end(edge ^ 1)
			b.exits[next[crossing]] = edge
			next[crossing]++
		}
	}
	for edge := uint32(0); edge < edges; edge++ {
		crossing := b.end(edge)
		others := false
		for _, exit := range b.exits[b.exitStart[crossing]:b.exitStart[crossing+1]] {
			others = others || exit != edge^1
		}
		if !others {
			b.flags[edge>>1] |= turnsBack0 << (edge & 1)
		}
	}
}

func (b *builder) addRestrictions() {
	for _, r := range b.restrictions {
		number, ok := slices.BinarySearch(b.ids, r.via)
		if !ok || b.crossing[number] == none {
			b.counts.NotUsable++
			continue
		}
		via := b.crossing[number]
		var turns []uint64
		for _, fromWay := range r.from {
			from, ok := b.edgeAt(fromWay, via, true)
			if !ok {
				continue
			}
			for _, toWay := range r.to {
				to, ok := b.edgeAt(toWay, via, false)
				if !ok && r.only && b.isCutAt(toWay, via) {
					to, ok = none, true // The only allowed road is outside of the box, so no turn is left
				}
				if !ok {
					continue
				}
				if !r.only {
					turns = append(turns, uint64(from)<<32|uint64(to))
					continue
				}
				for _, exit := range b.exits[b.exitStart[via]:b.exitStart[via+1]] {
					if exit != to {
						turns = append(turns, uint64(from)<<32|uint64(exit))
					}
				}
			}
		}
		if len(turns) == 0 {
			b.counts.NotUsable++
			continue
		}
		b.counts.Used++
		b.banned = append(b.banned, turns...)
	}
	slices.Sort(b.banned)
	b.banned = slices.Compact(b.banned)
	for _, turn := range b.banned {
		from := uint32(turn >> 32)
		b.flags[from>>1] |= hasBanned0 << (from & 1)
	}
}

// edgeAt finds the edge of a way that arrives at a crossing or leaves it. It is only clear which
// edge is meant if the way ends at the crossing.
func (b *builder) edgeAt(way int64, crossing uint32, arrives bool) (edge uint32, ok bool) {
	found := 0
	for _, segment := range b.segments[way] {
		for side := uint32(0); side < 2; side++ {
			if candidate := 2*segment + side; b.end(candidate) == crossing {
				found++
				if edge = candidate; !arrives {
					edge ^= 1
				}
			}
		}
	}
	return edge, found == 1 && b.allowed(edge)
}

// isCutAt says whether a road for cars is missing at a crossing because of the box.
func (b *builder) isCutAt(way int64, crossing uint32) bool {
	segments, isRoad := b.segments[way]
	for _, segment := range segments {
		if b.from[segment] == crossing || b.to[segment] == crossing {
			return false
		}
	}
	return isRoad && b.box != nil
}

// markInside finds the main network: the largest group of crossings where every crossing can be
// reached from every other one without roads for residents. All other roads can only be the start or
// the end of a route. For roads that are not for residents this changes nothing for through traffic,
// but it keeps yards reachable that lie behind a road for residents.
func (b *builder) markInside() {
	group := b.groups()
	size := map[uint32]int{}
	best, bestSize := uint32(none), 0
	for _, g := range group {
		size[g]++
	}
	for _, g := range group { // In the order of the crossings, so that the result is always the same
		if size[g] > bestSize {
			best, bestSize = g, size[g]
		}
	}
	for i := range b.flags {
		if group[b.from[i]] != best || group[b.to[i]] != best {
			b.flags[i] |= inside
		}
	}
	b.markSmallPieces(func(crossing uint32) bool {
		return group[crossing] == best || size[group[crossing]] >= bigGroup
	})
}

// A group of so many crossings is a town of its own and not only a yard.
const bigGroup = 100

// markSmallPieces finds roads that cannot be reached from a big group or that do not lead to one.
func (b *builder) markSmallPieces(isBig func(crossing uint32) bool) {
	entries := make([][]uint32, b.crossings) // Edges that arrive at every crossing
	for edge := uint32(0); edge < uint32(2*len(b.Class)); edge++ {
		if b.allowed(edge) {
			entries[b.end(edge)] = append(entries[b.end(edge)], edge)
		}
	}
	mark := func(flag uint8, next func(crossing uint32) []uint32, side uint32) {
		done := make([]bool, b.crossings)
		var open []uint32
		for crossing := range done {
			if isBig(uint32(crossing)) {
				done[crossing] = true
				open = append(open, uint32(crossing))
			}
		}
		connected := make([]bool, len(b.Class))
		for len(open) > 0 {
			crossing := open[len(open)-1]
			open = open[:len(open)-1]
			for _, edge := range next(crossing) {
				connected[edge>>1] = true
				if other := b.end(edge ^ side); !done[other] {
					done[other] = true
					open = append(open, other)
				}
			}
		}
		for segment, ok := range connected {
			if !ok {
				b.flags[segment] |= flag
			}
		}
	}
	mark(noEntry, func(crossing uint32) []uint32 { return b.exits[b.exitStart[crossing]:b.exitStart[crossing+1]] }, 0)
	mark(noExit, func(crossing uint32) []uint32 { return entries[crossing] }, 1)
}

// groups finds crossings that can all reach each other (Tarjan's algorithm without recursion).
func (b *builder) groups() []uint32 {
	n := int(b.crossings)
	group, order, low := make([]uint32, n), make([]uint32, n), make([]uint32, n)
	next := slices.Clone(b.exitStart[:n])
	var path, open []uint32
	counter, groups := uint32(0), uint32(0)
	for i := range group {
		group[i] = none
	}
	for start := 0; start < n; start++ {
		if order[start] != 0 {
			continue
		}
		path = append(path, uint32(start))
		for len(path) > 0 {
			v := path[len(path)-1]
			if order[v] == 0 {
				counter++
				order[v], low[v] = counter, counter
				open = append(open, v)
			}
			deeper := false
			for !deeper && next[v] < b.exitStart[v+1] {
				edge := b.exits[next[v]]
				next[v]++
				if b.flags[edge>>1]&inside != 0 {
					continue
				}
				if w := b.end(edge); order[w] == 0 {
					path = append(path, w)
					deeper = true
				} else if group[w] == none {
					low[v] = min(low[v], order[w])
				}
			}
			if deeper {
				continue
			}
			if low[v] == order[v] {
				for last := uint32(none); last != v; {
					last = open[len(open)-1]
					open = open[:len(open)-1]
					group[last] = groups
				}
				groups++
			}
			path = path[:len(path)-1]
			if len(path) > 0 {
				parent := path[len(path)-1]
				low[parent] = min(low[parent], low[v])
			}
		}
	}
	return group
}

func (b *builder) addWater() {
	numbers := b.numbers(b.waterNodes)
	add := func(kind uint8, line []uint32) {
		for _, node := range line {
			b.WaterLat, b.WaterLon = append(b.WaterLat, b.lat[node]), append(b.WaterLon, b.lon[node])
		}
		b.WaterShape = append(b.WaterShape, uint32(len(b.WaterLat)))
		b.WaterKind = append(b.WaterKind, kind)
	}
	for _, w := range b.water {
		line := slices.Compact(numbers[w.first:w.last])
		if w.kind == River {
			b.pieces(line, func(piece []uint32) { add(River, piece) })
			continue
		}
		visible, complete := false, true
		for i, node := range line {
			complete = complete && b.lat[node] != noPoint
			visible = visible || i > 0 && b.isVisible(line[i-1], node)
		}
		if visible && complete {
			add(Lake, line)
		}
	}
}

// fixBox makes sure that there is an area, even if the map file does not say it.
func (b *builder) fixBox() {
	if b.Box != (osm.Box{}) || len(b.Lat) == 0 {
		return
	}
	b.Box = osm.Box{MinLat: slices.Min(b.Lat), MaxLat: slices.Max(b.Lat), MinLon: slices.Min(b.Lon), MaxLon: slices.Max(b.Lon)}
}
