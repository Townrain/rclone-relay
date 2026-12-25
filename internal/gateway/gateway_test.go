package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"rclone-relay/internal/config"
)

func TestNoneProvider(t *testing.T) {
	p, err := New(config.GatewayConfig{Type: "none"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled() {
		t.Fatalf("none provider must be disabled")
	}
	st := p.Status(context.Background())
	if !st.Online || st.Enabled {
		t.Fatalf("unexpected none status: %+v", st)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("none Start should be no-op: %v", err)
	}
}

func TestHTTPProviderHealthCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("pong"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	p, err := New(config.GatewayConfig{
		Type:       "openlist",
		Host:       u.Hostname(),
		Port:       port,
		HealthPath: "/ping",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enabled() {
		t.Fatalf("openlist provider must be enabled")
	}
	st := p.Status(context.Background())
	if !st.Online {
		t.Fatalf("expected gateway online, got %+v", st)
	}

	srv.Close()
	st2 := p.Status(context.Background())
	if st2.Online {
		t.Fatalf("expected gateway offline after server closed, got %+v", st2)
	}
}
