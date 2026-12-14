package service

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewHashedTimingWheel_InvalidArgs(t *testing.T) {
	noop := func(key, value any) {}
	if _, err := newHashedTimingWheel(0, 10, noop); err == nil {
		t.Fatalf("期望 interval<=0 返回 error")
	}
	if _, err := newHashedTimingWheel(-time.Millisecond, 10, noop); err == nil {
		t.Fatalf("期望 interval<0 返回 error")
	}
	if _, err := newHashedTimingWheel(10*time.Millisecond, 0, noop); err == nil {
		t.Fatalf("期望 numSlots<=0 返回 error")
	}
	if _, err := newHashedTimingWheel(10*time.Millisecond, 10, nil); err == nil {
		t.Fatalf("期望 execute==nil 返回 error")
	}
}

func TestNewTimingWheelService_InitFail_NoPanicAndReturnError(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, _ timingWheelExecute) (*hashedTimingWheel, error) {
		return nil, errors.New("boom")
	}

	svc, err := NewTimingWheelService()
	if err == nil {
		t.Fatalf("期望返回 error，但得到 nil")
	}
	if svc != nil {
		t.Fatalf("期望返回 nil svc，但得到非空")
	}
}

func TestNewTimingWheelService_Success(t *testing.T) {
	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	if svc == nil {
		t.Fatalf("期望 svc 非空，但得到 nil")
	}
	svc.Start()
	svc.Stop()
}

func TestNewTimingWheelService_ExecuteCallbackRunsFunc(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	var captured timingWheelExecute
	newTimingWheel = func(interval time.Duration, numSlots int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		captured = execute
		return original(interval, numSlots, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	if captured == nil {
		t.Fatalf("期望 captured 非空，但得到 nil")
	}

	called := false
	captured("k", func() { called = true })
	if !called {
		t.Fatalf("期望 execute 回调触发传入函数执行")
	}

	svc.Stop()
}

func TestTimingWheelService_Schedule_ExecutesOnce(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 128, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	ch := make(chan struct{}, 1)
	svc.Schedule("once", 30*time.Millisecond, func() { ch <- struct{}{} })

	select {
	case <-ch:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("等待任务执行超时")
	}

	select {
	case <-ch:
		t.Fatalf("任务不应重复执行")
	case <-time.After(80 * time.Millisecond):
	}
}

func TestTimingWheelService_Schedule_MultiRevolutionRounds(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	// 4 slots * 10ms = 40ms per revolution; 110ms spans 2+ revolutions (circle=2).
	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 4, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	start := time.Now()
	ch := make(chan time.Duration, 1)
	svc.Schedule("multi-round", 110*time.Millisecond, func() {
		ch <- time.Since(start)
	})

	select {
	case elapsed := <-ch:
		if elapsed < 85*time.Millisecond {
			t.Fatalf("跨轮任务过早触发: elapsed=%v", elapsed)
		}
	case <-time.After(800 * time.Millisecond):
		t.Fatalf("跨轮任务执行超时")
	}
}

func TestTimingWheelService_Schedule_OverwriteSameKey(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 32, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	ch := make(chan string, 2)
	svc.Schedule("same-key", 60*time.Millisecond, func() { ch <- "first" })
	svc.Schedule("same-key", 30*time.Millisecond, func() { ch <- "second" })

	select {
	case got := <-ch:
		if got != "second" {
			t.Fatalf("期望覆盖后的任务执行，得到: %q", got)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("等待覆盖任务执行超时")
	}

	select {
	case extra := <-ch:
		t.Fatalf("被覆盖的旧任务不应执行，得到: %q", extra)
	case <-time.After(120 * time.Millisecond):
	}
}

func TestTimingWheelService_Schedule_PanicRecoveryKeepsWheelAlive(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 32, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	svc.Schedule("panicker", 10*time.Millisecond, func() {
		panic("simulated task panic")
	})

	okCh := make(chan struct{}, 1)
	svc.Schedule("survivor", 30*time.Millisecond, func() {
		okCh <- struct{}{}
	})

	select {
	case <-okCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("前序任务 panic 后，后续任务应继续执行")
	}
}

func TestTimingWheelService_Cancel_PreventsExecution(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 128, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	ch := make(chan struct{}, 1)
	svc.Schedule("cancel", 80*time.Millisecond, func() { ch <- struct{}{} })
	svc.Cancel("cancel")

	select {
	case <-ch:
		t.Fatalf("任务已取消，不应执行")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTimingWheelService_Schedule_AfterStop_LogsError(t *testing.T) {
	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	svc.Stop()

	// Stop 后调用 Schedule 应走 error 日志路径，不应 panic
	svc.Schedule("after-stop", 100*time.Millisecond, func() {
		t.Fatal("不应被执行")
	})
}

func TestTimingWheelService_ScheduleRecurring_AfterStop_LogsError(t *testing.T) {
	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	svc.Stop()

	// Stop 后调用 ScheduleRecurring 应走 error 日志路径，不应 panic
	svc.ScheduleRecurring("after-stop-rec", 100*time.Millisecond, func() {
		t.Fatal("不应被执行")
	})
}

func TestTimingWheelService_Stop_Idempotent(t *testing.T) {
	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	svc.Stop()
	svc.Stop() // 第二次调用不应 panic
}

func TestTimingWheelService_Stop_FromInsideCallback_NoDeadlock(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 16, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}

	done := make(chan struct{}, 1)
	svc.Schedule("self-stop", 10*time.Millisecond, func() {
		svc.Stop()
		done <- struct{}{}
	})

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("回调内调用 Stop 不应死锁")
	}
}

func TestTimingWheelService_ScheduleRecurring_ExecutesMultipleTimesAndCancelsCleanly(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(10*time.Millisecond, 128, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	var count int32
	svc.ScheduleRecurring("rec", 20*time.Millisecond, func() { atomic.AddInt32(&count, 1) })

	deadline := time.Now().Add(500 * time.Millisecond)
	for atomic.LoadInt32(&count) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if atomic.LoadInt32(&count) < 2 {
		t.Fatalf("期望周期任务至少执行 2 次，但只执行了 %d 次", atomic.LoadInt32(&count))
	}

	svc.Cancel("rec")
	time.Sleep(40 * time.Millisecond)
	afterCancel := atomic.LoadInt32(&count)
	time.Sleep(80 * time.Millisecond)
	if atomic.LoadInt32(&count) != afterCancel {
		t.Fatalf("取消周期任务后不应再继续执行: before=%d after=%d", afterCancel, atomic.LoadInt32(&count))
	}
}

func TestTimingWheelService_ConcurrentScheduleCancelStop_RaceFree(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(5*time.Millisecond, 8, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}

	var executed atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				key := fmt.Sprintf("w%d-k%d", worker, i%10)
				if i%3 == 0 {
					svc.ScheduleRecurring(key, 10*time.Millisecond, func() {
						executed.Add(1)
					})
				} else {
					svc.Schedule(key, time.Duration((i%6)+1)*5*time.Millisecond, func() {
						executed.Add(1)
					})
				}
				if i%4 == 0 {
					svc.Cancel(key)
				}
			}
		}(g)
	}

	time.Sleep(35 * time.Millisecond)
	wg.Wait()
	svc.Stop()

	// Ensure ticker goroutine exited cleanly (doneCh closed).
	select {
	case <-svc.tw.doneCh:
	default:
		t.Fatalf("Stop 返回后 timing wheel 后台 goroutine 应已退出")
	}
}

func TestTimingWheelService_ScheduleRecurringReplaceDuringCallbackNeverDropsReplacement(t *testing.T) {
	original := newTimingWheel
	t.Cleanup(func() { newTimingWheel = original })

	newTimingWheel = func(_ time.Duration, _ int, execute timingWheelExecute) (*hashedTimingWheel, error) {
		return original(5*time.Millisecond, 64, execute)
	}

	svc, err := NewTimingWheelService()
	if err != nil {
		t.Fatalf("期望 err 为 nil，但得到: %v", err)
	}
	defer svc.Stop()

	for i := 0; i < 20; i++ {
		key := fmt.Sprintf("replace-race-%d", i)
		inCallback := make(chan struct{})
		releaseOld := make(chan struct{})
		replacementFired := make(chan struct{}, 1)
		var oldStarted atomic.Bool

		svc.ScheduleRecurring(key, 10*time.Millisecond, func() {
			if oldStarted.CompareAndSwap(false, true) {
				close(inCallback)
				<-releaseOld
			}
		})

		select {
		case <-inCallback:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("iter %d: 等待旧周期回调进入超时", i)
		}

		// Replace the recurring task while its callback is mid-flight, then release it
		// so old callback immediately enters its reschedule path.
		if i%2 == 0 {
			svc.Schedule(key, 15*time.Millisecond, func() {
				select {
				case replacementFired <- struct{}{}:
				default:
				}
			})
		} else {
			svc.ScheduleRecurring(key, 15*time.Millisecond, func() {
				select {
				case replacementFired <- struct{}{}:
				default:
				}
			})
		}
		close(releaseOld)

		select {
		case <-replacementFired:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("iter %d: 替换任务被旧周期任务覆盖丢失", i)
		}
		svc.Cancel(key)
	}
}
