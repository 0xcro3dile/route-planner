package osm

import "strings"

// Kind says what an object is. Kinds can be combined.
type Kind uint8

const (
	Nodes Kind = 1 << iota
	Ways
	Relations
)

func (k Kind) String() string {
	var names []string
	for i, name := range []string{"node", "way", "relation"} {
		if k&(1<<uint(i)) != 0 {
			names = append(names, name)
		}
	}
	return strings.Join(names, "+")
}

// Block is a part of the map, normally with up to 8000 objects.
type Block struct {
	Nodes     []Node
	Ways      []Way
	Relations []Relation

	strings [][]byte
	pairs   []uint32 // Keys and values of all tags
	refs    []int64
	members []Member
}

type Node struct {
	ID       int64
	Lat, Lon int32 // In units of 0.0000001 degrees
	Tags     Tags
}

type Way struct {
	ID   int64
	Refs []int64 // IDs of the nodes
	Tags Tags
}

type Relation struct {
	ID      int64
	Members []Member
	Tags    Tags
}

type Member struct {
	Kind Kind
	ID   int64
	Role string
}

// Tags are the properties of an object.
type Tags struct {
	strings [][]byte
	pairs   []uint32
}

func (t Tags) Len() int { return len(t.pairs) / 2 }

func (t Tags) At(i int) (key, value []byte) {
	return t.strings[t.pairs[2*i]], t.strings[t.pairs[2*i+1]]
}

// Get returns the value of a tag, or "" if the object does not have it.
func (t Tags) Get(key string) string {
	for i := 0; i < len(t.pairs); i += 2 {
		if string(t.strings[t.pairs[i]]) == key {
			return string(t.strings[t.pairs[i+1]])
		}
	}
	return ""
}

// decode fills the block with the wanted objects and returns which kinds the data contains.
func (b *Block) decode(data []byte, want Kind) (Kind, error) {
	b.Nodes, b.Ways, b.Relations = b.Nodes[:0], b.Ways[:0], b.Relations[:0]
	b.strings, b.pairs, b.refs, b.members = b.strings[:0], b.pairs[:0], b.refs[:0], b.members[:0]

	// The scale of the coordinates can stand behind the nodes, so the groups wait until the end
	var groups [][]byte
	scale := scale{granularity: 100}
	m := message{data: data}
	for m.more() {
		switch number, wire := m.field(); number {
		case 1:
			table := message{data: m.bytes(wire)}
			for table.more() {
				if number, wire := table.field(); number == 1 {
					b.strings = append(b.strings, table.bytes(wire))
				} else {
					table.skip(wire)
				}
			}
			m.bad = m.bad || table.bad
		case 2:
			groups = append(groups, m.bytes(wire))
		case 17:
			scale.granularity = int64(m.uint(wire))
		case 19:
			scale.lat = int64(m.uint(wire))
		case 20:
			scale.lon = int64(m.uint(wire))
		default:
			m.skip(wire)
		}
	}
	if m.bad {
		return 0, errDamaged
	}
	var found Kind
	for _, group := range groups {
		m := message{data: group}
		for m.more() {
			number, wire := m.field()
			kind := map[int]Kind{1: Nodes, 2: Nodes, 3: Ways, 4: Relations}[number]
			if found |= kind; kind&want == 0 {
				m.skip(wire)
				continue
			}
			object, ok := m.bytes(wire), false
			switch number {
			case 1:
				ok = b.node(object, scale)
			case 2:
				ok = b.denseNodes(object, scale)
			case 3:
				ok = b.way(object)
			case 4:
				ok = b.relation(object)
			}
			if !ok {
				return 0, errDamaged
			}
		}
		if m.bad {
			return 0, errDamaged
		}
	}
	return found, nil
}

// scale turns the numbers of the file into coordinates.
type scale struct{ granularity, lat, lon int64 }

func (s scale) apply(lat, lon int64) (int32, int32, bool) {
	lat, lon = round100(s.lat+s.granularity*lat), round100(s.lon+s.granularity*lon)
	ok := lat >= -900000000 && lat <= 900000000 && lon >= -1800000000 && lon <= 1800000000
	return int32(lat), int32(lon), ok
}

func round100(v int64) int64 {
	if v < 0 {
		return (v - 50) / 100
	}
	return (v + 50) / 100
}

// tags joins the key and value lists of an object.
func (b *Block) tags(keys, values []byte) (Tags, bool) {
	start := len(b.pairs)
	k, v := message{data: keys}, message{data: values}
	for k.more() && v.more() {
		key, value := k.varint(), v.varint()
		if key >= uint64(len(b.strings)) || value >= uint64(len(b.strings)) {
			return Tags{}, false
		}
		b.pairs = append(b.pairs, uint32(key), uint32(value))
	}
	return Tags{b.strings, b.pairs[start:]}, !k.more() && !v.more() && !k.bad && !v.bad
}

func (b *Block) node(data []byte, scale scale) bool {
	var node Node
	var keys, values []byte
	var lat, lon int64
	m := message{data: data}
	for m.more() {
		number, wire := m.field()
		switch {
		case number == 1 && wire == 0:
			node.ID = m.signed()
		case number == 2:
			keys = m.bytes(wire)
		case number == 3:
			values = m.bytes(wire)
		case number == 8 && wire == 0:
			lat = m.signed()
		case number == 9 && wire == 0:
			lon = m.signed()
		default:
			m.skip(wire)
		}
	}
	tags, ok := b.tags(keys, values)
	node.Tags = tags
	var inRange bool
	node.Lat, node.Lon, inRange = scale.apply(lat, lon)
	b.Nodes = append(b.Nodes, node)
	return ok && inRange && !m.bad
}

// denseNodes reads many nodes at once. Every number is the difference to the one before.
func (b *Block) denseNodes(data []byte, scale scale) bool {
	var ids, lats, lons, tags message
	m := message{data: data}
	for m.more() {
		switch number, wire := m.field(); number {
		case 1:
			ids.data = m.bytes(wire)
		case 8:
			lats.data = m.bytes(wire)
		case 9:
			lons.data = m.bytes(wire)
		case 10:
			tags.data = m.bytes(wire)
		default:
			m.skip(wire)
		}
	}
	var id, lat, lon int64
	hasTags := tags.more()
	for ids.more() && lats.more() && lons.more() {
		id += ids.signed()
		lat += lats.signed()
		lon += lons.signed()
		node := Node{ID: id}
		var ok bool
		if node.Lat, node.Lon, ok = scale.apply(lat, lon); !ok {
			return false
		}
		if hasTags {
			start := len(b.pairs)
			for {
				key := tags.varint()
				if key == 0 { // End of the tags of this node
					break
				}
				value := tags.varint()
				if key >= uint64(len(b.strings)) || value >= uint64(len(b.strings)) {
					return false
				}
				b.pairs = append(b.pairs, uint32(key), uint32(value))
			}
			node.Tags = Tags{b.strings, b.pairs[start:]}
		}
		b.Nodes = append(b.Nodes, node)
	}
	for _, list := range []*message{&m, &ids, &lats, &lons, &tags} {
		if list.bad || list.more() {
			return false
		}
	}
	return true
}

func (b *Block) way(data []byte) bool {
	var way Way
	var keys, values []byte
	var refs message
	m := message{data: data}
	for m.more() {
		switch number, wire := m.field(); number {
		case 1:
			way.ID = int64(m.uint(wire))
		case 2:
			keys = m.bytes(wire)
		case 3:
			values = m.bytes(wire)
		case 8:
			refs.data = m.bytes(wire)
		default:
			m.skip(wire)
		}
	}
	start, ref := len(b.refs), int64(0)
	for refs.more() {
		ref += refs.signed()
		b.refs = append(b.refs, ref)
	}
	way.Refs = b.refs[start:]
	var ok bool
	way.Tags, ok = b.tags(keys, values)
	b.Ways = append(b.Ways, way)
	return ok && !m.bad && !refs.bad
}

func (b *Block) relation(data []byte) bool {
	var relation Relation
	var keys, values []byte
	var roles, ids, kinds message
	m := message{data: data}
	for m.more() {
		switch number, wire := m.field(); number {
		case 1:
			relation.ID = int64(m.uint(wire))
		case 2:
			keys = m.bytes(wire)
		case 3:
			values = m.bytes(wire)
		case 8:
			roles.data = m.bytes(wire)
		case 9:
			ids.data = m.bytes(wire)
		case 10:
			kinds.data = m.bytes(wire)
		default:
			m.skip(wire)
		}
	}
	start, id := len(b.members), int64(0)
	for roles.more() && ids.more() && kinds.more() {
		role, kind := roles.varint(), kinds.varint()
		id += ids.signed()
		if role >= uint64(len(b.strings)) || kind > 2 {
			return false
		}
		b.members = append(b.members, Member{Nodes << kind, id, string(b.strings[role])})
	}
	relation.Members = b.members[start:]
	var ok bool
	relation.Tags, ok = b.tags(keys, values)
	b.Relations = append(b.Relations, relation)
	for _, list := range []*message{&m, &roles, &ids, &kinds} {
		if list.bad || list.more() {
			return false
		}
	}
	return ok
}
