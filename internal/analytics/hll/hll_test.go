package hll

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"testing"
)

// hashOf is a well-mixed 64-bit hash of i, like the visitor ids analytics uses.
func hashOf(i uint64) uint64 {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], i)
	sum := sha256.Sum256(b[:])
	return binary.BigEndian.Uint64(sum[:8])
}

func fill(t *testing.T, p uint8, from, to uint64) *Sketch {
	t.Helper()
	s, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := from; i < to; i++ {
		s.Add(hashOf(i))
	}
	return s
}

func relErr(est, want float64) float64 { return math.Abs(est-want) / want }

func TestEstimateWithinStandardError(t *testing.T) {
	cases := []struct {
		p   uint8
		n   uint64
		tol float64
	}{
		{14, 200000, 0.02},
		{10, 200000, 0.10},
		{14, 120, 0.02}, // small range: linear counting
	}
	for _, c := range cases {
		s := fill(t, c.p, 0, c.n)
		if e := relErr(s.Estimate(), float64(c.n)); e > c.tol {
			t.Errorf("p=%d n=%d: estimate %.0f, error %.2f%% > %.0f%%", c.p, c.n, s.Estimate(), e*100, c.tol*100)
		}
	}
}

func TestDuplicatesDoNotCount(t *testing.T) {
	s := fill(t, 14, 0, 1000)
	if err := s.Merge(fill(t, 14, 0, 1000)); err != nil {
		t.Fatal(err)
	}
	if e := relErr(s.Estimate(), 1000); e > 0.03 {
		t.Fatalf("re-adding the same 1000 elements moved the estimate to %.0f", s.Estimate())
	}
}

func TestUnionIsCorrectNotASum(t *testing.T) {
	// Two periods of 60 000 visitors each, 20 000 of them the same people.
	a := fill(t, 14, 0, 60000)
	b := fill(t, 14, 40000, 100000)
	est, err := UnionEstimate(a, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e := relErr(est, 100000); e > 0.02 {
		t.Fatalf("union estimate %.0f, want about 100000", est)
	}
	if relErr(a.Estimate(), 60000) > 0.02 {
		t.Fatal("UnionEstimate changed its input")
	}
}

func TestMarshalRoundTripDenseAndSparse(t *testing.T) {
	for _, n := range []uint64{0, 5, 3000, 100000} {
		s := fill(t, 14, 0, n)
		b := s.Marshal()
		back, err := Unmarshal(b)
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if back.Estimate() != s.Estimate() {
			t.Fatalf("n=%d: round trip changed the estimate %.3f -> %.3f", n, s.Estimate(), back.Estimate())
		}
		// The encoding never exceeds the dense form.
		if len(b) > 2+(1<<14) {
			t.Fatalf("n=%d: encoding is %d bytes, larger than dense", n, len(b))
		}
	}
}

func TestSparseIsSmallForFewElements(t *testing.T) {
	if got := len(fill(t, 14, 0, 50).Marshal()); got > 200 {
		t.Fatalf("50 elements took %d bytes", got)
	}
}

func TestUnmarshalRejectsDamage(t *testing.T) {
	good := fill(t, 10, 0, 100).Marshal()
	for _, bad := range [][]byte{
		nil,
		{10},
		{10, 9}, // unknown mode
		append([]byte{10, 0}, good[2:len(good)-1]...), // dense with the wrong length
		{10, 1, 1, 200, 5, 9, 9},                      // sparse index beyond 2^10, trailing bytes
	} {
		if _, err := Unmarshal(bad); err == nil {
			t.Errorf("Unmarshal(%v) accepted a damaged sketch", bad)
		}
	}
}

func TestPrecisionMismatchAndBounds(t *testing.T) {
	a, _ := New(10)
	b, _ := New(14)
	if err := a.Merge(b); err != ErrPrecision {
		t.Fatalf("merge across precisions: %v", err)
	}
	if _, err := New(3); err == nil {
		t.Fatal("precision 3 accepted")
	}
	if _, err := New(19); err == nil {
		t.Fatal("precision 19 accepted")
	}
}
