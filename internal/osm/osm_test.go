package osm_test

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"route-planner/internal/osm"
	"route-planner/internal/osm/osmtest"
)

const everything = osm.Nodes | osm.Ways | osm.Relations

const smallMap = `
node 1 49.1427 9.2205 place=city name=Heilbronn
node 2 49.1430 9.2210
node 7 -33.5 -70.25 barrier=bollard

node 8 49.2 9.3
way 10 1,2,8 highway=residential oneway=yes
way 11 8,1

relation 20 way:10:from node:8:via way:11:to type=restriction restriction=no_left_turn
relation 21 relation:20:
`

// describe turns a block into text. A block is reused later, so nothing of it may be kept.
func describe(b *osm.Block) []string {
	var out []string
	for _, n := range b.Nodes {
		out = append(out, fmt.Sprint("node ", n.ID, " ", n.Lat, " ", n.Lon, " ", tags(n.Tags)))
	}
	for _, w := range b.Ways {
		out = append(out, fmt.Sprint("way ", w.ID, " ", w.Refs, " ", tags(w.Tags)))
	}
	for _, r := range b.Relations {
		text := fmt.Sprint("relation ", r.ID)
		for _, m := range r.Members {
			text += fmt.Sprint(" ", m.Kind, ":", m.ID, ":", m.Role)
		}
		out = append(out, text+" "+tags(r.Tags))
	}
	return out
}

func tags(t osm.Tags) string {
	var list []string
	for i := 0; i < t.Len(); i++ {
		key, value := t.At(i)
		list = append(list, string(key)+"="+string(value))
	}
	return strings.Join(list, " ")
}

func readAll(t *testing.T, path string, kinds osm.Kind) ([]string, error) {
	t.Helper()
	file, err := osm.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var all []string
	err = osm.Scan(file, kinds, describe, func(part []string) { all = append(all, part...) })
	return all, err
}

func TestScanReadsEveryObject(t *testing.T) {
	want := []string{
		"node 1 491427000 92205000 place=city name=Heilbronn",
		"node 2 491430000 92210000 ",
		"node 7 -335000000 -702500000 barrier=bollard",
		"node 8 492000000 93000000 ",
		"way 10 [1 2 8] highway=residential oneway=yes",
		"way 11 [8 1] ",
		"relation 20 way:10:from node:8:via way:11:to type=restriction restriction=no_left_turn",
		"relation 21 relation:20: ",
	}
	for name, format := range map[string]osmtest.Format{
		"like real files":  {},
		"plain nodes":      {PlainNodes: true},
		"not compressed":   {Uncompressed: true},
		"other resolution": {Granularity: 1000, Offset: 5_000_000},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readAll(t, format.Write(t, smallMap), everything)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestScanReadsOnlyTheWantedKinds(t *testing.T) {
	path := osmtest.Write(t, smallMap)
	for kind, count := range map[osm.Kind]int{osm.Nodes: 4, osm.Ways: 2, osm.Relations: 2, osm.Ways | osm.Relations: 4} {
		got, err := readAll(t, path, kind)
		if err != nil || len(got) != count {
			t.Errorf("%v: got %d objects and error %v, want %d", kind, len(got), err, count)
		}
	}
}

func TestScanKeepsTheOrderOfTheFile(t *testing.T) {
	var text strings.Builder
	var want []string
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&text, "node %d 49 9\n\n", i)
		want = append(want, fmt.Sprintf("node %d 490000000 90000000 ", i))
	}
	got, err := readAll(t, osmtest.Write(t, text.String()), everything)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("wrong order or error %v", err)
	}
}

func TestTagsGet(t *testing.T) {
	path := osmtest.Write(t, "way 10 1,2 highway=primary name=")
	file, err := osm.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	osm.Scan(file, osm.Ways, func(b *osm.Block) int {
		tags := b.Ways[0].Tags
		if got := tags.Get("highway"); got != "primary" {
			t.Errorf("highway is %q", got)
		}
		if tags.Get("oneway") != "" || tags.Get("name") != "" {
			t.Error("a missing or empty tag must be empty")
		}
		return 0
	}, func(int) {})
}

func TestHeader(t *testing.T) {
	file, err := osm.Open(osmtest.Write(t, smallMap))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if want := (osm.Box{MinLat: 480000000, MinLon: 80000000, MaxLat: 500000000, MaxLon: 100000000}); file.Box != want {
		t.Errorf("box is %v, want %v", file.Box, want)
	}
	if file.Timestamp != 1_700_000_000 {
		t.Errorf("timestamp is %d", file.Timestamp)
	}
}

func TestCount(t *testing.T) {
	file, err := osm.Open(osmtest.Write(t, smallMap))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := osm.Count(file)
	want := osm.Counts{Nodes: 4, Ways: 2, Relations: 2, Tags: 7, TagBytes: 101, Refs: 5, Members: 4,
		IDSum: 80, RefSum: 20, MemberSum: 49, LatSum: 1139857000, LonSum: -425085000}
	if err != nil || got != want {
		t.Errorf("got %+v and error %v, want %+v", got, err, want)
	}
}

func TestUnusableFiles(t *testing.T) {
	good, err := os.ReadFile(osmtest.Write(t, smallMap))
	if err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) string {
		path := t.TempDir() + "/map.osm.pbf"
		os.WriteFile(path, data, 0o600)
		return path
	}
	for name, path := range map[string]string{
		"missing":         t.TempDir() + "/none.osm.pbf",
		"empty":           write(nil),
		"not a map":       write([]byte(strings.Repeat("<osm></osm>", 100))),
		"unknown feature": osmtest.Format{Feature: "HistoricalInformation"}.Write(t, smallMap),
	} {
		if _, err := readAll(t, path, everything); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for cut := 1; cut < len(good); cut++ {
		if got, err := readAll(t, write(good[:cut]), everything); err == nil && len(got) == 8 {
			t.Fatalf("only %d of %d bytes were accepted as the whole map", cut, len(good))
		}
	}
	plain, _ := os.ReadFile(osmtest.Format{Uncompressed: true}.Write(t, smallMap))
	for i := range plain { // Must not crash, whatever byte is wrong
		for _, bit := range []byte{1, 8, 128} {
			damaged := append([]byte{}, plain...)
			damaged[i] ^= bit
			readAll(t, write(damaged), everything)
		}
	}
}
