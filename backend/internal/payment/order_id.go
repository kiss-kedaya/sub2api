package payment

import (
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
)

const (
	// RandomOrderIDMin is the smallest generated random payment order ID (10 digits).
	// Starting at 1_000_000_000 keeps newly created order IDs disjoint from
	// legacy sequential IDs and avoids exposing cumulative sales counts while
	// staying well inside PostgreSQL BIGINT and JavaScript Number.MAX_SAFE_INTEGER.
	RandomOrderIDMin int64 = 1_000_000_000
	// RandomOrderIDMax is the largest generated random payment order ID (10 digits).
	RandomOrderIDMax int64 = 9_999_999_999
	// MaxOrderIDAllocationAttempts caps retries when a random order ID collides.
	MaxOrderIDAllocationAttempts = 8
)

var randomOrderIDSpan = big.NewInt(RandomOrderIDMax - RandomOrderIDMin + 1)

// GenerateRandomOrderID returns a cryptographically uniform 10-digit positive
// order ID in [RandomOrderIDMin, RandomOrderIDMax].
func GenerateRandomOrderID() (int64, error) {
	return generateRandomOrderIDFrom(rand.Reader)
}

func generateRandomOrderIDFrom(r io.Reader) (int64, error) {
	if r == nil {
		return 0, fmt.Errorf("generate random order id: nil entropy reader")
	}
	n, err := rand.Int(r, randomOrderIDSpan)
	if err != nil {
		return 0, fmt.Errorf("generate random order id: %w", err)
	}
	return RandomOrderIDMin + n.Int64(), nil
}
