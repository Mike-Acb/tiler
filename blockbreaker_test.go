package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// 测试用熔断器：探测前不真的等待。
func testBreaker(window int, maxWait time.Duration, probe func(string) error) *blockBreaker {
	b := newBlockBreaker(window, window, 0.5, maxWait)
	b.delays = []time.Duration{time.Minute}
	b.sleep = func(time.Duration) {}
	b.probe = probe
	return b
}

func TestBlockBreakerTripsAndResumes(t *testing.T) {
	var probes atomic.Int32
	b := testBreaker(4, 0, func(string) error {
		if probes.Add(1) < 3 {
			return errBlocked
		}
		return nil
	})
	for _, blocked := range []bool{true, false, true} {
		if b.record(blocked, "u") {
			t.Fatal("窗口未满时不应熔断")
		}
	}
	if !b.record(false, "u") {
		t.Fatal("4 次里 2 次被限制，应熔断")
	}
	done := make(chan bool)
	go func() { done <- b.wait() }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("解封后 wait 应返回 true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("解封后 wait 没有返回")
	}
	if got := probes.Load(); got != 3 {
		t.Fatalf("探测 %d 次，期望 3 次（前两次仍被限制）", got)
	}
	// 恢复后窗口清零，一次失败不会马上再熔断
	if b.record(true, "u") {
		t.Fatal("恢复后应重新统计")
	}
}

func TestBlockBreakerIgnoresSporadicBlocks(t *testing.T) {
	b := testBreaker(50, 0, func(string) error { return nil })
	b.minSamples = blockMinSamples
	for i := 0; i < 500; i++ {
		if b.record(i%20 == 0, "u") { // 5% 被限制
			t.Fatalf("零星限制不应熔断（第 %d 次）", i)
		}
	}
}

func TestBlockBreakerGivesUp(t *testing.T) {
	var probes atomic.Int32
	b := testBreaker(2, 3*time.Minute, func(string) error { probes.Add(1); return errBlocked })
	b.record(true, "u")
	b.record(true, "u")
	if b.wait() {
		t.Fatal("一直被限制且超过 maxWait，wait 应返回 false")
	}
	if !b.givenUp() {
		t.Fatal("应标记为放弃")
	}
	if got := probes.Load(); got != 3 {
		t.Fatalf("maxWait 3 分钟、每次等 1 分钟，应探测 3 次，实际 %d", got)
	}
}

func TestFetchTileDirectBlocked(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(418) }))
	defer srv.Close()
	if _, err := fetchTile(srv.URL); !errors.Is(err, errBlocked) {
		t.Fatalf("直连 418 应判为 errBlocked，得到 %v", err)
	}
}

// 直连被封一段时间后解封：期间卡住的瓦片恢复后要下到，而不是记为失败。
func TestFetchDirectWaitsOutBlock(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	blockRetryDelay = time.Millisecond
	tile := encodedImage(t, JPG)
	var blocking atomic.Bool
	blocking.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blocking.Load() {
			w.WriteHeader(418)
			return
		}
		w.Write(tile)
	}))
	defer srv.Close()

	task := &Task{breaker: testBreaker(2, 0, nil)}
	task.breaker.probe = func(u string) error { blocking.Store(false); _, err := fetchTile(u); return err }
	body, err := task.fetchDirect(srv.URL)
	if err != nil || len(body) != len(tile) {
		t.Fatalf("解封后应下到瓦片，得到 len=%d err=%v", len(body), err)
	}
}

func TestCheckResult(t *testing.T) {
	for _, c := range []struct {
		attempted, failed int64
		wantErr           bool
	}{{0, 0, false}, {10000, 10, false}, {10000, 11, true}, {100, 100, true}} {
		task := &Task{breaker: testBreaker(2, 0, nil), maxFailRate: 0.001}
		task.attempted.Store(c.attempted)
		task.failed.Store(c.failed)
		if err := task.checkResult(); (err != nil) != c.wantErr {
			t.Errorf("attempted=%d failed=%d: err=%v, wantErr=%v", c.attempted, c.failed, err, c.wantErr)
		}
	}
}

// 窗口没填满也要能熔断：被封时结果回来得慢，等填满窗口前就会有瓦片用完重试。
func TestBlockBreakerTripsBeforeWindowFull(t *testing.T) {
	b := testBreaker(50, 0, func(string) error { return nil })
	b.minSamples = blockMinSamples
	for i := 0; i < blockMinSamples-1; i++ {
		if b.record(true, "u") {
			t.Fatalf("不足 %d 个样本时不应熔断", blockMinSamples)
		}
	}
	if !b.record(true, "u") {
		t.Fatalf("攒够 %d 个样本且全部被限制，应熔断", blockMinSamples)
	}
	b.wait()
}

// 直连时连接被对端重置要重试，而不是直接记为失败。
func TestFetchDirectRetriesNetworkError(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	blockRetryDelay = time.Millisecond
	tile := encodedImage(t, JPG)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close() // 第一次直接断开连接
			return
		}
		w.Write(tile)
	}))
	defer srv.Close()

	task := &Task{breaker: testBreaker(50, 0, nil)}
	body, err := task.fetchDirect(srv.URL)
	if err != nil || len(body) != len(tile) {
		t.Fatalf("网络错误后应重试成功，得到 len=%d err=%v calls=%d", len(body), err, calls.Load())
	}
}
