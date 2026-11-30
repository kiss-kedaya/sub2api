package payment

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) {
	return 0, f.err
}

func TestGenerateRandomOrderID_BoundsAndSpread(t *testing.T) {
	const samples = 256
	const jsMaxSafeInteger int64 = (1 << 53) - 1

	seen := make(map[int64]struct{}, samples)
	consecutiveIncrements := 0
	var prev int64

	for i := 0; i < samples; i++ {
		id, err := GenerateRandomOrderID()
		require.NoError(t, err)
		require.GreaterOrEqual(t, id, RandomOrderIDMin)
		require.LessOrEqual(t, id, RandomOrderIDMax)
		require.LessOrEqual(t, id, jsMaxSafeInteger)
		if i > 0 && id == prev+1 {
			consecutiveIncrements++
		}
		prev = id
		seen[id] = struct{}{}
	}

	// Uniform 10-digit IDs over 9e9 values should be non-sequential and almost all distinct.
	require.Greater(t, len(seen), samples-3)
	require.Less(t, consecutiveIncrements, 3)
}

func TestGenerateRandomOrderIDFrom_EdgeAndError(t *testing.T) {
	zeroBytes := bytes.NewReader(make([]byte, 32))
	id, err := generateRandomOrderIDFrom(zeroBytes)
	require.NoError(t, err)
	require.Equal(t, RandomOrderIDMin, id)

	_, err = generateRandomOrderIDFrom(nil)
	require.ErrorContains(t, err, "nil entropy reader")

	boom := errors.New("entropy unavailable")
	_, err = generateRandomOrderIDFrom(failingReader{err: boom})
	require.ErrorIs(t, err, boom)
}
