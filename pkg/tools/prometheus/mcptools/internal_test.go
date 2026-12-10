// Copyright The Perses Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package mcptools

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/model"
)

func TestResolveTimeRange(t *testing.T) {
	tests := []struct {
		name      string
		input     *TimeRangeInput
		wantStart time.Time
		wantEnd   time.Time
		wantRange TimeRangeOutput
		wantErr   string
	}{
		{name: "default is the past hour", wantStart: testNow.Add(-time.Hour), wantEnd: testNow, wantRange: TimeRangeOutput{PastDuration: "1h"}},
		{name: "past duration", input: &TimeRangeInput{PastDuration: "1d12h"}, wantStart: testNow.Add(-36 * time.Hour), wantEnd: testNow, wantRange: TimeRangeOutput{PastDuration: "1d12h"}},
		{
			name:      "absolute range",
			input:     &TimeRangeInput{Start: "2026-01-02T10:00:00+01:00", End: "2026-01-02T10:30:00Z"},
			wantStart: time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC), wantEnd: time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC),
			wantRange: TimeRangeOutput{Start: "2026-01-02T09:00:00Z", End: "2026-01-02T10:30:00Z"},
		},
		{
			name:      "absolute range ends now by default",
			input:     &TimeRangeInput{Start: "2026-01-02T11:00:00Z"},
			wantStart: time.Date(2026, 1, 2, 11, 0, 0, 0, time.UTC), wantEnd: testNow,
			wantRange: TimeRangeOutput{Start: "2026-01-02T11:00:00Z", End: "2026-01-02T12:00:00Z"},
		},
		{
			name:      "fractional seconds are kept",
			input:     &TimeRangeInput{Start: "2026-01-02T10:00:00.100Z", End: "2026-01-02T10:00:00.900Z"},
			wantStart: time.Date(2026, 1, 2, 10, 0, 0, 100_000_000, time.UTC), wantEnd: time.Date(2026, 1, 2, 10, 0, 0, 900_000_000, time.UTC),
			wantRange: TimeRangeOutput{Start: "2026-01-02T10:00:00.1Z", End: "2026-01-02T10:00:00.9Z"},
		},
		{name: "invalid past duration", input: &TimeRangeInput{PastDuration: "an hour"}, wantErr: "invalid time_range.past_duration 'an hour'"},
		{name: "zero past duration", input: &TimeRangeInput{PastDuration: "0m"}, wantErr: "must be positive"},
		{name: "invalid start", input: &TimeRangeInput{Start: "2026-01-02"}, wantErr: "invalid time_range.start '2026-01-02'"},
		{name: "invalid end", input: &TimeRangeInput{Start: "2026-01-02T11:00:00Z", End: "now"}, wantErr: "invalid time_range.end 'now'"},
		{name: "start after end", input: &TimeRangeInput{Start: "2026-01-02T13:00:00Z"}, wantErr: "time_range.start must be before time_range.end"},
		{name: "end without start", input: &TimeRangeInput{End: "2026-01-02T11:00:00Z"}, wantErr: "time_range.end requires time_range.start"},
		{name: "past duration and start", input: &TimeRangeInput{PastDuration: "1h", Start: "2026-01-02T11:00:00Z"}, wantErr: "not both"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, timeRange, err := ResolveTimeRange(tt.input, testNow)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !start.Equal(tt.wantStart) || !end.Equal(tt.wantEnd) || timeRange != tt.wantRange {
				t.Errorf("got %s - %s %+v, want %s - %s %+v", start, end, timeRange, tt.wantStart, tt.wantEnd, tt.wantRange)
			}
		})
	}
}

func TestResolveStep(t *testing.T) {
	tests := []struct {
		step    string
		span    time.Duration
		minStep time.Duration
		want    time.Duration
	}{
		{span: time.Hour, minStep: 15 * time.Second, want: 15 * time.Second},
		// The default step is at least the scrape interval of the datasource.
		{span: time.Hour, minStep: time.Minute, want: time.Minute},
		{span: 6 * time.Hour, minStep: 15 * time.Second, want: 44 * time.Second},
		{span: 7 * 24 * time.Hour, minStep: time.Minute, want: 1210 * time.Second},
		// An explicit step is kept, even below the scrape interval.
		{step: "1m", span: time.Hour, minStep: 5 * time.Minute, want: time.Minute},
		// The step is raised to stay under the Prometheus limit of points.
		{step: "1s", span: 7 * 24 * time.Hour, minStep: time.Minute, want: 55 * time.Second},
		// A subsecond step under the limit is kept (601 points).
		{step: "100ms", span: time.Minute, minStep: time.Minute, want: 100 * time.Millisecond},
		// A subsecond step over the limit is raised to the smallest step under it, to the millisecond (60s / 11000).
		{step: "1ms", span: time.Minute, minStep: time.Minute, want: 6 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("step=%q span=%s min=%s", tt.step, tt.span, tt.minStep), func(t *testing.T) {
			got, err := ResolveStep(tt.step, testNow.Add(-tt.span), testNow, tt.minStep)
			if err != nil || got != tt.want {
				t.Errorf("ResolveStep(%q, %s, %s) = %s, %v, want %s", tt.step, tt.span, tt.minStep, got, err, tt.want)
			}
		})
	}
}

func TestEscapeLabelName(t *testing.T) {
	tests := []struct{ label, want string }{
		{label: "job", want: "job"},
		{label: "__name__", want: "__name__"},
		{label: "http.method", want: "U__http_2e_method"},
		{label: "a/b", want: "U__a_2f_b"},
		// Prometheus unescapes every name starting with U__: such names are escaped to be read back unchanged.
		{label: "U__job", want: "U__U____job"},
		{label: "U__http.method", want: "U__U____http_2e_method"},
		// ':' is valid in legacy metric names but not in label names, nor in the label values path of the Perses proxy.
		{label: "http:method", want: "U__http_3a_method"},
		{label: "http.a:b", want: "U__http_2e_a_3a_b"},
		{label: "U__a:b", want: "U__U____a_3a_b"},
	}
	// The default allowedEndpoints pattern of the label values endpoint in the Perses proxy.
	proxyLabelPattern := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			got := escapeLabelName(tt.label)
			if got != tt.want {
				t.Errorf("escapeLabelName(%q) = %q, want %q", tt.label, got, tt.want)
			}
			if !proxyLabelPattern.MatchString(got) {
				t.Errorf("escapeLabelName(%q) = %q, rejected by the Perses proxy", tt.label, got)
			}
			// The label values endpoint of Prometheus unescapes the names starting with U__ only.
			read := got
			if strings.HasPrefix(read, "U__") {
				read = model.UnescapeName(read, model.ValueEncodingEscaping)
			}
			if read != tt.label {
				t.Errorf("Prometheus reads %q as %q, want %q", got, read, tt.label)
			}
		})
	}
}

func TestSeriesStats(t *testing.T) {
	samples := []model.SamplePair{
		{Timestamp: 1767355200000, Value: 2},
		{Timestamp: 1767355215000, Value: model.SampleValue(math.NaN())},
		{Timestamp: 1767355230000, Value: 1},
		{Timestamp: 1767355245000, Value: 3.33333},
		{Timestamp: 1767355260000, Value: model.SampleValue(math.Inf(1))},
	}
	got, maxValue, ok := SeriesStats(samples, time.UTC)
	want := Stats{Min: 1, Max: 3.333, Avg: 2.111, Last: "+Inf", MinAt: "2026-01-02T12:00:30Z", MaxAt: "2026-01-02T12:00:45Z", NonFinite: 2}
	if !ok || !reflect.DeepEqual(got, want) || maxValue != 3.33333 {
		t.Errorf("SeriesStats() = %+v, %v, %v, want %+v", got, maxValue, ok, want)
	}
	if _, _, ok := SeriesStats([]model.SamplePair{{Value: model.SampleValue(math.Inf(1))}}, time.UTC); ok {
		t.Error("SeriesStats() of a series without finite values is ok")
	}
	// The average of large finite values doesn't overflow.
	large := []model.SamplePair{{Value: math.MaxFloat64}, {Value: math.MaxFloat64}, {Value: -math.MaxFloat64}}
	if got, _, _ := SeriesStats(large, time.UTC); math.IsInf(got.Avg, 0) || math.Abs(got.Avg/(math.MaxFloat64/3)-1) > 1e-9 {
		t.Errorf("average of large values = %v, want about %v", got.Avg, math.MaxFloat64/3)
	}
}

func TestKeepTopSeries(t *testing.T) {
	all := []series{
		{Labels: map[string]string{"job": "p", "handler": "/a"}, sortKey: 1},
		{Labels: map[string]string{"job": "p", "handler": "/b"}, sortKey: 3},
		{Labels: map[string]string{"job": "p", "handler": "/c"}, sortKey: 2},
	}
	top, common := keepTopSeries(all, 2)
	if !reflect.DeepEqual(common, map[string]string{"job": "p"}) {
		t.Errorf("common = %v", common)
	}
	if len(top) != 2 || !reflect.DeepEqual(top[0].Labels, map[string]string{"handler": "/b"}) || !reflect.DeepEqual(top[1].Labels, map[string]string{"handler": "/c"}) {
		t.Errorf("top = %+v", top)
	}

	single, common := keepTopSeries([]series{{Labels: map[string]string{"a": "1"}}}, 5)
	if common != nil || single[0].Labels["a"] != "1" {
		t.Errorf("single series: common = %v, labels = %v", common, single[0].Labels)
	}
	_, common = keepTopSeries([]series{{Labels: map[string]string{"a": "1"}}, {Labels: map[string]string{}}}, 5)
	if common != nil {
		t.Errorf("common = %v, want none (a series has no labels)", common)
	}
}

func TestKeepTopSeriesSortsNaNLast(t *testing.T) {
	all, err := vectorSeries(model.Vector{
		{Metric: model.Metric{"s": "nan"}, Value: model.SampleValue(math.NaN())},
		{Metric: model.Metric{"s": "-inf"}, Value: model.SampleValue(math.Inf(-1))},
		{Metric: model.Metric{"s": "one"}, Value: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	// NaN comes first in the result of Prometheus but is dropped: -Inf is lower than any number, NaN is lower still.
	top, _ := keepTopSeries(all, 2)
	if len(top) != 2 || top[0].Labels["s"] != "one" || top[1].Labels["s"] != "-inf" || top[1].Value != "-Inf" {
		t.Errorf("top = %+v, want one and -inf", top)
	}
}

func TestRound(t *testing.T) {
	tests := []struct{ value, want float64 }{
		{value: 12.34567, want: 12.35},
		{value: 0.000123456, want: 0.0001235},
		{value: 1234.567, want: 1235},
		{value: 123456.789, want: 123457},
		{value: -98765.4, want: -98765},
		// A timestamp keeps all its digits: with 4 significant digits, it would be 1767000000, 4 days earlier.
		{value: 1767355200.123, want: 1767355200},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.value), func(t *testing.T) {
			if got := round(tt.value); got != tt.want {
				t.Errorf("round(%v) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}
