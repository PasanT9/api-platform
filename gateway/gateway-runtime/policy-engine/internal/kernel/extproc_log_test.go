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

package kernel

import (
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/common/redact"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
)

// A header a policy sets can carry a secret (the budget policy stamps a request with its
// admitted token), so the debug log of what the engine answers masks the sensitive values.
func TestDebugLogOfAResponseMasksSensitiveValues(t *testing.T) {
	kernel := NewKernel()
	kernel.SetSensitiveValues([]string{"admitted-token-value"})
	server := NewExternalProcessorServer(kernel, executor.NewChainExecutor(nil, nil, nil),
		config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil)
	resp := &extprocv3.ProcessingResponse{Response: &extprocv3.ProcessingResponse_RequestHeaders{
		RequestHeaders: &extprocv3.HeadersResponse{Response: &extprocv3.CommonResponse{
			HeaderMutation: &extprocv3.HeaderMutation{SetHeaders: []*corev3.HeaderValueOption{
				{Header: &corev3.HeaderValue{Key: "x-wso2-budget-admitted", RawValue: []byte("admitted-token-value")}},
			}},
		}},
	}}

	logged := server.redactedForLog(resp)

	assert.NotContains(t, logged, "admitted-token-value")
	assert.Contains(t, logged, "x-wso2-budget-admitted", "the rest of the response is still logged")
	assert.Contains(t, logged, redact.RedactedPlaceholder)
}
