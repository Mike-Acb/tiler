package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// useTestProxy 让 fetchTile 走测试代理。http.DefaultTransport 只在第一次请求时读取代理环境变量，
// 之后一直沿用，所以除了设 HTTP_PROXY（usingProxy 看它）还要换掉 Transport，测试才不受执行顺序影响。
func useTestProxy(t *testing.T, proxyURL string) {
	t.Helper()
	t.Setenv("HTTP_PROXY", proxyURL)
	u, err := url.Parse(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	orig := http.DefaultTransport
	http.DefaultTransport = &http.Transport{Proxy: http.ProxyURL(u)}
	t.Cleanup(func() { http.DefaultTransport = orig })
}

// 走代理时代理回 407（短效代理到期）应判为代理错误，并通知边车换代理。
func TestFetchTileProxyAuthExpired(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	useTestProxy(t, proxy.URL)
	proxySwitchPath = filepath.Join(t.TempDir(), "switch")
	lastProxySwitch.Store(0)

	_, err := fetchTile("http://tiles.invalid/1/0/0.png")
	if !errors.Is(err, errProxy) {
		t.Fatalf("err = %v, want errProxy", err)
	}
	if b, err := os.ReadFile(proxySwitchPath); err != nil || string(b) != "407" {
		t.Fatalf("switch file = %q, %v; want \"407\"", b, err)
	}
}

func TestIsProxyStatus(t *testing.T) {
	for code, want := range map[int]bool{407: true, 418: true, 502: true, 503: true, 504: true, 200: false, 403: false, 404: false, 500: false} {
		if got := isProxyStatus(code); got != want {
			t.Errorf("isProxyStatus(%d) = %v, want %v", code, got, want)
		}
	}
}

// 换代理时旧连接被掐断，响应读到一半 EOF，也要算代理错误以便重试。
func TestFetchTileProxyBodyCut(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("partial"))
	}))
	defer proxy.Close()
	useTestProxy(t, proxy.URL)
	proxySwitchPath = filepath.Join(t.TempDir(), "switch")

	if _, err := fetchTile("http://tiles.invalid/1/0/0.png"); !errors.Is(err, errProxy) {
		t.Fatalf("err = %v, want errProxy", err)
	}
}
