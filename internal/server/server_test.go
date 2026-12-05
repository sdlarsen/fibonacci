package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sdlarsen/fibonacci/internal/config"
	"github.com/sdlarsen/fibonacci/internal/metrics"
	"github.com/sdlarsen/fibonacci/internal/server"
)

type runningCluster struct {
	apiBase   string
	adminBase string
	logBuf    *bytes.Buffer
	cancel    context.CancelFunc
	done      chan error
}

func startTestServer(t *testing.T, authDisabled bool, cidrs ...string) *runningCluster {
	t.Helper()

	cfg := config.Defaults()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.MetricsAddr = "127.0.0.1:0"
	cfg.AuthDisabled = authDisabled
	for _, c := range cidrs {
		cfg.TrustedProxyCIDRs = append(cfg.TrustedProxyCIDRs, netip.MustParsePrefix(c))
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("invalid test config: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	m := metrics.New(metrics.DefaultMaxTrackedUsers)
	srv := server.New(cfg, logger, m)

	apiLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen api: %v", err)
	}
	adminLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = apiLn.Close()
		t.Fatalf("listen admin: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, apiLn, adminLn)
	}()

	rc := &runningCluster{
		apiBase:   "http://" + apiLn.Addr().String(),
		adminBase: "http://" + adminLn.Addr().String(),
		logBuf:    &logBuf,
		cancel:    cancel,
		done:      done,
	}

	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("server shutdown error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("timed out waiting for server shutdown")
		}
	})

	// Wait until readiness probe responds 200.
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(rc.adminBase + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return rc
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("admin /readyz did not become ready")
	return nil
}

func doRequest(t *testing.T, method, url string, headers map[string]string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, resp.Header, string(body)
}

func TestServerAuthDisabledContract(t *testing.T) {
	rc := startTestServer(t, true)

	t.Run("n=5 returns exact sequence", func(t *testing.T) {
		status, hdr, body := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/5", nil)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", status, body)
		}
		if hdr.Get("X-Request-ID") == "" {
			t.Fatal("expected X-Request-ID header")
		}
		if hdr.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q", hdr.Get("X-Content-Type-Options"))
		}
		if strings.TrimSpace(body) != "[0,1,1,2,3]" {
			t.Fatalf("body = %q, want [0,1,1,2,3]", body)
		}
	})

	t.Run("n=0 returns empty json array", func(t *testing.T) {
		status, _, body := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/0", nil)
		if status != http.StatusOK || strings.TrimSpace(body) != "[]" {
			t.Fatalf("status=%d body=%q, want 200 []", status, body)
		}
	})

	t.Run("n=1 returns [0]", func(t *testing.T) {
		status, _, body := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/1", nil)
		if status != http.StatusOK || strings.TrimSpace(body) != "[0]" {
			t.Fatalf("status=%d body=%q, want 200 [0]", status, body)
		}
	})

	t.Run("negative n returns 400 problem json", func(t *testing.T) {
		status, hdr, body := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/-1", nil)
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", status)
		}
		if !strings.Contains(hdr.Get("Content-Type"), "application/problem+json") {
			t.Fatalf("Content-Type = %q", hdr.Get("Content-Type"))
		}
		if !strings.Contains(body, "non-negative") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("non-integer n returns 400", func(t *testing.T) {
		status, _, _ := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/abc", nil)
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", status)
		}
	})

	t.Run("spoofed admin header ignored in auth-disabled mode", func(t *testing.T) {
		status, _, _ := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/31", map[string]string{
			"X-Forwarded-User":   "søren",
			"X-Forwarded-Groups": "admin",
		})
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 when n=31 exceeds default limit in auth-disabled mode", status)
		}
	})

	t.Run("method not allowed and not found", func(t *testing.T) {
		statusPost, _, _ := doRequest(t, http.MethodPost, rc.apiBase+"/api/v1/fibonacci/5", nil)
		if statusPost != http.StatusMethodNotAllowed {
			t.Fatalf("POST status = %d, want 405", statusPost)
		}
		status404, _, _ := doRequest(t, http.MethodGet, rc.apiBase+"/nonexistent", nil)
		if status404 != http.StatusNotFound {
			t.Fatalf("GET /nonexistent status = %d, want 404", status404)
		}
	})
}

func TestServerTrustedProxyRBACMetricsAndAuditLogs(t *testing.T) {
	rc := startTestServer(t, false, "127.0.0.1/32", "::1/128")

	// Missing user header -> 401
	status, _, _ := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/5", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("missing header status = %d, want 401", status)
	}

	// Standard user alice: n=30 allowed, n=31 forbidden
	aliceHeaders := map[string]string{
		"X-Forwarded-User":   "alice",
		"X-Forwarded-Groups": "viewer",
	}
	status, _, body := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/30", aliceHeaders)
	if status != http.StatusOK {
		t.Fatalf("alice n=30 status = %d, want 200; body=%s", status, body)
	}
	status, _, forbiddenBody := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/31", aliceHeaders)
	if status != http.StatusForbidden {
		t.Fatalf("alice n=31 status = %d, want 403", status)
	}
	var prob struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal([]byte(forbiddenBody), &prob); err != nil {
		t.Fatalf("decode 403 problem body: %v; body=%s", err, forbiddenBody)
	}
	if !strings.Contains(prob.Type, "forbidden_limit") {
		t.Fatalf("expected forbidden_limit in type, got %q", prob.Type)
	}
	if strings.Contains(prob.Detail, "admin") || strings.Contains(prob.Detail, "79") {
		t.Fatalf("403 detail should not disclose internal admin role or cap: %q", prob.Detail)
	}

	// Admin bob: n=79 allowed, n=80 bad request
	bobHeaders := map[string]string{
		"X-Forwarded-User":   "bob",
		"X-Forwarded-Groups": "viewer, admin",
	}
	status, _, body = doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/79", bobHeaders)
	if status != http.StatusOK {
		t.Fatalf("bob n=79 status = %d, want 200; body=%s", status, body)
	}
	var seq []json.Number
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&seq); err != nil {
		t.Fatalf("decode n=79 response: %v", err)
	}
	if len(seq) != 79 || seq[78].String() != "8944394323791464" {
		t.Fatalf("len=%d last=%s, want len=79 last=8944394323791464", len(seq), seq[len(seq)-1])
	}

	status, _, _ = doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/80", bobHeaders)
	if status != http.StatusBadRequest {
		t.Fatalf("bob n=80 status = %d, want 400", status)
	}

	// Admin endpoints on :9090
	healthStatus, _, _ := doRequest(t, http.MethodGet, rc.adminBase+"/healthz", nil)
	if healthStatus != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", healthStatus)
	}
	readyStatus, _, _ := doRequest(t, http.MethodGet, rc.adminBase+"/readyz", nil)
	if readyStatus != http.StatusOK {
		t.Fatalf("/readyz status = %d, want 200", readyStatus)
	}
	metricsStatus, _, metricsBody := doRequest(t, http.MethodGet, rc.adminBase+"/metrics", nil)
	if metricsStatus != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", metricsStatus)
	}
	for _, want := range []string{
		"fibonacci_http_requests_total",
		"fibonacci_requests_total",
		"fibonacci_unique_users_observed 2",
	} {
		if !strings.Contains(metricsBody, want) {
			t.Fatalf("/metrics missing %q", want)
		}
	}
	if strings.Contains(metricsBody, "alice") || strings.Contains(metricsBody, "bob") {
		t.Fatal("raw user identities must not appear in /metrics")
	}

	// Verify structured JSON audit logs captured actors and outcomes
	logs := rc.logBuf.String()
	for _, want := range []string{
		`"audit":true`,
		`"event":"fibonacci.access"`,
		`"event":"auth.rejected"`,
		`"actor":"alice"`,
		`"actor":"bob"`,
		`"tier":"admin"`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("audit logs missing %q\nlogs:\n%s", want, logs)
		}
	}
}

func TestServerUntrustedProxyRejected(t *testing.T) {
	// Only trust 10.0.0.0/8; loopback client 127.0.0.1 must be rejected with 403.
	rc := startTestServer(t, false, "10.0.0.0/8")

	status, _, body := doRequest(t, http.MethodGet, rc.apiBase+"/api/v1/fibonacci/5", map[string]string{
		"X-Forwarded-User":   "søren",
		"X-Forwarded-Groups": "admin",
	})
	if status != http.StatusForbidden {
		t.Fatalf("untrusted proxy status = %d, want 403; body=%s", status, body)
	}
	if !strings.Contains(body, "untrusted_proxy") {
		t.Fatalf("expected untrusted_proxy problem code, got: %s", body)
	}
}
