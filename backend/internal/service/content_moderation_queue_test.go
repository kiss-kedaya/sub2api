package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"
)

func TestContentModerationIdleServiceDoesNotReserveQueueOrWorkers(t *testing.T) {
	svc := NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil)
	if reserved := cap(svc.asyncQueueOf()); reserved != 0 {
		t.Fatalf("new ContentModerationService reserved a %d-slot task queue (%d bytes) before any enqueue, want none",
			reserved, reserved*int(unsafe.Sizeof(contentModerationTask{})))
	}
	if svc.workersStarted {
		t.Fatal("idle service must not start worker goroutines before first enqueue")
	}

	repo := &contentModerationTestRepo{}
	svcWithRepos := NewContentModerationService(&contentModerationTestSettingRepo{values: map[string]string{}}, repo, nil, nil, nil, nil, nil, nil)
	t.Cleanup(svcWithRepos.Stop)
	if svcWithRepos.asyncQueueOf() != nil {
		t.Fatal("idle service with repos must not allocate asyncQueue before first enqueue")
	}
	if svcWithRepos.workersStarted {
		t.Fatal("idle service with repos must not start 32 workers before first enqueue")
	}
}

func TestContentModerationQueueStartsSmallAndGrowsToQueueSize(t *testing.T) {
	small := defaultContentModerationConfig()
	small.QueueSize = 8
	svc := NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil)
	for i := range 20 {
		svc.enqueueAsync(ContentModerationCheckInput{}, small, ContentModerationInput{}, fmt.Sprintf("bounded-%d", i))
	}
	if got := cap(svc.asyncQueueOf()); got != 8 {
		t.Fatalf("first queue capacity for QueueSize=8 = %d, want 8", got)
	}
	if got := svc.asyncEnqueued.Load(); got != 8 {
		t.Fatalf("asyncEnqueued = %d, want 8", got)
	}
	if got := svc.asyncDropped.Load(); got != 12 {
		t.Fatalf("asyncDropped = %d, want 12", got)
	}
	svc.enqueueRecord(ContentModerationCheckInput{}, small, &ContentModerationLog{RequestID: "over-limit"}, "", false, false)
	if got := svc.asyncDropped.Load(); got != 13 {
		t.Fatalf("asyncDropped after record over limit = %d, want 13", got)
	}

	cfg := defaultContentModerationConfig()
	cfg.QueueSize = 100
	grown := NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil)
	for i := range contentModerationInitialQueueCapacity {
		grown.enqueueAsync(ContentModerationCheckInput{}, cfg, ContentModerationInput{}, fmt.Sprintf("fill-%d", i))
	}
	if got := cap(grown.asyncQueueOf()); got != contentModerationInitialQueueCapacity {
		t.Fatalf("capacity before growth = %d, want %d", got, contentModerationInitialQueueCapacity)
	}
	grown.enqueueAsync(ContentModerationCheckInput{}, cfg, ContentModerationInput{}, "grow")
	if got := cap(grown.asyncQueueOf()); got != 100 {
		t.Fatalf("capacity after growth = %d, want 100", got)
	}
	if got := len(grown.asyncQueueOf()); got != contentModerationInitialQueueCapacity+1 {
		t.Fatalf("len after growth = %d, want %d", got, contentModerationInitialQueueCapacity+1)
	}

	// Raising QueueSize at runtime allows previously full queue to grow further.
	raised := defaultContentModerationConfig()
	raised.QueueSize = 256
	for i := range 156 {
		grown.enqueueAsync(ContentModerationCheckInput{}, raised, ContentModerationInput{}, fmt.Sprintf("raised-%d", i))
	}
	if got := len(grown.asyncQueueOf()); got != contentModerationInitialQueueCapacity+1+156 {
		t.Fatalf("len after raised growth = %d, want %d", got, contentModerationInitialQueueCapacity+1+156)
	}

	// Zero-value service ignores enqueues with no drop/enqueue side effects.
	zero := &ContentModerationService{}
	zero.enqueueAsync(ContentModerationCheckInput{}, small, ContentModerationInput{}, "zero")
	zero.enqueueRecord(ContentModerationCheckInput{}, small, &ContentModerationLog{RequestID: "zero"}, "", false, false)
	if zero.asyncEnqueued.Load() != 0 || zero.asyncDropped.Load() != 0 || zero.asyncQueueOf() != nil {
		t.Fatalf("zero-value service must ignore enqueues")
	}
	if _, ok := zero.dequeueAsyncTask(context.Background(), time.Millisecond); ok {
		t.Fatal("zero-value service dequeue must return false")
	}
}

func TestContentModerationQueueConcurrentProducersAndConsumersExactlyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil)
		cfg := defaultContentModerationConfig()
		cfg.QueueSize = 4096

		const producerCount = 8
		const perProducer = 200
		const consumerCount = 4
		const total = producerCount * perProducer

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var mu sync.Mutex
		received := make(map[string]int, total)
		consumersDone := make(chan struct{}, consumerCount)
		release := make(chan struct{})

		for range consumerCount {
			go func() {
				defer func() { consumersDone <- struct{}{} }()
				<-release
				for {
					task, ok := svc.dequeueAsyncTask(ctx, time.Minute)
					if !ok {
						return
					}
					mu.Lock()
					received[task.inputHash]++
					mu.Unlock()
				}
			}()
		}
		synctest.Wait()

		var producers sync.WaitGroup
		for p := range producerCount {
			producers.Add(1)
			go func(producer int) {
				defer producers.Done()
				for i := range perProducer {
					svc.enqueueAsync(ContentModerationCheckInput{}, cfg, ContentModerationInput{}, fmt.Sprintf("p%d-%d", producer, i))
				}
			}(p)
		}
		producers.Wait()

		if got := svc.asyncEnqueued.Load(); got != total {
			t.Fatalf("asyncEnqueued = %d, want %d", got, total)
		}
		if got := svc.asyncDropped.Load(); got != 0 {
			t.Fatalf("asyncDropped = %d, want 0", got)
		}
		if got := cap(svc.asyncQueueOf()); got <= contentModerationInitialQueueCapacity {
			t.Fatalf("capacity = %d, want > %d", got, contentModerationInitialQueueCapacity)
		}

		close(release)
		synctest.Wait()

		mu.Lock()
		unique := len(received)
		duplicates := 0
		for _, count := range received {
			if count > 1 {
				duplicates += count - 1
			}
		}
		mu.Unlock()
		if unique != total || duplicates != 0 || len(svc.asyncQueueOf()) != 0 {
			t.Fatalf("unique=%d want=%d duplicates=%d stranded=%d", unique, total, duplicates, len(svc.asyncQueueOf()))
		}

		cancel()
		for range consumerCount {
			<-consumersDone
		}
	})
}

func TestContentModerationWorkerConsumesConcurrentQueue(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.WorkerCount = 4
	cfg.QueueSize = 4096
	svc, repo := newContentModerationModelFilterTestService(t, cfg)
	t.Cleanup(svc.Stop)

	const producers = 4
	const perProducer = 100
	const total = producers * perProducer
	var group sync.WaitGroup
	for p := range producers {
		group.Add(1)
		go func(producer int) {
			defer group.Done()
			for i := range perProducer {
				svc.enqueueRecord(
					ContentModerationCheckInput{},
					cfg,
					&ContentModerationLog{
						RequestID: fmt.Sprintf("worker-%d-%d", producer, i),
						Mode:      ContentModerationModePreBlock,
						Action:    ContentModerationActionAllow,
					},
					"",
					false,
					false,
				)
			}
		}(p)
	}
	group.Wait()

	deadline := time.Now().Add(10 * time.Second)
	for svc.asyncProcessed.Load() < total && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if got := svc.asyncEnqueued.Load(); got != total {
		t.Fatalf("asyncEnqueued = %d, want %d", got, total)
	}
	if got := svc.asyncProcessed.Load(); got != total {
		t.Fatalf("asyncProcessed = %d, want %d", got, total)
	}
	logs := repo.snapshotLogs()
	if len(logs) != total {
		t.Fatalf("persisted logs = %d, want %d", len(logs), total)
	}
	seen := make(map[string]struct{}, len(logs))
	for _, entry := range logs {
		if _, dup := seen[entry.RequestID]; dup {
			t.Fatalf("duplicate persisted request id %q", entry.RequestID)
		}
		seen[entry.RequestID] = struct{}{}
	}
}

type contentModerationBlockingLogRepo struct {
	*contentModerationTestRepo
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *contentModerationBlockingLogRepo) CreateLog(ctx context.Context, log *ContentModerationLog) error {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return r.contentModerationTestRepo.CreateLog(ctx, log)
}

func stopModerationInBackground(svc *ContentModerationService, times int) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		for range times {
			svc.Stop()
		}
		close(done)
	}()
	return done
}

func requireModerationStopReturns(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("Stop did not return within 5s on %s", what)
	}
}

func TestContentModerationStopEndsBackgroundGoroutines(t *testing.T) {
	cfg := defaultContentModerationConfig()
	cfg.Enabled = true
	cfg.Mode = ContentModerationModePreBlock
	cfg.WorkerCount = 2
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	repo := &contentModerationBlockingLogRepo{
		contentModerationTestRepo: &contentModerationTestRepo{},
		entered:                   make(chan struct{}),
		release:                   make(chan struct{}),
	}
	releaseTask := sync.OnceFunc(func() { close(repo.release) })
	t.Cleanup(releaseTask)

	svc := NewContentModerationService(
		&contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: string(rawCfg),
		}},
		repo,
		&contentModerationTestHashCache{},
		nil, nil, nil, nil, nil,
	)
	svc.enqueueRecord(ContentModerationCheckInput{}, cfg, &ContentModerationLog{
		RequestID: "stop-in-flight",
		Mode:      ContentModerationModePreBlock,
		Action:    ContentModerationActionAllow,
	}, "", false, false)

	select {
	case <-repo.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no worker picked up the queued task")
	}

	done := stopModerationInBackground(svc, 2)
	select {
	case <-done:
		t.Fatal("Stop returned while a worker was still processing a task")
	case <-time.After(150 * time.Millisecond):
	}
	releaseTask()
	requireModerationStopReturns(t, done, "service with active workers")
	if got := svc.asyncProcessed.Load(); got != 1 {
		t.Fatalf("asyncProcessed = %d, want 1", got)
	}
	if got := len(repo.snapshotLogs()); got != 1 {
		t.Fatalf("persisted logs = %d, want 1", got)
	}

	requireModerationStopReturns(t, stopModerationInBackground(NewContentModerationService(nil, nil, nil, nil, nil, nil, nil, nil), 2), "service without workers")
	requireModerationStopReturns(t, stopModerationInBackground(&ContentModerationService{}, 2), "zero-value service")
	var nilSvc *ContentModerationService
	nilSvc.Stop()
}

func TestContentModerationStopWaitsForRuntimeSnapshotRefresh(t *testing.T) {
	settings := &contentModerationRuntimeSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: runtimeCacheTestConfig(t, "blocked"),
	}}
	svc := runtimeCacheTestService(settings, time.Nanosecond)
	input := runtimeCacheTestInput("blocked")
	if _, err := svc.Check(context.Background(), input); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	releaseRefresh := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseRefresh)
	settings.blockNextMultiple(started, release)

	deadline := time.Now().Add(5 * time.Second)
	for refreshing := false; !refreshing; {
		if time.Now().After(deadline) {
			t.Fatal("runtime snapshot refresh did not start")
		}
		_, _ = svc.Check(context.Background(), input)
		select {
		case <-started:
			refreshing = true
		case <-time.After(time.Millisecond):
		}
	}

	done := stopModerationInBackground(svc, 1)
	select {
	case <-done:
		t.Fatal("Stop returned while runtime snapshot refresh was running")
	case <-time.After(150 * time.Millisecond):
	}
	releaseRefresh()
	requireModerationStopReturns(t, done, "service with in-flight refresh")
}
