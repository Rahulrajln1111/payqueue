package metrics

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

func TestRegistryConcurrentUpdatesAndPrometheusFormat(t *testing.T) {
	reg := New()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 100 {
				reg.Inc("pq_http_requests_total", map[string]string{"method": "GET", "status": "200"})
				reg.SetGauge("pq_worker_id", float64(id), map[string]string{"pool": `main"quoted`})
			}
		}(g)
	}
	wg.Wait()

	if got := reg.Value("pq_http_requests_total", map[string]string{"method": "GET", "status": "200"}); got != 800 {
		t.Fatalf("expected 800 requests, got %v", got)
	}

	var buf bytes.Buffer
	reg.WritePrometheus(&buf, nil)
	out := buf.String()
	if !strings.Contains(out, "# TYPE pq_http_requests_total counter\n") {
		t.Fatalf("missing counter type header:\n%s", out)
	}
	if !strings.Contains(out, `pq_http_requests_total{method="GET",status="200"} 800`) {
		t.Fatalf("missing counter sample:\n%s", out)
	}
	if !strings.Contains(out, `pool="main\"quoted"`) {
		t.Fatalf("expected escaped label quote:\n%s", out)
	}
}
