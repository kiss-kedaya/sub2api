package oauth

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

const defaultSessionCleanupInterval = 5 * time.Minute

// StartPeriodicCleanup runs fn on every interval tick until stopCh is closed.
func StartPeriodicCleanup(stopCh <-chan struct{}, interval time.Duration, fn func()) {
	if interval <= 0 {
		interval = defaultSessionCleanupInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			fn()
		}
	}
}

// MemorySessionStore is a generic, thread-safe in-memory OAuth session store
// with TTL expiry and periodic background cleanup.
type MemorySessionStore[T any] struct {
	mu        sync.RWMutex
	sessions  map[string]T
	ttl       time.Duration
	createdAt func(T) time.Time
	stopOnce  sync.Once
	stopCh    chan struct{}
}

// NewMemorySessionStore creates a MemorySessionStore and starts its cleanup loop.
func NewMemorySessionStore[T any](ttl time.Duration, createdAt func(T) time.Time) *MemorySessionStore[T] {
	store := &MemorySessionStore[T]{
		sessions:  make(map[string]T),
		ttl:       ttl,
		createdAt: createdAt,
		stopCh:    make(chan struct{}),
	}
	go StartPeriodicCleanup(store.stopCh, defaultSessionCleanupInterval, store.pruneExpired)
	return store
}

// Set stores a session by ID.
func (s *MemorySessionStore[T]) Set(sessionID string, session T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sessionID] = session
}

// Get retrieves a non-expired session by ID.
func (s *MemorySessionStore[T]) Get(sessionID string) (T, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.sessions[sessionID]
	if !ok {
		var zero T
		return zero, false
	}
	if time.Since(s.createdAt(session)) > s.ttl {
		var zero T
		return zero, false
	}
	return session, true
}

// Delete removes a session by ID.
func (s *MemorySessionStore[T]) Delete(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sessionID)
}

// Stop stops the background cleanup goroutine idempotently.
func (s *MemorySessionStore[T]) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
}

// StopCh returns the channel closed when Stop is called.
func (s *MemorySessionStore[T]) StopCh() <-chan struct{} {
	return s.stopCh
}

func (s *MemorySessionStore[T]) pruneExpired() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if time.Since(s.createdAt(session)) > s.ttl {
			delete(s.sessions, id)
		}
	}
}

// GenerateHexToken returns a hex-encoded cryptographically random token of byteLen bytes.
func GenerateHexToken(byteLen int) (string, error) {
	b, err := GenerateRandomBytes(byteLen)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// UnmarshalStringOrObject decodes a JSON value that may be either a bare string
// (handled via setString) or a JSON object (decoded into objectTarget, typically
// a pointer to a non-recursive type alias of the caller's struct).
func UnmarshalStringOrObject(data []byte, setString func(string), objectTarget any) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		setString(s)
		return nil
	}
	return json.Unmarshal(data, objectTarget)
}
