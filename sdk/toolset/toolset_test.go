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

package toolset_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolset"
)

func text(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("result has %d contents, want 1", len(result.Content))
	}
	content, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is a %T, want text", result.Content[0])
	}
	return content.Text
}

func TestJSONResultIsCompactWithoutHTMLEscaping(t *testing.T) {
	result, err := toolset.JSONResult(map[string]any{"query": "rate(x[5m]) > 0 & y < 1", "n": 1})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := text(t, result), `{"n":1,"query":"rate(x[5m]) > 0 & y < 1"}`; got != want {
		t.Errorf("JSONResult() = %s, want %s", got, want)
	}
	if _, err = toolset.JSONResult(func() {}); err == nil {
		t.Error("JSONResult() of a function succeeded")
	}
}

func TestNewToolDecodesTheInputAndEncodesTheOutput(t *testing.T) {
	type input struct {
		Query string `json:"query"`
	}
	tool := toolset.NewTool(&mcp.Tool{Name: "perses_test"}, func(_ context.Context, _ toolset.Env, in input) (any, error) {
		if in.Query == "fail" {
			return nil, errors.New("failed")
		}
		return map[string]string{"echo": in.Query + " <&>"}, nil
	})
	result, err := tool.Handler(t.Context(), nil, json.RawMessage(`{"query":"up"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := text(t, result); got != `{"echo":"up <&>"}` {
		t.Errorf("result = %s", got)
	}
	if _, err = tool.Handler(t.Context(), nil, json.RawMessage(`{"query":"fail"}`)); err == nil || err.Error() != "failed" {
		t.Errorf("error = %v, want failed", err)
	}
	if _, err = tool.Handler(t.Context(), nil, json.RawMessage(`{"query":1}`)); err == nil {
		t.Error("invalid input accepted")
	}
}

// TestNewToolDecodesTheFieldNamesCaseSensitively checks that the handler only sees the properties that the input
// schema validates, as the go-sdk decodes the typed inputs: a differently-cased key is not decoded.
func TestNewToolDecodesTheFieldNamesCaseSensitively(t *testing.T) {
	type input struct {
		Query  string `json:"query"`
		Labels struct {
			Job string `json:"job"`
		} `json:"labels"`
	}
	tool := toolset.NewTool(&mcp.Tool{Name: "perses_test"}, func(_ context.Context, _ toolset.Env, in input) (any, error) {
		return in, nil
	})
	for _, tt := range []struct{ args, want string }{
		{args: `{"query":"up","labels":{"job":"node"}}`, want: `{"query":"up","labels":{"job":"node"}}`},
		{args: `{"Query":"up","LABELS":{"job":"node"}}`, want: `{"query":"","labels":{"job":""}}`},
		{args: `{"query":"up","labels":{"Job":"node"}}`, want: `{"query":"up","labels":{"job":""}}`},
	} {
		result, err := tool.Handler(t.Context(), nil, json.RawMessage(tt.args))
		if err != nil {
			t.Fatal(err)
		}
		if got := text(t, result); got != tt.want {
			t.Errorf("Handler(%s) = %s, want %s", tt.args, got, tt.want)
		}
	}
}

func TestReadOnlyAnnotations(t *testing.T) {
	a := toolset.ReadOnlyAnnotations("Lists things")
	if a.Title != "Lists things" || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint ||
		!a.IdempotentHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("ReadOnlyAnnotations() = %+v", a)
	}
}

func TestErrorMessageKeepsValidUTF8(t *testing.T) {
	got := toolset.ErrorMessage([]byte("a" + strings.Repeat("é", toolset.MaxErrorLength)))
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "...") {
		t.Errorf("ErrorMessage() = %q, want valid UTF-8 ending with ...", got)
	}
	if got = toolset.ErrorMessage([]byte("caf\xe9 down")); got != "caf down" {
		t.Errorf("ErrorMessage() = %q, want the invalid bytes removed", got)
	}
	if got = toolset.ErrorMessage([]byte(`{"message":"forbidden"}`)); got != "forbidden" {
		t.Errorf("ErrorMessage() = %q, want the Perses message", got)
	}
}

func TestHTTPErrorAndDirectURLError(t *testing.T) {
	if got := (&toolset.HTTPError{Status: "502 Bad Gateway"}).Error(); got != "HTTP 502 Bad Gateway" {
		t.Errorf("Error() = %s", got)
	}
	if got := (&toolset.HTTPError{Status: "403 Forbidden", Message: "denied"}).Error(); got != "HTTP 403 Forbidden: denied" {
		t.Errorf("Error() = %s", got)
	}
	err := toolset.DirectURLError(toolset.Ref{Name: "logs", Project: "demo"})
	if !errors.Is(err, toolset.ErrNoProxy) || !strings.HasPrefix(err.Error(), "datasource 'logs' of project 'demo' uses a directUrl") {
		t.Errorf("DirectURLError() = %v", err)
	}
}

func TestQueryParamsTransportKeepsTheParametersOfTheRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("tenant") != "configured" || q.Get("cluster") != "explicit" || q.Has("query") || len(q["cluster"]) != 1 {
			t.Errorf("unexpected URL parameters: %s", q.Encode())
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("query") != "up" {
			t.Errorf("unexpected request form: %v, %v", r.PostForm, err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	transport, err := toolset.QueryParamsTransport(server.Client().Transport, map[string]string{
		"tenant": "configured", "cluster": "default", "query": "overridden",
	})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/v1/query?cluster=explicit", strings.NewReader("query=up"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status = %s, want 204", resp.Status)
	}
	if req.URL.RawQuery != "cluster=explicit" {
		t.Errorf("the request was modified: %s", req.URL.RawQuery)
	}
}

func TestQueryParamsTransportRejectsANonReplayableForm(t *testing.T) {
	transport, err := toolset.QueryParamsTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("the request was sent")
		return nil, errors.New("sent")
	}), map[string]string{"tenant": "configured"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.invalid", io.NopCloser(strings.NewReader("tenant=explicit")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err = transport.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "no GetBody") {
		t.Errorf("RoundTrip() error = %v, want no GetBody", err)
	}
}

func TestQueryParamsTransportRequiresNext(t *testing.T) {
	if _, err := toolset.QueryParamsTransport(nil, nil); err == nil {
		t.Fatal("QueryParamsTransport(nil, nil) succeeded")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
