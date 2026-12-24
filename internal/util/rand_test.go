package util

import (
	"testing"
)

func TestShuffle(t *testing.T) {
	arr := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	Shuffle(len(arr), func(i, j int) {
		arr[i], arr[j] = arr[j], arr[i]
	})
	if len(arr) != 10 {
		t.Errorf("Expected array length 10, got %d", len(arr))
	}
}

func TestFastRand(t *testing.T) {
	n := 10
	res := FastRand(n)
	if res < 0 || res >= n {
		t.Errorf("Expected result between 0 and %d, got %d", n-1, res)
	}
}

func TestFastRand64(t *testing.T) {
	const big int64 = 1 << 40
	var seenLarge bool
	for i := 0; i < 100; i++ {
		for _, n := range []int64{10, 3_000_000_000, big} {
			res := FastRand64(n)
			if res < 0 || res >= n {
				t.Fatalf("Expected result between 0 and %d, got %d", n-1, res)
			}
			if n == big && res > 1<<31-1 {
				seenLarge = true
			}
		}
	}
	if !seenLarge {
		t.Fatalf("Expected FastRand64(%d) to produce a value above int32 max", big)
	}
}

func TestRandomBytes(t *testing.T) {
	val := RandomBytes()
	if len(val) != 24 {
		t.Errorf("Expected length 24, got %d", len(val))
	}
}
