package mimir

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/value"

	"github.com/Anefu/otelcov/internal/kit/unit"
)

// The conformance suite's generated remote-write cases (decision 75): series
// written to probe what Mimir does with what a remote-write exporter sends,
// each sent as remote write 1.0 and 2.0 under every set of limits. Like the
// OTLP cases, they are otelcov's own (see AGENTS.md, clean room).

// rwSeries is one series of a remote-write request.
type rwSeries struct {
	labels  labels.Labels
	samples []unit.Sample
	// ints holds the integer histograms of samples sent as one, as the
	// exporter sends what it makes of OTLP exponential histograms, by sample
	// index; the sample's H is its float form.
	ints map[int]*histogram.Histogram
}

// rwInput is one generated input: the remote-write requests sent, in order.
type rwInput struct {
	name     string
	requests func(base time.Time) [][]rwSeries
}

// ts is a sample time: the i-th step of a case, as for OTLP cases.
func ts(base time.Time, i int) time.Time { return base.Add(time.Duration(i-8) * step) }

// floats is a series of float samples, one per step.
func floats(base time.Time, ls labels.Labels, values ...float64) rwSeries {
	s := rwSeries{labels: ls}
	for i, v := range values {
		s.samples = append(s.samples, unit.Sample{T: ts(base, i), V: v})
	}
	return s
}

// podLabels are a pod's series labels as the exporter sends them, with the
// metric's name.
func podLabels(name string, more ...string) labels.Labels {
	return labels.FromStrings(append([]string{"__name__", name, "job", "shop/api", "instance", "api-7d9f-x2"}, more...)...)
}

// nativeHistogram is an integer native histogram, as the exporter makes of
// an OTLP exponential histogram.
func nativeHistogram(i int) *histogram.Histogram {
	return &histogram.Histogram{
		Schema: 2, ZeroThreshold: 1e-128, ZeroCount: 1,
		Count: uint64(7 + i), Sum: 12.5 + float64(i),
		PositiveSpans:   []histogram.Span{{Offset: 4, Length: 3}},
		PositiveBuckets: []int64{1, 1, int64(1 + i)},
	}
}

var rwInputs = []rwInput{
	{name: "rw-numbers", requests: func(base time.Time) [][]rwSeries {
		return [][]rwSeries{{
			floats(base, podLabels("process_memory_usage_bytes"), 1.5e9, 1.6e9, 1.55e9),
			floats(base, podLabels("http_server_requests_total", "http_request_method", "GET"), 10, 25, 40),
			floats(base, labels.FromStrings("__name__", "target_info", "job", "shop/api", "instance", "api-7d9f-x2", "k8s_pod_name", "api-7d9f-x2", "k8s_container_name", "api"), 1),
			floats(base, podLabels("special"), math.NaN(), math.Inf(1), math.Inf(-1), -0.0, 1e-300),
			floats(base, podLabels("ended"), 1, 2, math.Float64frombits(value.StaleNaN)),
			// A recording rule's name, with a colon.
			floats(base, podLabels("job:requests:rate5m"), 3),
		}}
	}},
	{name: "rw-names", requests: func(base time.Time) [][]rwSeries {
		return [][]rwSeries{{
			floats(base, podLabels("http.server.duration"), 1),
			floats(base, podLabels("1starts_with_digit"), 1),
			floats(base, podLabels("ünïcode"), 1),
			floats(base, podLabels("dotted_label", "k8s.pod.name", "api-7d9f-x2"), 1),
			floats(base, podLabels("digit_label", "1abc", "x"), 1),
			floats(base, podLabels("reserved_label", "__private", "x"), 1),
			floats(base, podLabels("unicode_label", "ünï", "x"), 1),
			floats(base, labels.FromStrings("job", "shop/api", "instance", "no-name"), 1),
			floats(base, podLabels("fine_beside_them"), 1),
		}}
	}},
	{name: "rw-label-values", requests: func(base time.Time) [][]rwSeries {
		return [][]rwSeries{{
			floats(base, podLabels("empty_value", "k8s_container_name", ""), 1),
			floats(base, podLabels("only_empty", "a", "", "b", ""), 2),
			floats(base, podLabels("bad_utf8", "v", "\xff\xfe"), 1),
			floats(base, podLabels("unicode_value", "v", "ünïcode ✓"), 1),
			floats(base, podLabels("spaces", "v", " padded "), 1),
		}}
	}},
	{name: "rw-histograms", requests: func(base time.Time) [][]rwSeries {
		ints := rwSeries{labels: podLabels("rpc_duration_milliseconds"), ints: map[int]*histogram.Histogram{}}
		flts := rwSeries{labels: podLabels("rpc_size_bytes")}
		for i := 0; i < 2; i++ {
			ints.ints[i] = nativeHistogram(i)
			ints.samples = append(ints.samples, unit.Sample{T: ts(base, i), H: nativeHistogram(i).ToFloat(nil)})
			flts.samples = append(flts.samples, unit.Sample{T: ts(base, i), H: &histogram.FloatHistogram{
				Schema: 0, Count: 3.5 + float64(i), Sum: 10,
				PositiveSpans: []histogram.Span{{Offset: 1, Length: 2}}, PositiveBuckets: []float64{1.5, 2 + float64(i)},
			}})
		}
		return [][]rwSeries{{ints, flts}}
	}},
	{name: "rw-over-time", requests: func(base time.Time) [][]rwSeries {
		// One series over two requests, twice in the first; a repeated
		// timestamp with another value, in the same request and in the
		// next. No sample is older than the latest before it: Mimir's
		// out_of_order_time_window decides those, and answers assume the
		// tenant stays within it (decision 74).
		load := podLabels("load")
		first := rwSeries{labels: load, samples: []unit.Sample{{T: ts(base, 0), V: 1}}}
		again := rwSeries{labels: load, samples: []unit.Sample{{T: ts(base, 1), V: 2}, {T: ts(base, 1), V: 99}}}
		second := rwSeries{labels: load, samples: []unit.Sample{{T: ts(base, 1), V: 77}, {T: ts(base, 3), V: 5}}}
		return [][]rwSeries{{first, again}, {second}}
	}},
	{name: "rw-label-limits", requests: func(base time.Time) [][]rwSeries {
		// At and over the label-limits set's limits (12 labels, 15 for info
		// series, names of 20 and values of 40), counting __name__, job and
		// instance.
		var out []rwSeries
		withLabels := func(name string, n int) {
			var more []string
			for i := 1; i <= n; i++ {
				more = append(more, "a"+strconv.Itoa(i), "v")
			}
			out = append(out, floats(base, podLabels(name, more...), 1))
		}
		withLabels("eleven", 8)
		withLabels("twelve", 9)
		withLabels("thirteen", 10)
		withLabels("build_info", 10)
		withLabels("big_info", 13)
		withLabels("target_info", 12)
		withLabels("info_suffix_only", 10)
		// Thirteen labels, one of them empty.
		out = append(out, floats(base, podLabels("thirteen_one_empty", "a1", "v", "a2", "v", "a3", "v", "a4", "v", "a5", "v",
			"a6", "v", "a7", "v", "a8", "v", "a9", "v", "a10", ""), 1))
		out = append(out,
			floats(base, podLabels("name20", strings.Repeat("n", 20), "v"), 1),
			floats(base, podLabels("name21", strings.Repeat("n", 21), "v"), 1),
			floats(base, podLabels("value40", "v", strings.Repeat("x", 40)), 1),
			floats(base, podLabels("value41", "v", strings.Repeat("x", 41)), 1),
			floats(base, podLabels("value_runes", "v", strings.Repeat("é", 25)), 1),
		)
		return [][]rwSeries{out}
	}},
}
