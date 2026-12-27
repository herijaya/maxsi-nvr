package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

func lanProxy(bind, client string) error {
	address, err := netip.ParseAddrPort(bind)
	if err != nil || !address.Addr().IsPrivate() || address.Port() == 0 {
		return errors.New("alamat LAN harus berupa IP privat dan port")
	}
	allowed, err := netip.ParseAddr(client)
	if err != nil || !allowed.IsPrivate() || allowed.BitLen() != address.Addr().BitLen() {
		return errors.New("alamat klien harus berupa satu IP privat dengan keluarga IP yang sama")
	}
	_, port, _ := net.SplitHostPort(bind)
	upstream := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", port)}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(upstream)
		},
	}
	server := &http.Server{
		Addr: bind,
		Handler: restrictLAN(bind, allowed, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == playbackFileURL || strings.HasPrefix(r.URL.Path, "/stream/") {
				w = playbackResponse(w)
			}
			if r.URL.Path == "/api/ai/model" && r.Method == http.MethodPost {
				controller := http.NewResponseController(w)
				_ = controller.SetReadDeadline(time.Now().Add(time.Minute))
				_ = controller.SetWriteDeadline(time.Now().Add(95 * time.Second))
			}
			proxy.ServeHTTP(w, r)
		})),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return server.ListenAndServe()
}

func restrictLAN(bind string, allowed netip.Addr, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientIP, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || clientIP.Addr().Unmap() != allowed || r.Host != bind {
			http.Error(w, "Akses LAN tidak diizinkan", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
