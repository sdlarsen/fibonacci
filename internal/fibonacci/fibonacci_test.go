package fibonacci_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/sdlarsen/fibonacci/internal/fibonacci"
)

func TestSequence(t *testing.T) {
	tests := []struct {
		name    string
		n       int
		wantLen int
		want    []string
		wantErr error
	}{
		{
			name:    "negative one",
			n:       -1,
			wantErr: fibonacci.ErrNegativeInput,
		},
		{
			name:    "large negative",
			n:       -100,
			wantErr: fibonacci.ErrNegativeInput,
		},
		{
			name:    "zero",
			n:       0,
			wantLen: 0,
			want:    []string{},
		},
		{
			name:    "one",
			n:       1,
			wantLen: 1,
			want:    []string{"0"},
		},
		{
			name:    "two",
			n:       2,
			wantLen: 2,
			want:    []string{"0", "1"},
		},
		{
			name:    "five",
			n:       5,
			wantLen: 5,
			want:    []string{"0", "1", "1", "2", "3"},
		},
		{
			name:    "ten",
			n:       10,
			wantLen: 10,
			want:    []string{"0", "1", "1", "2", "3", "5", "8", "13", "21", "34"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fibonacci.Sequence(context.Background(), tc.n)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				return
			}
			if got == nil {
				t.Fatal("expected non-nil slice")
			}
			if len(got) != tc.wantLen {
				t.Fatalf("len = %d, want %d", len(got), tc.wantLen)
			}
			for i, w := range tc.want {
				if got[i].String() != w {
					t.Fatalf("got[%d] = %s, want %s", i, got[i].String(), w)
				}
			}
		})
	}
}

func TestSequenceBoundaryValues(t *testing.T) {
	seq30, err := fibonacci.Sequence(context.Background(), 30)
	if err != nil {
		t.Fatalf("Sequence(30) err: %v", err)
	}
	if len(seq30) != 30 || seq30[29].String() != "514229" {
		t.Fatalf("F(29) = %s, want 514229", seq30[29].String())
	}

	// F(78) = 8944394323791464 is the largest Fibonacci number within IEEE-754 Number.MAX_SAFE_INTEGER (2^53 - 1).
	seq79, err := fibonacci.Sequence(context.Background(), 79)
	if err != nil {
		t.Fatalf("Sequence(79) err: %v", err)
	}
	if len(seq79) != 79 || seq79[78].String() != "8944394323791464" {
		t.Fatalf("F(78) = %s, want 8944394323791464", seq79[78].String())
	}
	maxSafeInt := big.NewInt(1 << 53)
	if seq79[78].Cmp(maxSafeInt) >= 0 {
		t.Fatalf("expected F(78) < 2^53, got %s", seq79[78].String())
	}

	// F(94) = 19740274219868223167 exceeds uint64 max (18446744073709551615).
	seq95, err := fibonacci.Sequence(context.Background(), 95)
	if err != nil {
		t.Fatalf("Sequence(95) err: %v", err)
	}
	if seq95[94].String() != "19740274219868223167" {
		t.Fatalf("F(94) = %s, want 19740274219868223167", seq95[94].String())
	}
}

func TestSequenceJSONMarshaling(t *testing.T) {
	seq0, err := fibonacci.Sequence(context.Background(), 0)
	if err != nil {
		t.Fatalf("Sequence(0) err: %v", err)
	}
	raw0, err := json.Marshal(seq0)
	if err != nil {
		t.Fatalf("marshal n=0: %v", err)
	}
	if string(raw0) != "[]" {
		t.Fatalf("JSON for n=0 = %s, want []", raw0)
	}

	seq5, err := fibonacci.Sequence(context.Background(), 5)
	if err != nil {
		t.Fatalf("Sequence(5) err: %v", err)
	}
	raw5, err := json.Marshal(seq5)
	if err != nil {
		t.Fatalf("marshal n=5: %v", err)
	}
	if string(raw5) != "[0,1,1,2,3]" {
		t.Fatalf("JSON for n=5 = %s, want [0,1,1,2,3]", raw5)
	}
}

func TestSequenceCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := fibonacci.Sequence(ctx, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func FuzzSequence(f *testing.F) {
	for _, seed := range []int{-5, -1, 0, 1, 2, 5, 30, 79} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, n int) {
		if n > 200 {
			n = 200
		}
		if n < -200 {
			n = -200
		}
		seq, err := fibonacci.Sequence(context.Background(), n)
		if n < 0 {
			if !errors.Is(err, fibonacci.ErrNegativeInput) {
				t.Fatalf("n=%d: expected ErrNegativeInput, got %v", n, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("n=%d: unexpected error: %v", n, err)
		}
		if len(seq) != n {
			t.Fatalf("n=%d: len=%d", n, len(seq))
		}
		for i := 2; i < len(seq); i++ {
			want := new(big.Int).Add(seq[i-1], seq[i-2])
			if seq[i].Cmp(want) != 0 {
				t.Fatalf("n=%d index %d: got %s, want %s", n, i, seq[i], want)
			}
		}
	})
}

func BenchmarkSequence30(b *testing.B) {
	ctx := context.Background()
	for b.Loop() {
		if _, err := fibonacci.Sequence(ctx, 30); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSequence79(b *testing.B) {
	ctx := context.Background()
	for b.Loop() {
		if _, err := fibonacci.Sequence(ctx, 79); err != nil {
			b.Fatal(err)
		}
	}
}
