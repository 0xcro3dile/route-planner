package inflate

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// compress uses Go's own zlib, so that the decoder is checked against other code.
func compress(t testing.TB, data []byte, level int) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := zlib.NewWriterLevel(&out, level)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(data)
	w.Close()
	return out.Bytes()
}

func samples() map[string][]byte {
	random := rand.New(rand.NewSource(1))
	noise := make([]byte, 200_000)
	random.Read(noise)
	skewed := make([]byte, 300_000) // Very different frequencies give long Huffman codes
	for i := range skewed {
		skewed[i] = byte(random.ExpFloat64() * 9)
	}
	return map[string][]byte{
		"empty":     {},
		"one byte":  {42},
		"text":      []byte(strings.Repeat("Heilbronn am Neckar, ", 5000)),
		"same byte": bytes.Repeat([]byte{0}, 100_000),
		"noise":     noise,
		"skewed":    skewed,
	}
}

func TestZlibGivesTheOriginalData(t *testing.T) {
	levels := []int{zlib.NoCompression, zlib.BestSpeed, zlib.DefaultCompression, zlib.BestCompression, zlib.HuffmanOnly}
	for name, data := range samples() {
		for _, level := range levels {
			t.Run(fmt.Sprintf("%s level %d", name, level), func(t *testing.T) {
				got, err := Zlib(compress(t, data, level), len(data))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, data) {
					t.Fatal("the data is different after decoding")
				}
			})
		}
	}
}

func TestZlibRefusesAWrongSize(t *testing.T) {
	data := []byte(strings.Repeat("abc", 1000))
	packed := compress(t, data, zlib.DefaultCompression)
	for _, size := range []int{0, len(data) - 1, len(data) + 1} {
		if _, err := Zlib(packed, size); err == nil {
			t.Errorf("size %d instead of %d was accepted", size, len(data))
		}
	}
}

func TestZlibRefusesDamagedData(t *testing.T) {
	for name, data := range samples() {
		packed := compress(t, data, zlib.DefaultCompression)
		for cut := 0; cut < len(packed); cut += 1 + len(packed)/200 {
			if _, err := Zlib(packed[:cut], len(data)); err == nil {
				t.Errorf("%s: only %d of %d bytes were accepted", name, cut, len(packed))
			}
		}
		random := rand.New(rand.NewSource(2))
		for i := 0; i < 300; i++ {
			damaged := bytes.Clone(packed)
			damaged[random.Intn(len(damaged))] ^= 1 << random.Intn(8)
			// A flipped bit can hide in unused bits, but wrong data must never come back without an error
			if got, err := Zlib(damaged, len(data)); err == nil && !bytes.Equal(got, data) {
				t.Errorf("%s: damaged data was accepted", name)
			}
		}
	}
}

func FuzzZlib(f *testing.F) {
	for _, data := range samples() {
		if len(data) < 1000 {
			f.Add(compress(f, data, zlib.DefaultCompression))
		}
	}
	f.Fuzz(func(t *testing.T, packed []byte) {
		Zlib(packed, 1000) // Must not crash
	})
}

func BenchmarkZlib(b *testing.B) {
	data := samples()["skewed"]
	packed := compress(b, data, zlib.DefaultCompression)
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		if _, err := Zlib(packed, len(data)); err != nil {
			b.Fatal(err)
		}
	}
}
