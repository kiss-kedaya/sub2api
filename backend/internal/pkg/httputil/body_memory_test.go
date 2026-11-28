package httputil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"testing/iotest"
)

type bodyReaderOnly struct{ io.Reader }

type flakyEmptyReadReader struct {
	data  []byte
	step  int
	calls int
}

func (r *flakyEmptyReadReader) Read(p []byte) (int, error) {
	r.calls++
	if r.calls%2 == 1 {
		return 0, nil
	}
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.step
	if n <= 0 || n > len(p) {
		n = len(p)
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p[:n], r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func TestReadRequestBodyChunksPreservesContent(t *testing.T) {
	for _, size := range []int{0, 1, 512, 513, 1 << 20, (2 << 20) + 17} {
		body := bytes.Repeat([]byte{'x'}, size)
		for _, declared := range []int64{-1, 0, 1, int64(size), 1 << 40} {
			t.Run(fmt.Sprintf("size_%d_length_%d", size, declared), func(t *testing.T) {
				req := &http.Request{Body: io.NopCloser(bodyReaderOnly{bytes.NewReader(body)}), ContentLength: declared, Header: make(http.Header)}
				got, err := ReadRequestBodyWithPrealloc(req)
				if err != nil || !bytes.Equal(got, body) {
					t.Fatalf("body was lost or changed: %v", err)
				}
			})
		}
	}
}

func TestReadRequestBodyChunksPreservesReadErrors(t *testing.T) {
	for _, readErr := range []error{io.ErrUnexpectedEOF, errors.New("connection reset")} {
		reader := io.MultiReader(bytes.NewReader([]byte("partial")), iotest.ErrReader(readErr))
		req := &http.Request{Body: io.NopCloser(reader), ContentLength: 100, Header: make(http.Header)}
		got, err := ReadRequestBodyWithPrealloc(req)
		if !errors.Is(err, readErr) || got != nil {
			t.Fatalf("truncated body accepted: body=%q err=%v", got, err)
		}
	}
}

func TestReadRequestBodyChunksPreservesMaxBytesReader(t *testing.T) {
	body := bytes.Repeat([]byte{'x'}, (2<<20)+1)
	req := &http.Request{Body: http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(body)), 2<<20), ContentLength: int64(len(body)), Header: make(http.Header)}
	got, err := ReadRequestBodyWithPrealloc(req)
	var limitErr *http.MaxBytesError
	if !errors.As(err, &limitErr) || limitErr.Limit != 2<<20 || got != nil {
		t.Fatalf("body limit changed: len=%d err=%v", len(got), err)
	}
}

func TestReadRequestBodyChunksMaxBytesReaderOnProbeBoundary(t *testing.T) {
	// Declared Content-Length matches the limit, while the actual stream has 1 extra byte.
	const limit = 4096
	body := bytes.Repeat([]byte{'a'}, limit+1)
	req := &http.Request{
		Body:          http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(body)), limit),
		ContentLength: limit,
		Header:        make(http.Header),
	}
	got, err := ReadRequestBodyWithPrealloc(req)
	var limitErr *http.MaxBytesError
	if !errors.As(err, &limitErr) || limitErr.Limit != limit || got != nil {
		t.Fatalf("expected MaxBytesError on probe boundary, got len=%d err=%v", len(got), err)
	}
}

func TestReadRequestBodyChunksReturnsStandaloneExactSizedSlice(t *testing.T) {
	sizes := []int{0, 1, 511, 512, 513, requestBodyReadChunkSize - 1, requestBodyReadChunkSize, requestBodyReadChunkSize + 1, 200 << 10, 1 << 20, (2 << 20) + 17}
	for _, size := range sizes {
		body := make([]byte, size)
		for i := range body {
			body[i] = byte('a' + (i % 26))
		}
		for _, declared := range []int64{-1, 0, 1, int64(size), int64(size) * 4, 1 << 40} {
			t.Run(fmt.Sprintf("size_%d_length_%d", size, declared), func(t *testing.T) {
				req := &http.Request{
					Body:          io.NopCloser(bodyReaderOnly{bytes.NewReader(body)}),
					ContentLength: declared,
					Header:        make(http.Header),
				}
				got, err := ReadRequestBodyWithPrealloc(req)
				if err != nil || !bytes.Equal(got, body) {
					t.Fatalf("body mismatch: len=%d want=%d err=%v", len(got), len(body), err)
				}
				if cap(got) != len(got) {
					t.Fatalf("expected exact-sized slice cap==len, got len=%d cap=%d", len(got), cap(got))
				}
			})
		}
	}
}

func TestReadRequestBodyChunksHandlesZeroByteReads(t *testing.T) {
	body := bytes.Repeat([]byte("chunked-json-payload"), 4000) // ~80 KiB (> 1 pooled chunk)
	for _, declared := range []int64{-1, int64(len(body)), int64(len(body) - 10), int64(len(body) + 100)} {
		req := &http.Request{
			Body:          io.NopCloser(&flakyEmptyReadReader{data: body, step: 1024}),
			ContentLength: declared,
			Header:        make(http.Header),
		}
		got, err := ReadRequestBodyWithPrealloc(req)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("declared=%d: len=%d want=%d err=%v", declared, len(got), len(body), err)
		}
		if cap(got) != len(got) {
			t.Fatalf("declared=%d: expected exact cap, got len=%d cap=%d", declared, len(got), cap(got))
		}
	}
}

func TestReadRequestBodyChunksConcurrentPoolIsolation(t *testing.T) {
	const workers = 16
	const iterations = 40
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			fill := byte('A' + (id % 26))
			sizes := []int{128, requestBodyReadChunkSize, (200 << 10) + id*17, (1 << 20) + 4096 + id}
			for i := 0; i < iterations; i++ {
				sz := sizes[(id+i)%len(sizes)]
				src := bytes.Repeat([]byte{fill}, sz)
				declared := int64(-1)
				switch (id + i) % 3 {
				case 0:
					declared = int64(sz)
				case 1:
					declared = 16 // force exact-hint -> pooled fallback
				}
				req := &http.Request{
					Body:          io.NopCloser(bodyReaderOnly{bytes.NewReader(src)}),
					ContentLength: declared,
					Header:        make(http.Header),
				}
				got, err := ReadRequestBodyWithPrealloc(req)
				if err != nil {
					t.Errorf("worker %d iter %d read failed: %v", id, i, err)
					return
				}
				if !bytes.Equal(got, src) {
					t.Errorf("worker %d iter %d body corrupted (len=%d want=%d)", id, i, len(got), len(src))
					return
				}
				// Mutate returned slice aggressively to ensure it never aliases a pooled chunk.
				for j := 0; j < len(got); j += 4096 {
					got[j] ^= 0xff
				}
			}
		}(w)
	}
	wg.Wait()
}

func BenchmarkReadRequestBodyChunked(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"10KB", 10 << 10},
		{"200KB", 200 << 10},
		{"2MB", 2 << 20},
	} {
		b.Run(tc.name, func(b *testing.B) {
			body := bytes.Repeat([]byte{'x'}, tc.size)
			b.ReportAllocs()
			b.SetBytes(int64(tc.size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req := &http.Request{
					Body:          io.NopCloser(bodyReaderOnly{bytes.NewReader(body)}),
					ContentLength: -1,
					Header:        make(http.Header),
				}
				got, err := ReadRequestBodyWithPrealloc(req)
				if err != nil || len(got) != tc.size {
					b.Fatalf("chunked read failed: len=%d err=%v", len(got), err)
				}
			}
		})
	}
}

func BenchmarkReadLargeBody(b *testing.B) {
	for _, size := range []int{512 << 10, 69 << 20} {
		b.Run(fmt.Sprintf("bytes_%d", size), func(b *testing.B) {
			body := bytes.Repeat([]byte{'x'}, size)
			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req := &http.Request{Body: io.NopCloser(bodyReaderOnly{bytes.NewReader(body)}), ContentLength: int64(size), Header: make(http.Header)}
				got, err := ReadRequestBodyWithPrealloc(req)
				if err != nil || !bytes.Equal(got, body) {
					b.Fatalf("body changed: %v", err)
				}
			}
		})
	}
}
