package metrics_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sdlarsen/fibonacci/internal/metrics"
)

func TestMetricsRecordingAndUniqueUserCap(t *testing.T) {
	m := metrics.New(2)

	m.ObserveHTTP(http.MethodGet, "/api/v1/fibonacci/{n}", http.StatusOK, 15*time.Millisecond)
	m.RecordFibonacciRequest("user", "allowed")
	m.ObserveRequestedN(5)
	m.RecordAuthRejection("missing_user_header")

	m.ObserveUser("")
	m.ObserveUser("alice")
	m.ObserveUser("alice")
	m.ObserveUser("bob")
	m.ObserveUser("charlie") // exceeds cap of 2

	if got := gatherGauge(t, m, "fibonacci_unique_users_observed"); got != 2 {
		t.Fatalf("unique_users_observed = %v, want 2", got)
	}
	if got := gatherGauge(t, m, "fibonacci_unique_users_tracker_saturated"); got != 1 {
		t.Fatalf("unique_users_tracker_saturated = %v, want 1", got)
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", rec.Code)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatalf("read /metrics body: %v", err)
	}
	text := string(body)

	for _, want := range []string{
		`fibonacci_http_requests_total{method="GET",route="/api/v1/fibonacci/{n}",status="200"} 1`,
		`fibonacci_requests_total{outcome="allowed",tier="user"} 1`,
		`fibonacci_auth_rejections_total{reason="missing_user_header"} 1`,
		`fibonacci_unique_users_observed 2`,
		`fibonacci_unique_users_tracker_saturated 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics output missing %q\n%s", want, text)
		}
	}

	for _, pii := range []string{"alice", "bob", "charlie"} {
		if strings.Contains(text, pii) {
			t.Fatalf("raw username %q leaked into metrics output", pii)
		}
	}
}

func TestObserveUserConcurrent(t *testing.T) {
	m := metrics.New(100)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				m.ObserveUser(fmt.Sprintf("user-%d-%d", id%4, i%5))
			}
		}(g)
	}
	wg.Wait()

	// 4 * 5 = 20 distinct users
	if got := gatherGauge(t, m, "fibonacci_unique_users_observed"); got != 20 {
		t.Fatalf("unique_users_observed = %v, want 20", got)
	}
}

func gatherGauge(t *testing.T, m *metrics.Metrics, name string) float64 {
	t.Helper()
	families, err := m.Registry().Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, mf := range families {
		if mf.GetName() == name && len(mf.GetMetric()) > 0 {
			return mf.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatalf("gauge %q not found", name)
	return 0
}
