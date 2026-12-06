/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package utils

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a server chose to send must not come back inside our errors: the HTTP client quotes a
// redirect's Location and target, and the response line it could not read; encoding/json
// names a character or a number of the payload.

const serverText = "TEXT-THE-SERVER-CHOSE"

// closedPort is an address nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

// rawServer answers every connection with the given bytes and closes it.
func rawServer(t *testing.T, answer string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("local listener unavailable: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil || strings.TrimSpace(line) == "" {
						break
					}
				}
				_, _ = c.Write([]byte(answer))
			}()
		}
	}()
	return "http://" + l.Addr().String()
}

// misbehavingServers are servers whose answers make the client's error quote what they sent,
// by name, each with the base URL to call.
func misbehavingServers(t *testing.T) map[string]string {
	t.Helper()
	redirect := func(location string) string {
		return newHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusTemporaryRedirect)
		})).URL
	}
	servers := map[string]string{
		"a Location that does not parse":      redirect("/next/%zz?" + serverText),
		"a redirect loop":                     redirect("/loop?" + serverText),
		"a redirect to an address that fails": redirect("http://" + closedPort(t) + "/" + serverText),
		"a status line that is not HTTP":      rawServer(t, "HTTP/1.1 "+serverText+" nope\r\n\r\n"),
		"a response that is not HTTP":         rawServer(t, serverText+"\r\n\r\n"),
	}
	return servers
}

func TestSendFailure_NeverQuotesWhatTheServerChose(t *testing.T) {
	for name, base := range misbehavingServers(t) {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, base+"/gateways/gw-1/pricing", strings.NewReader("{}"))
			require.NoError(t, err)

			_, err = testHTTPClient().Do(req)
			require.Error(t, err)
			got := SendFailure(req, err)

			require.Error(t, got)
			assert.NotContains(t, got.Error(), serverText)
			assert.NotContains(t, got.Error(), "Location", "the client's own wording about a redirect is dropped too")
		})
	}
}

func TestSendFailure_KeepsWhatTheNetworkReportsOnItsOwn(t *testing.T) {
	t.Run("a refused connection", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+closedPort(t)+"/budgets", nil)
		_, err := testHTTPClient().Do(req)
		got := SendFailure(req, err)
		require.Error(t, got)
		assert.Contains(t, got.Error(), "connection refused")
	})
	t.Run("a timeout", func(t *testing.T) {
		server := newHTTPTestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/budgets", nil)
		_, err := testHTTPClient().Do(req)
		got := SendFailure(req, err)
		require.Error(t, got)
		assert.True(t, errors.Is(got, context.DeadlineExceeded), "callers can still tell it was a timeout: %v", got)
	})
	t.Run("a connection closed without an answer", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, rawServer(t, "")+"/budgets", nil)
		_, err := testHTTPClient().Do(req)
		got := SendFailure(req, err)
		require.Error(t, got)
		assert.Contains(t, got.Error(), "EOF")
	})
	t.Run("no error", func(t *testing.T) {
		assert.NoError(t, SendFailure(&http.Request{}, nil))
	})
}

func TestDecodeFailure_NamesTheFieldAndNeverThePayload(t *testing.T) {
	type limit struct {
		Amount string `json:"amount"`
	}
	var doc struct {
		Limit limit `json:"limit"`
	}
	for name, tc := range map[string]struct {
		payload string
		want    string
	}{
		"a number where text belongs": {`{"limit": {"amount": 424242.5}}`, "limit.amount"},
		"text that is not JSON":       {`{"limit": {"amount": ` + serverText + `}}`, "byte"},
	} {
		t.Run(name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.payload), &doc)
			require.Error(t, err)
			got := DecodeFailure(err)
			require.Error(t, got)
			assert.Contains(t, got.Error(), tc.want)
			for _, leaked := range []string{"424242", serverText, "invalid character", "'T'"} {
				assert.NotContains(t, got.Error(), leaked)
			}
		})
	}
	t.Run("an empty body", func(t *testing.T) {
		got := DecodeFailure(json.Unmarshal(nil, &doc))
		require.Error(t, got)
	})
	t.Run("no error", func(t *testing.T) {
		assert.NoError(t, DecodeFailure(nil))
	})
}

// The two answers the controller reads from the control plane keep the same rule.
func TestControlPlaneAnswers_NeverQuoteWhatTheServerChose(t *testing.T) {
	svcFor := func(base string) *APIUtilsService {
		return NewAPIUtilsService(PlatformAPIConfig{BaseURL: base, Token: "test-token"}, testHTTPClient(),
			slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	for name, base := range misbehavingServers(t) {
		t.Run("budgets, "+name, func(t *testing.T) {
			_, err := svcFor(base).FetchBudgets()
			require.Error(t, err)
			assert.NotContains(t, err.Error(), serverText)
		})
		t.Run("resources, "+name, func(t *testing.T) {
			_, err := svcFor(base).PushGatewayResources("gw-1", GatewayResourcesRequest{})
			require.Error(t, err)
			assert.NotContains(t, err.Error(), serverText)
		})
	}
	answer := func(body string) string {
		return newHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, body)
		})).URL
	}
	t.Run("a budgets answer with a wrong type", func(t *testing.T) {
		_, err := svcFor(answer(`[{"budgetId": 987654}]`)).FetchBudgets()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "987654")
		assert.Contains(t, err.Error(), "budgetId", "the field is named")
	})
	t.Run("a budgets answer that is not JSON", func(t *testing.T) {
		_, err := svcFor(answer(`[{"budgetId": ` + serverText + `}]`)).FetchBudgets()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "invalid character")
	})
	t.Run("a resources answer with a wrong type", func(t *testing.T) {
		_, err := svcFor(answer(`{"total": 424242.5}`)).PushGatewayResources("gw-1", GatewayResourcesRequest{})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "424242")
	})
}
