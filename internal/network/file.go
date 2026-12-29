package network

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"unsafe"
)

// A saved network is: magic word, version, all lists with their lengths, checksum. All numbers are
// little-endian. Change the version whenever the content or the car rules change.
const (
	magic   = "ROADNET\n"
	version = 1
)

var errDamaged = errors.New("the saved network is damaged, please run import again")

// lists returns everything that is saved, always in the same order.
func (n *Network) lists() []any {
	return []any{
		&n.from, &n.to, &n.length, &n.time[0], &n.time[1], &n.flags, &n.Class, &n.Shape, &n.Lat, &n.Lon,
		&n.exitStart, &n.exits, &n.banned, &n.WaterKind, &n.WaterShape, &n.WaterLat, &n.WaterLon,
	}
}

type savedPlaces struct {
	names      []uint8 // Every name ends with a zero
	rank       []uint8
	population []uint32
	lat, lon   []int32
}

func (p *savedPlaces) lists() []any { return []any{&p.names, &p.rank, &p.population, &p.lat, &p.lon} }

// Save writes the network to a file. The file appears only when it is complete.
func (n *Network) Save(path string) (err error) {
	temporary := path + ".tmp"
	file, err := os.Create(temporary)
	if err != nil {
		return err
	}
	defer func() {
		file.Close()
		if err != nil {
			os.Remove(temporary)
		}
	}()
	if err := n.write(file); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func (n *Network) write(file io.Writer) error {
	sum := crc32.NewIEEE()
	buffer := bufio.NewWriterSize(file, 1<<20)
	w := io.MultiWriter(buffer, sum)
	io.WriteString(w, magic)
	for _, value := range []any{uint32(version), n.Box, n.Timestamp} {
		if err := binary.Write(w, binary.LittleEndian, value); err != nil {
			return err
		}
	}
	var places savedPlaces
	for _, p := range n.Places {
		places.names = append(append(places.names, p.Name...), 0)
		places.rank = append(places.rank, p.Rank)
		places.population = append(places.population, p.Population)
		places.lat, places.lon = append(places.lat, p.Lat), append(places.lon, p.Lon)
	}
	for _, list := range append(n.lists(), places.lists()...) {
		var err error
		switch list := list.(type) {
		case *[]uint8:
			err = writeList(w, *list)
		case *[]uint32:
			err = writeList(w, *list)
		case *[]int32:
			err = writeList(w, *list)
		case *[]uint64:
			err = writeList(w, *list)
		}
		if err != nil {
			return err
		}
	}
	if err := binary.Write(buffer, binary.LittleEndian, sum.Sum32()); err != nil {
		return err
	}
	return buffer.Flush()
}

type number interface {
	uint8 | uint32 | int32 | uint64
}

const listPart = 1 << 16 // Lists are copied in parts, so that no second copy is in memory

func writeList[T number](w io.Writer, list []T) error {
	if err := binary.Write(w, binary.LittleEndian, uint64(len(list))); err != nil {
		return err
	}
	for len(list) > 0 {
		part := list[:min(listPart, len(list))]
		if err := binary.Write(w, binary.LittleEndian, part); err != nil {
			return err
		}
		list = list[len(part):]
	}
	return nil
}

// Load reads a saved network.
func Load(path string) (*Network, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	n, err := read(file, info.Size())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	n.cells = newGrid(n)
	return n, nil
}

func read(file io.Reader, size int64) (*Network, error) {
	sum := crc32.NewIEEE()
	buffer := bufio.NewReaderSize(file, 1<<20)
	r := io.TeeReader(buffer, sum)
	word := make([]byte, len(magic))
	if _, err := io.ReadFull(r, word); err != nil || string(word) != magic {
		return nil, errors.New("this is not a saved network")
	}
	var fileVersion uint32
	if err := binary.Read(r, binary.LittleEndian, &fileVersion); err != nil {
		return nil, errDamaged
	}
	if fileVersion != version {
		return nil, errors.New("the saved network comes from another version of this program, please run import again")
	}
	n := &Network{}
	if binary.Read(r, binary.LittleEndian, &n.Box) != nil || binary.Read(r, binary.LittleEndian, &n.Timestamp) != nil {
		return nil, errDamaged
	}
	var places savedPlaces
	for _, list := range append(n.lists(), places.lists()...) {
		ok := false
		switch list := list.(type) {
		case *[]uint8:
			*list, ok = readList[uint8](r, size)
		case *[]uint32:
			*list, ok = readList[uint32](r, size)
		case *[]int32:
			*list, ok = readList[int32](r, size)
		case *[]uint64:
			*list, ok = readList[uint64](r, size)
		}
		if !ok {
			return nil, errDamaged
		}
	}
	want := sum.Sum32()
	var got uint32
	if binary.Read(buffer, binary.LittleEndian, &got) != nil || got != want {
		return nil, errDamaged
	}
	if _, err := buffer.ReadByte(); err != io.EOF {
		return nil, errDamaged
	}
	name := 0
	for i := range places.rank {
		end := name
		for places.names[end] != 0 {
			end++
		}
		n.Places = append(n.Places, Place{string(places.names[name:end]), places.rank[i], places.population[i], places.lat[i], places.lon[i]})
		name = end + 1
	}
	return n, nil
}

func readList[T number](r io.Reader, size int64) ([]T, bool) {
	var length uint64
	var one T
	if binary.Read(r, binary.LittleEndian, &length) != nil || length > uint64(size)/uint64(unsafe.Sizeof(one)) {
		return nil, false
	}
	list := make([]T, length)
	for rest := list; len(rest) > 0; {
		part := rest[:min(listPart, len(rest))]
		if binary.Read(r, binary.LittleEndian, part) != nil {
			return nil, false
		}
		rest = rest[len(part):]
	}
	return list, true
}
