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

package dsproxy

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/perses/mcp-server/pkg/tools/internal/tooltest"
	"github.com/perses/spec/go/common"
)

func TestNewClientSendsPersesCredentialsAndMergesParameters(t *testing.T) {
	perses := tooltest.NewClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/perses/proxy/projects/demo/datasources/metrics/api/v1/query" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != tooltest.Authorization {
			t.Errorf("Authorization = %q", got)
		}
		q := r.URL.Query()
		if q.Get("tenant") != "configured" || q.Get("cluster") != "explicit" || q.Get("base") != "persisted" || q.Has("query") {
			t.Errorf("unexpected URL parameters: %s", q.Encode())
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("query") != "up" {
			t.Errorf("unexpected request form: %v, %v", r.PostForm, err)
		}
		w.WriteHeader(http.StatusNoContent)
	})).V1().RESTClient()
	perses.BaseURL = common.MustParseURL(perses.BaseURL.String() + "/perses/?base=persisted")
	address, client, err := NewClient(perses, Ref{Name: "metrics", Project: "demo"}, map[string]string{
		"tenant": "configured", "cluster": "default", "query": "overridden",
	})
	if err != nil {
		t.Fatal(err)
	}
	address.Path += "api/v1/query"
	address.RawQuery += "&cluster=explicit"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, address.String(), strings.NewReader("query=up"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status = %s, want 204", resp.Status)
	}
}

func TestProxyClientRejectsRedirectsAndOversizedResponses(t *testing.T) {
	perses := tooltest.NewClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/proxy/globaldatasources/logs/redirect":
			http.Redirect(w, r, "/never", http.StatusFound)
		case "/proxy/globaldatasources/logs/large":
			_, _ = io.WriteString(w, strings.Repeat("x", MaxBodyBytes+1))
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})).V1().RESTClient()
	address, client, err := NewClient(perses, Ref{Name: "logs"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		path string
		want error
	}{{"redirect", &HTTPError{}}, {"large", ErrResponseTooLarge}} {
		t.Run(tt.path, func(t *testing.T) {
			endpoint := *address
			endpoint.Path += tt.path
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, endpoint.String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if resp != nil {
				_, err = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			if tt.path == "redirect" {
				var redirect *HTTPError
				if !errors.As(err, &redirect) || redirect.Status != "302 Found" {
					t.Fatalf("error = %v, want HTTP 302", err)
				}
			} else if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestErrorMessageKeepsValidUTF8(t *testing.T) {
	got := ErrorMessage([]byte("a" + strings.Repeat("é", MaxErrorLength)))
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "...") {
		t.Errorf("ErrorMessage() = %q, want valid UTF-8 ending with ...", got)
	}
	if got = ErrorMessage([]byte("caf\xe9 down")); got != "caf down" {
		t.Errorf("ErrorMessage() = %q, want the invalid bytes removed", got)
	}
}
