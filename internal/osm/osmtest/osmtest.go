// Package osmtest writes small hand-made maps as .osm.pbf files for tests.
package osmtest

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Format says how a map is written. The zero value is what real map files use.
type Format struct {
	PlainNodes   bool // Single nodes instead of dense nodes
	Uncompressed bool
	Granularity  int64 // Default: 100
	Offset       int64 // Offset of all coordinates in nanodegrees
	Feature      string
}

// Write writes a map to a temporary file and returns its path. Every line is one object:
//
//	node 1 49.14 9.22 barrier=bollard
//	way 10 1,2,3 highway=residential oneway=yes
//	relation 20 way:10:from node:3:via way:11:to type=restriction
//
// An empty line starts a new block.
func Write(t testing.TB, text string) string { return Format{}.Write(t, text) }

func (f Format) Write(t testing.TB, text string) string {
	t.Helper()
	if f.Granularity == 0 {
		f.Granularity = 100
	}
	var header message
	header.bytes(1, box(8, 10, 50, 48))
	header.bytes(4, []byte("OsmSchema-V0.6"))
	header.bytes(4, []byte("DenseNodes"))
	if f.Feature != "" {
		header.bytes(4, []byte(f.Feature))
	}
	header.uint(32, 1_700_000_000)
	file := f.blob("OSMHeader", header)
	for _, block := range strings.Split(strings.TrimSpace(text), "\n\n") {
		file = append(file, f.blob("OSMData", f.block(t, block))...)
	}
	path := filepath.Join(t.TempDir(), "map.osm.pbf")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func box(left, right, top, bottom int64) message {
	var m message
	for i, v := range []int64{left, right, top, bottom} {
		m.sint(i+1, v*1_000_000_000)
	}
	return m
}

func (f Format) blob(kind string, data message) []byte {
	var blob message
	if f.Uncompressed {
		blob.bytes(1, data)
	} else {
		var packed bytes.Buffer
		w := zlib.NewWriter(&packed)
		w.Write(data)
		w.Close()
		blob.uint(2, uint64(len(data)))
		blob.bytes(3, packed.Bytes())
	}
	var header message
	header.bytes(1, []byte(kind))
	header.uint(3, uint64(len(blob)))
	out := binary.BigEndian.AppendUint32(nil, uint32(len(header)))
	return append(append(out, header...), blob...)
}

func (f Format) block(t testing.TB, text string) message {
	t.Helper()
	table := []string{""}
	index := func(s string) uint64 {
		for i := 1; i < len(table); i++ {
			if table[i] == s {
				return uint64(i)
			}
		}
		table = append(table, s)
		return uint64(len(table) - 1)
	}
	number := func(s string) int64 {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	degrees := func(s string) int64 {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			t.Fatal(err)
		}
		return int64(math.Round((v*1e9 - float64(f.Offset)) / float64(f.Granularity)))
	}

	var nodes, ways, relations, ids, lats, lons, denseTags message
	var lastID, lastLat, lastLon int64
	hasDense := false
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id := number(fields[1])
		var keys, values, tags message
		rest := fields[2:]
		readTags := func(list []string) {
			for _, tag := range list {
				key, value, _ := strings.Cut(tag, "=")
				k, v := index(key), index(value)
				keys.varint(k)
				values.varint(v)
				tags.varint(k)
				tags.varint(v)
			}
		}
		var object message
		switch fields[0] {
		case "node":
			lat, lon := degrees(rest[0]), degrees(rest[1])
			readTags(rest[2:])
			if !f.PlainNodes {
				hasDense = true
				ids.varint(zigzag(id - lastID))
				lats.varint(zigzag(lat - lastLat))
				lons.varint(zigzag(lon - lastLon))
				lastID, lastLat, lastLon = id, lat, lon
				denseTags = append(append(denseTags, tags...), 0)
				continue
			}
			object.sint(1, id)
			object.bytes(2, keys)
			object.bytes(3, values)
			object.sint(8, lat)
			object.sint(9, lon)
			nodes.bytes(1, object)
		case "way":
			var refs message
			last := int64(0)
			for _, ref := range strings.Split(rest[0], ",") {
				refs.varint(zigzag(number(ref) - last))
				last = number(ref)
			}
			readTags(rest[1:])
			object.uint(1, uint64(id))
			object.bytes(2, keys)
			object.bytes(3, values)
			object.bytes(8, refs)
			ways.bytes(3, object)
		case "relation":
			var roles, members, kinds message
			last := int64(0)
			for len(rest) > 0 && strings.Count(rest[0], ":") == 2 && !strings.Contains(rest[0], "=") {
				part := strings.Split(rest[0], ":")
				roles.varint(index(part[2]))
				members.varint(zigzag(number(part[1]) - last))
				last = number(part[1])
				kinds.varint(map[string]uint64{"node": 0, "way": 1, "relation": 2}[part[0]])
				rest = rest[1:]
			}
			readTags(rest)
			object.uint(1, uint64(id))
			object.bytes(2, keys)
			object.bytes(3, values)
			object.bytes(8, roles)
			object.bytes(9, members)
			object.bytes(10, kinds)
			relations.bytes(4, object)
		default:
			t.Fatalf("unknown object in %q", line)
		}
	}

	var block, strs message
	for _, s := range table {
		strs.bytes(1, []byte(s))
	}
	block.bytes(1, strs)
	if hasDense {
		var dense message
		dense.bytes(1, ids)
		dense.bytes(8, lats)
		dense.bytes(9, lons)
		dense.bytes(10, denseTags)
		nodes.bytes(2, dense)
	}
	for _, group := range []message{nodes, ways, relations} {
		if len(group) > 0 {
			block.bytes(2, group)
		}
	}
	block.uint(17, uint64(f.Granularity))
	block.uint(19, uint64(f.Offset))
	block.uint(20, uint64(f.Offset))
	return block
}

// message builds protobuf data.
type message []byte

func zigzag(v int64) uint64 { return uint64(v<<1) ^ uint64(v>>63) }

func (m *message) varint(v uint64) { *m = binary.AppendUvarint(*m, v) }

func (m *message) uint(field int, v uint64) {
	m.varint(uint64(field) << 3)
	m.varint(v)
}

func (m *message) sint(field int, v int64) { m.uint(field, zigzag(v)) }

func (m *message) bytes(field int, data []byte) {
	m.varint(uint64(field)<<3 | 2)
	m.varint(uint64(len(data)))
	*m = append(*m, data...)
}
