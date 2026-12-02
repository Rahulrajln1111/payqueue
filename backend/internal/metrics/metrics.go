// Package metrics is a dependency-free Prometheus text-format registry. It keeps the
// hot path allocation-light (one mutex, no labels cardinality explosion) and exposes
// exactly what the HLD's observability section asks for: request rates, promotions,
// payment outcomes, queue depth and sell-through.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Registry struct {
	mu      sync.Mutex
	values  map[string]float64
	types   map[string]string
	started time.Time
}

func New() *Registry {
	return &Registry{
		values:  make(map[string]float64),
		types:   make(map[string]string),
		started: time.Now(),
	}
}

func labelString(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(escape(labels[k]))
		b.WriteString(`"`)
	}
	b.WriteByte('}')
	return b.String()
}

func escape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)
}

func (r *Registry) family(metric string) string {
	if i := strings.IndexByte(metric, '{'); i >= 0 {
		return metric[:i]
	}
	return metric
}

func (r *Registry) Add(name string, delta float64, labels map[string]string) {
	key := name + labelString(labels)
	r.mu.Lock()
	r.values[key] += delta
	r.types[r.family(name)] = "counter"
	r.mu.Unlock()
}

func (r *Registry) Inc(name string, labels map[string]string) { r.Add(name, 1, labels) }

func (r *Registry) SetGauge(name string, value float64, labels map[string]string) {
	key := name + labelString(labels)
	r.mu.Lock()
	r.values[key] = value
	r.types[r.family(name)] = "gauge"
	r.mu.Unlock()
}

func (r *Registry) Value(name string, labels map[string]string) float64 {
	key := name + labelString(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[key]
}

// WritePrometheus renders the registry. Families are sorted for stable scrapes.
func (r *Registry) WritePrometheus(w io.Writer, extra func(io.Writer)) {
	r.mu.Lock()
	keys := make([]string, 0, len(r.values))
	for k := range r.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	types := make(map[string]string, len(r.types))
	for k, v := range r.types {
		types[k] = v
	}
	fmt.Fprintf(w, "# HELP pq_uptime_seconds Process uptime.\n# TYPE pq_uptime_seconds gauge\npq_uptime_seconds %s\n",
		strconv.FormatFloat(time.Since(r.started).Seconds(), 'f', 0, 64))
	lastFamily := ""
	for _, key := range keys {
		family := r.family(key)
		if family != lastFamily {
			typ := types[family]
			if typ == "" {
				typ = "counter"
			}
			fmt.Fprintf(w, "# TYPE %s %s\n", family, typ)
			lastFamily = family
		}
		fmt.Fprintf(w, "%s %s\n", key, strconv.FormatFloat(r.values[key], 'f', -1, 64))
	}
	r.mu.Unlock()
	if extra != nil {
		extra(w)
	}
}
