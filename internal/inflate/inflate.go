// Package inflate decodes zlib data (RFC 1950) with its own DEFLATE decoder (RFC 1951).
package inflate

import (
	"encoding/binary"
	"errors"
)

var (
	errHeader   = errors.New("zlib: wrong header")
	errDamaged  = errors.New("zlib: damaged data")
	errShort    = errors.New("zlib: the data ends too early")
	errSize     = errors.New("zlib: the size of the data is wrong")
	errChecksum = errors.New("zlib: wrong checksum")
)

// Zlib decodes src. The decoded data must have exactly size bytes.
func Zlib(src []byte, size int) ([]byte, error) {
	if len(src) < 2 || src[0]&15 != 8 || src[0]>>4 > 7 || src[1]&32 != 0 || binary.BigEndian.Uint16(src)%31 != 0 {
		return nil, errHeader
	}
	d := decoder{src: src, pos: 2, out: make([]byte, size)}
	for last := false; !last; {
		d.fill()
		last = d.take(1) == 1
		var err error
		switch d.take(2) {
		case 0:
			err = d.stored()
		case 1:
			err = d.compressed(&fixedLiterals, &fixedDistances)
		case 2:
			if err = d.readTables(); err == nil {
				err = d.compressed(&d.literals, &d.distances)
			}
		default:
			err = errDamaged
		}
		if err != nil {
			return nil, err
		}
	}
	if d.n != size {
		return nil, errSize
	}
	if err := d.toByte(); err != nil {
		return nil, err
	}
	if len(d.src)-d.pos < 4 {
		return nil, errShort
	}
	if binary.BigEndian.Uint32(d.src[d.pos:]) != adler32(d.out) {
		return nil, errChecksum
	}
	return d.out, nil
}

type decoder struct {
	src   []byte
	pos   int    // Next byte of src
	bits  uint64 // Bits that are read but not used yet, the lowest comes first
	count int    // Number of valid bits. Negative: more bits were used than src has.
	out   []byte
	n     int // Bytes written to out

	literals, distances table
}

// fill makes sure that at least 56 bits are ready, or all that are left.
func (d *decoder) fill() {
	if len(d.src)-d.pos >= 8 {
		d.bits |= binary.LittleEndian.Uint64(d.src[d.pos:]) << uint(d.count)
		added := (63 - d.count) >> 3
		d.pos += added
		d.count += added << 3
		return
	}
	for d.count <= 56 && d.pos < len(d.src) {
		d.bits |= uint64(d.src[d.pos]) << uint(d.count)
		d.pos++
		d.count += 8
	}
}

// take returns the next n bits. Whether they really existed is checked with count later.
func (d *decoder) take(n int) int {
	v := int(d.bits & (1<<uint(n) - 1))
	d.bits >>= uint(n)
	d.count -= n
	return v
}

// toByte drops the rest of the current byte and gives unused bytes back.
func (d *decoder) toByte() error {
	if d.count < 0 {
		return errShort
	}
	d.pos -= d.count >> 3
	d.bits, d.count = 0, 0
	return nil
}

// stored copies a block that is not compressed.
func (d *decoder) stored() error {
	if err := d.toByte(); err != nil {
		return err
	}
	if len(d.src)-d.pos < 4 {
		return errShort
	}
	length := int(binary.LittleEndian.Uint16(d.src[d.pos:]))
	if length^0xffff != int(binary.LittleEndian.Uint16(d.src[d.pos+2:])) {
		return errDamaged
	}
	d.pos += 4
	if len(d.src)-d.pos < length {
		return errShort
	}
	if len(d.out)-d.n < length {
		return errSize
	}
	copy(d.out[d.n:], d.src[d.pos:d.pos+length])
	d.pos += length
	d.n += length
	return nil
}

var (
	lengthBase    = [29]int{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
	lengthExtra   = [29]int{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
	distanceBase  = [30]int{1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577}
	distanceExtra = [30]int{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}
)

// compressed decodes one block. One round needs at most 15+5+15+13 = 48 bits.
func (d *decoder) compressed(literals, distances *table) error {
	for {
		d.fill()
		symbol := literals.next(d)
		if symbol < 0 {
			return errDamaged
		}
		if d.count < 0 {
			return errShort
		}
		if symbol < 256 {
			if d.n == len(d.out) {
				return errSize
			}
			d.out[d.n] = byte(symbol)
			d.n++
			continue
		}
		if symbol == 256 {
			return nil
		}
		if symbol -= 257; symbol >= len(lengthBase) {
			return errDamaged
		}
		length := lengthBase[symbol] + d.take(lengthExtra[symbol])
		symbol = distances.next(d)
		if symbol < 0 || symbol >= len(distanceBase) {
			return errDamaged
		}
		distance := distanceBase[symbol] + d.take(distanceExtra[symbol])
		if d.count < 0 {
			return errShort
		}
		if distance > d.n {
			return errDamaged
		}
		if length > len(d.out)-d.n {
			return errSize
		}
		if distance >= length {
			copy(d.out[d.n:d.n+length], d.out[d.n-distance:])
		} else { // The copy overlaps itself and repeats the last bytes
			for i := d.n; i < d.n+length; i++ {
				d.out[i] = d.out[i-distance]
			}
		}
		d.n += length
	}
}

var codeLengthOrder = [19]int{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

// readTables reads the Huffman codes that stand in front of a block.
func (d *decoder) readTables() error {
	d.fill()
	literals, distances, codes := d.take(5)+257, d.take(5)+1, d.take(4)+4
	if literals > 286 || distances > 30 {
		return errDamaged
	}
	var lengths [286 + 30]uint8
	for _, position := range codeLengthOrder[:codes] {
		d.fill()
		lengths[position] = uint8(d.take(3))
	}
	if !d.literals.build(lengths[:19]) {
		return errDamaged
	}
	lengths = [286 + 30]uint8{}
	for i := 0; i < literals+distances; {
		d.fill()
		symbol := d.literals.next(d)
		value, repeat := uint8(0), 1
		switch {
		case symbol < 0:
			return errDamaged
		case symbol < 16:
			value = uint8(symbol)
		case symbol == 16:
			if i == 0 {
				return errDamaged
			}
			value, repeat = lengths[i-1], 3+d.take(2)
		case symbol == 17:
			repeat = 3 + d.take(3)
		default:
			repeat = 11 + d.take(7)
		}
		if d.count < 0 {
			return errShort
		}
		if i+repeat > literals+distances {
			return errDamaged
		}
		for ; repeat > 0; repeat-- {
			lengths[i] = value
			i++
		}
	}
	if lengths[256] == 0 || !d.literals.build(lengths[:literals]) || !d.distances.build(lengths[literals:literals+distances]) {
		return errDamaged
	}
	return nil
}

const (
	maxBits  = 15
	fastBits = 10
)

// table decodes Huffman codes: short ones with one look-up, long ones bit by bit.
type table struct {
	fast    [1 << fastBits]uint16 // symbol<<4 | length, 0 if the code is longer
	count   [maxBits + 1]int      // Number of codes with this length
	symbols [288]uint16           // Symbols in the order of their codes
}

// build returns false if the lengths do not describe a usable code.
func (t *table) build(lengths []uint8) bool {
	t.fast = [1 << fastBits]uint16{}
	t.count = [maxBits + 1]int{}
	longest := 0
	for _, n := range lengths {
		t.count[n]++
		if int(n) > longest {
			longest = int(n)
		}
	}
	t.count[0] = 0
	left := 1
	for n := 1; n <= maxBits; n++ {
		if left = left<<1 - t.count[n]; left < 0 {
			return false // More codes than possible
		}
	}
	if left > 0 && longest > 1 {
		return false // Unused codes are only allowed if there is at most one code
	}
	var start, code [maxBits + 2]int
	for n := 1; n <= maxBits; n++ {
		start[n+1] = start[n] + t.count[n]
		code[n+1] = (code[n] + t.count[n]) << 1
	}
	for symbol, n := range lengths {
		if n == 0 {
			continue
		}
		t.symbols[start[n]] = uint16(symbol)
		start[n]++
		if n <= fastBits {
			reversed := 0 // Codes stand in the data with their highest bit first
			for i := 0; i < int(n); i++ {
				reversed |= code[n] >> uint(i) & 1 << (uint(n) - 1 - uint(i))
			}
			for i := reversed; i < len(t.fast); i += 1 << n {
				t.fast[i] = uint16(symbol)<<4 | uint16(n)
			}
		}
		code[n]++
	}
	return true
}

// next returns the next symbol or -1 if the code does not exist.
func (t *table) next(d *decoder) int {
	if entry := t.fast[d.bits&(1<<fastBits-1)]; entry != 0 {
		n := uint(entry & 15)
		d.bits >>= n
		d.count -= int(n)
		return int(entry >> 4)
	}
	code, first, index := 0, 0, 0
	for n := 1; n <= maxBits; n++ {
		code |= int(d.bits>>uint(n-1)) & 1
		if code-first < t.count[n] {
			d.take(n)
			return int(t.symbols[index+code-first])
		}
		index += t.count[n]
		first = (first + t.count[n]) << 1
		code <<= 1
	}
	return -1
}

var fixedLiterals, fixedDistances = fixedTables()

func fixedTables() (literals, distances table) {
	var lengths [288]uint8
	for i := range lengths {
		switch {
		case i < 144:
			lengths[i] = 8
		case i < 256:
			lengths[i] = 9
		case i < 280:
			lengths[i] = 7
		default:
			lengths[i] = 8
		}
	}
	literals.build(lengths[:])
	var short [32]uint8
	for i := range short {
		short[i] = 5
	}
	distances.build(short[:])
	return literals, distances
}

func adler32(data []byte) uint32 {
	a, b := uint32(1), uint32(0)
	for len(data) > 0 {
		part := data
		if len(part) > 5552 { // As many bytes as fit before the sums overflow
			part = part[:5552]
		}
		data = data[len(part):]
		for _, v := range part {
			a += uint32(v)
			b += a
		}
		a %= 65521
		b %= 65521
	}
	return b<<16 | a
}
