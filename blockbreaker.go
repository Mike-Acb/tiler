package main

import (
	"errors"
	"net/http"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// errBlocked 表示直连时被瓦片源限制（天地图封 IP 回 418，通用的限流回 429）。
var errBlocked = errors.New("IP 被限制")

// errNetwork 表示直连时请求没走完（连接被重置、超时等），多为暂时性问题，可以重试。
var errNetwork = errors.New("网络错误")

// errGaveUp 表示封禁持续太久，熔断器放弃等待，剩下的瓦片不再下载。
var errGaveUp = errors.New("封禁持续过久，放弃下载")

func isBlockStatus(code int) bool {
	return code == 418 || code == 429
}

// blockDelays 是熔断后每次探测前的等待时间，用完后按最后一项重复。
var blockDelays = []time.Duration{
	1 * time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute,
}

// blockBreaker 是直连下载时的熔断器：最近 window 次请求（至少攒够 minSamples 次）里被限制的占比达到 ratio 就熔断，
// 所有 worker 在 wait 处停住，由一个探测协程按 blockDelays 退避着重试一张瓦片，
// 能下了（不管是封禁到期还是出口 IP 变了）就恢复；累计等待超过 maxWait 则放弃。
type blockBreaker struct {
	window     int
	minSamples int // 被封时重试有退避，结果回来得慢；不等窗口填满，攒够这么多就开始判断
	ratio      float64
	maxWait    time.Duration
	delays     []time.Duration
	probe      func(url string) error
	sleep      func(time.Duration)

	mu      sync.Mutex
	recent  []bool // 环形窗口，true 表示被限制
	pos     int
	filled  int
	blocked int
	open    bool
	gaveUp  bool
	resumed chan struct{} // 熔断时创建，恢复或放弃时关闭
}

func newBlockBreaker(window, minSamples int, ratio float64, maxWait time.Duration) *blockBreaker {
	return &blockBreaker{
		window:     window,
		minSamples: minSamples,
		ratio:      ratio,
		maxWait:    maxWait,
		delays:     blockDelays,
		probe:      func(url string) error { _, err := fetchTile(url); return err },
		sleep:      time.Sleep,
		recent:     make([]bool, window),
	}
}

// record 记一次请求结果，返回记完之后是否处于熔断状态。
func (b *blockBreaker) record(blocked bool, url string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open || b.gaveUp {
		return true // 熔断前已发出的请求陆续返回，不再计入
	}
	if b.filled == b.window {
		if b.recent[b.pos] {
			b.blocked--
		}
	} else {
		b.filled++
	}
	b.recent[b.pos] = blocked
	if blocked {
		b.blocked++
	}
	b.pos = (b.pos + 1) % b.window
	if b.filled >= b.minSamples && float64(b.blocked) >= b.ratio*float64(b.filled) {
		b.open = true
		b.resumed = make(chan struct{})
		log.Warnf("最近 %d 次请求有 %d 次被限制，暂停下载，等待解封", b.filled, b.blocked)
		go b.probeLoop(url)
	}
	return b.open
}

// wait 在熔断期间阻塞，恢复后返回 true；放弃时返回 false。
func (b *blockBreaker) wait() bool {
	b.mu.Lock()
	open, gaveUp, ch := b.open, b.gaveUp, b.resumed
	b.mu.Unlock()
	if gaveUp {
		return false
	}
	if !open {
		return true
	}
	<-ch
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.gaveUp
}

func (b *blockBreaker) givenUp() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gaveUp
}

func (b *blockBreaker) probeLoop(url string) {
	var waited time.Duration
	for i := 0; ; i++ {
		d := b.delays[len(b.delays)-1]
		if i < len(b.delays) {
			d = b.delays[i]
		}
		if b.maxWait > 0 && waited+d > b.maxWait {
			log.Errorf("已等待 %s 仍被限制，放弃下载", waited)
			b.finish(true)
			return
		}
		log.Warnf("%s 后探测是否解封", d)
		b.sleep(d)
		waited += d
		err := b.probe(url)
		if err == nil || errors.Is(err, errNotFound) {
			log.Infof("已解封（累计等待 %s），恢复下载", waited)
			b.finish(false)
			return
		}
		log.Warnf("探测仍失败: %s", err)
	}
}

func (b *blockBreaker) finish(gaveUp bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.open = false
	b.gaveUp = gaveUp
	// 恢复后重新统计，避免旧窗口里的失败马上又触发熔断
	b.pos, b.filled, b.blocked = 0, 0, 0
	for i := range b.recent {
		b.recent[i] = false
	}
	// 暂停期间空闲的长连接多半已被对端关闭，复用会 connection reset，恢复前先清掉
	if t, ok := http.DefaultTransport.(interface{ CloseIdleConnections() }); ok {
		t.CloseIdleConnections()
	}
	close(b.resumed)
}
