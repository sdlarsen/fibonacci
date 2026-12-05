// Package fibonacci computes Fibonacci sequences using arbitrary-precision integers.
package fibonacci

import (
	"context"
	"errors"
	"math/big"
)

// ErrNegativeInput is returned when a caller requests a negative sequence length.
var ErrNegativeInput = errors.New("n must be non-negative")

const cancelCheckInterval = 256

// Sequence returns the first n Fibonacci numbers starting from 0.
// For n == 0, it returns a non-nil empty slice so JSON marshaling yields [].
func Sequence(ctx context.Context, n int) ([]*big.Int, error) {
	if n < 0 {
		return nil, ErrNegativeInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n == 0 {
		return []*big.Int{}, nil
	}

	seq := make([]*big.Int, n)
	seq[0] = big.NewInt(0)
	if n == 1 {
		return seq, nil
	}

	seq[1] = big.NewInt(1)
	for i := 2; i < n; i++ {
		if i%cancelCheckInterval == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		seq[i] = new(big.Int).Add(seq[i-1], seq[i-2])
	}

	return seq, nil
}
