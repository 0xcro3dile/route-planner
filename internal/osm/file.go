// Package osm reads OpenStreetMap files in the .osm.pbf format.
package osm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"

	"route-planner/internal/inflate"
)

// Limits of the file format
const (
	maxHeaderSize = 64 << 10
	maxBlobSize   = 32 << 20
)

var errDamaged = errors.New("the map file is damaged")

// Box is an area. All coordinates are in units of 0.0000001 degrees.
type Box struct{ MinLat, MinLon, MaxLat, MaxLon int32 }

func (b Box) Contains(lat, lon int32) bool {
	return lat >= b.MinLat && lat <= b.MaxLat && lon >= b.MinLon && lon <= b.MaxLon
}

// File is an open map file.
type File struct {
	Box       Box   // Area of the map, if the file says it
	Timestamp int64 // Date of the map data in Unix seconds, or 0
	file      *os.File
	blobs     []blob
}

type blob struct {
	offset int64
	size   int
	kinds  Kind // What is inside, 0 as long as it is unknown
}

// Open finds all blocks of a map file, but does not read them yet.
func Open(path string) (*File, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	f := &File{file: file}
	if err := f.index(); err != nil {
		file.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

func (f *File) Close() error { return f.file.Close() }

func (f *File) index() error {
	info, err := f.file.Stat()
	if err != nil {
		return err
	}
	hasHeader := false
	for offset := int64(0); offset < info.Size(); {
		var length [4]byte
		if _, err := f.file.ReadAt(length[:], offset); err != nil {
			return shortFile(err)
		}
		size := binary.BigEndian.Uint32(length[:])
		if size > maxHeaderSize {
			return errors.New("this is not an .osm.pbf file")
		}
		header := make([]byte, size)
		if _, err := f.file.ReadAt(header, offset+4); err != nil {
			return shortFile(err)
		}
		kind, dataSize := "", uint64(0)
		m := message{data: header}
		for m.more() {
			switch number, wire := m.field(); number {
			case 1:
				kind = string(m.bytes(wire))
			case 3:
				dataSize = m.uint(wire)
			default:
				m.skip(wire)
			}
		}
		if m.bad || dataSize > maxBlobSize {
			return errDamaged
		}
		b := blob{offset: offset + 4 + int64(size), size: int(dataSize)}
		offset = b.offset + int64(b.size)
		if offset > info.Size() {
			return shortFile(io.ErrUnexpectedEOF)
		}
		switch {
		case kind == "OSMHeader":
			hasHeader = true
			if err := f.readHeader(b); err != nil {
				return err
			}
		case kind == "OSMData" && hasHeader:
			f.blobs = append(f.blobs, b)
		case kind == "OSMData":
			return errors.New("the map file has no header")
		}
	}
	if !hasHeader {
		return errors.New("this is not an .osm.pbf file")
	}
	return nil
}

func shortFile(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("the map file is not complete, please download it again")
	}
	return err
}

func (f *File) readHeader(b blob) error {
	data, err := f.read(b)
	if err != nil {
		return err
	}
	m := message{data: data}
	for m.more() {
		switch number, wire := m.field(); number {
		case 1:
			box := message{data: m.bytes(wire)}
			for box.more() {
				number, wire := box.field()
				if wire != 0 || number < 1 || number > 4 {
					box.skip(wire)
					continue
				}
				value := int32(box.signed() / 100)
				*[...]*int32{&f.Box.MinLon, &f.Box.MaxLon, &f.Box.MaxLat, &f.Box.MinLat}[number-1] = value
			}
			m.bad = m.bad || box.bad
		case 4:
			feature := string(m.bytes(wire))
			if feature != "OsmSchema-V0.6" && feature != "DenseNodes" {
				return fmt.Errorf("the map file needs the feature %q, which is not supported", feature)
			}
		case 32:
			f.Timestamp = int64(m.uint(wire))
		default:
			m.skip(wire)
		}
	}
	if m.bad {
		return errDamaged
	}
	return nil
}

// read loads a blob and decompresses it.
func (f *File) read(b blob) ([]byte, error) {
	data := make([]byte, b.size)
	if _, err := f.file.ReadAt(data, b.offset); err != nil {
		return nil, shortFile(err)
	}
	var raw, packed []byte
	size, other := uint64(0), false
	m := message{data: data}
	for m.more() {
		switch number, wire := m.field(); number {
		case 1:
			raw = m.bytes(wire)
		case 2:
			size = m.uint(wire)
		case 3:
			packed = m.bytes(wire)
		case 4, 5, 6, 7:
			other = true
			m.skip(wire)
		default:
			m.skip(wire)
		}
	}
	switch {
	case m.bad || size > maxBlobSize:
		return nil, errDamaged
	case packed != nil:
		return inflate.Zlib(packed, int(size))
	case other:
		return nil, errors.New("the map file is not compressed with zlib, which is not supported")
	}
	return raw, nil
}

// Scan reads all blocks. The function work runs in parallel. It must not keep the block or parts
// of it, because the memory is used again. The results come to collect in the order of the file.
func Scan[T any](f *File, kinds Kind, work func(*Block) T, collect func(T)) error {
	type result struct {
		value T
		err   error
	}
	type job struct {
		blob   *blob
		result chan result
	}
	workers := runtime.GOMAXPROCS(0)
	jobs := make(chan job)
	order := make(chan chan result, 2*workers) // Limits how many results can wait
	stop := make(chan struct{})

	var running sync.WaitGroup
	for i := 0; i < workers; i++ {
		running.Add(1)
		go func() {
			defer running.Done()
			var block Block
			for j := range jobs {
				var r result
				data, err := f.read(*j.blob)
				if err == nil {
					j.blob.kinds, err = block.decode(data, kinds)
				}
				if r.err = err; err == nil {
					r.value = work(&block)
				}
				j.result <- r
			}
		}()
	}
	go func() {
		defer close(order)
		defer close(jobs)
		for i := range f.blobs {
			b := &f.blobs[i]
			if b.kinds != 0 && b.kinds&kinds == 0 {
				continue
			}
			j := job{b, make(chan result, 1)}
			select {
			case order <- j.result:
				jobs <- j
			case <-stop:
				return
			}
		}
	}()

	var err error
	for results := range order {
		r := <-results
		if err != nil {
			continue
		}
		if err = r.err; err != nil {
			close(stop)
			continue
		}
		collect(r.value)
	}
	running.Wait()
	return err
}
