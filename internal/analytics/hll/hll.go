// Package hll is a HyperLogLog cardinality sketch: an estimate of how many
// distinct 64-bit hashes were added, in a fixed amount of memory, with unions.
// Analytics uses it for unique visitors (plan D3, roadmap X5: in-house rather than
// a dependency). Precision p gives 2^p registers and a standard error of about
// 1.04/sqrt(2^p): p=14 is 0.8 % in 16 KiB, p=10 is 3.3 % in 1 KiB.
//
// Serialised form: one byte p, one byte mode, then either the 2^p register bytes
// (dense) or a count and (index delta, register) pairs (sparse, used while that is
// smaller). Empty and near-empty sketches cost a few bytes.
package hll

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
)

const (
	// MinPrecision and MaxPrecision bound p.
	MinPrecision = 4
	MaxPrecision = 18

	modeDense  = 0
	modeSparse = 1
)

// ErrPrecision is returned when two sketches of different precision are combined.
var ErrPrecision = errors.New("hll: sketches have different precision")

// Sketch is a HyperLogLog sketch. The zero value is not usable; call New.
type Sketch struct {
	p   uint8
	reg []uint8
}

// New returns an empty sketch of precision p.
func New(p uint8) (*Sketch, error) {
	if p < MinPrecision || p > MaxPrecision {
		return nil, fmt.Errorf("hll: precision %d outside %d..%d", p, MinPrecision, MaxPrecision)
	}
	return &Sketch{p: p, reg: make([]uint8, 1<<p)}, nil
}

// Precision reports p.
func (s *Sketch) Precision() uint8 { return s.p }

// Add records one hashed element. The hash must be well mixed (a truncated
// SHA-256 is): the high p bits pick a register and the rest give the rank.
func (s *Sketch) Add(hash uint64) {
	idx := hash >> (64 - s.p)
	w := hash<<s.p | 1<<(s.p-1) // guarantees a set bit, so rank is bounded
	rank := uint8(bits.LeadingZeros64(w) + 1)
	if rank > s.reg[idx] {
		s.reg[idx] = rank
	}
}

// Estimate returns the estimated number of distinct elements added, using the
// raw HyperLogLog estimate with the linear-counting correction for small counts.
func (s *Sketch) Estimate() float64 {
	m := float64(len(s.reg))
	var sum float64
	zeros := 0
	for _, r := range s.reg {
		sum += math.Ldexp(1, -int(r))
		if r == 0 {
			zeros++
		}
	}
	est := alpha(len(s.reg)) * m * m / sum
	if est <= 2.5*m && zeros > 0 {
		return m * math.Log(m/float64(zeros))
	}
	return est
}

func alpha(m int) float64 {
	switch {
	case m <= 16:
		return 0.673
	case m <= 32:
		return 0.697
	case m <= 64:
		return 0.709
	}
	return 0.7213 / (1 + 1.079/float64(m))
}

// Merge sets s to the union of s and o. Both must have the same precision.
func (s *Sketch) Merge(o *Sketch) error {
	if o == nil {
		return nil
	}
	if s.p != o.p {
		return ErrPrecision
	}
	for i, r := range o.reg {
		if r > s.reg[i] {
			s.reg[i] = r
		}
	}
	return nil
}

// Clone returns an independent copy.
func (s *Sketch) Clone() *Sketch {
	c := &Sketch{p: s.p, reg: make([]uint8, len(s.reg))}
	copy(c.reg, s.reg)
	return c
}

// Marshal encodes the sketch, choosing the smaller of dense and sparse.
func (s *Sketch) Marshal() []byte {
	var sparse []byte
	n := 0
	last := 0
	var tmp [binary.MaxVarintLen64]byte
	for i, r := range s.reg {
		if r == 0 {
			continue
		}
		n++
		k := binary.PutUvarint(tmp[:], uint64(i-last))
		sparse = append(sparse, tmp[:k]...)
		sparse = append(sparse, r)
		last = i
	}
	head := binary.PutUvarint(tmp[:], uint64(n))
	if 2+head+len(sparse) < 2+len(s.reg) {
		out := make([]byte, 0, 2+head+len(sparse))
		out = append(out, s.p, modeSparse)
		out = append(out, tmp[:head]...)
		return append(out, sparse...)
	}
	out := make([]byte, 0, 2+len(s.reg))
	out = append(out, s.p, modeDense)
	return append(out, s.reg...)
}

// Unmarshal decodes a sketch written by Marshal.
func Unmarshal(b []byte) (*Sketch, error) {
	if len(b) < 2 {
		return nil, errors.New("hll: sketch too short")
	}
	s, err := New(b[0])
	if err != nil {
		return nil, err
	}
	switch b[1] {
	case modeDense:
		if len(b)-2 != len(s.reg) {
			return nil, fmt.Errorf("hll: dense sketch has %d registers, want %d", len(b)-2, len(s.reg))
		}
		copy(s.reg, b[2:])
	case modeSparse:
		n, k := binary.Uvarint(b[2:])
		if k <= 0 {
			return nil, errors.New("hll: bad sparse count")
		}
		rest := b[2+k:]
		idx := 0
		for range n {
			d, j := binary.Uvarint(rest)
			if j <= 0 || len(rest) < j+1 {
				return nil, errors.New("hll: truncated sparse sketch")
			}
			idx += int(d)
			if idx < 0 || idx >= len(s.reg) {
				return nil, errors.New("hll: sparse index out of range")
			}
			s.reg[idx] = rest[j]
			rest = rest[j+1:]
		}
		if len(rest) != 0 {
			return nil, errors.New("hll: trailing bytes after sparse sketch")
		}
	default:
		return nil, fmt.Errorf("hll: unknown mode %d", b[1])
	}
	return s, nil
}

// UnionEstimate returns the estimate of the union of the given sketches without
// changing them. Nil entries are skipped; no sketches gives 0.
func UnionEstimate(sketches ...*Sketch) (float64, error) {
	var acc *Sketch
	for _, s := range sketches {
		if s == nil {
			continue
		}
		if acc == nil {
			acc = s.Clone()
			continue
		}
		if err := acc.Merge(s); err != nil {
			return 0, err
		}
	}
	if acc == nil {
		return 0, nil
	}
	return acc.Estimate(), nil
}
