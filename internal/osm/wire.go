package osm

// message reads protobuf data. After an error bad is true and no more data comes.
type message struct {
	data []byte
	bad  bool
}

func (m *message) fail() {
	m.data, m.bad = nil, true
}

func (m *message) more() bool { return len(m.data) > 0 }

func (m *message) varint() uint64 {
	if len(m.data) > 0 && m.data[0] < 128 {
		v := m.data[0]
		m.data = m.data[1:]
		return uint64(v)
	}
	var v uint64
	for i, b := range m.data {
		if i == 10 {
			break
		}
		v |= uint64(b&127) << (7 * uint(i))
		if b < 128 {
			m.data = m.data[i+1:]
			return v
		}
	}
	m.fail()
	return 0
}

// signed reads a "sint" number, where small negative numbers are short too.
func (m *message) signed() int64 {
	v := m.varint()
	return int64(v>>1) ^ -int64(v&1)
}

// field returns the number and the wire type of the next field.
func (m *message) field() (number, wire int) {
	v := m.varint()
	return int(v >> 3), int(v & 7)
}

func (m *message) uint(wire int) uint64 {
	if wire != 0 {
		m.fail()
		return 0
	}
	return m.varint()
}

func (m *message) bytes(wire int) []byte {
	length := m.varint()
	if wire != 2 || length > uint64(len(m.data)) {
		m.fail()
		return nil
	}
	data := m.data[:length]
	m.data = m.data[length:]
	return data
}

func (m *message) skip(wire int) {
	size := 0
	switch wire {
	case 0:
		m.varint()
	case 1:
		size = 8
	case 2:
		m.bytes(wire)
	case 5:
		size = 4
	default:
		m.fail()
	}
	if size > len(m.data) {
		m.fail()
		return
	}
	m.data = m.data[size:]
}
