// Copyright 2026 The Sigstore Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package utils_test //nolint:revive

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2" //nolint:revive,staticcheck
)

// fakeToken is not a credential, the tests only check where it ends up.
const fakeToken = "fake-metrics-token-for-unit-test"

// fakeKubectl answers "kubectl create token" with fakeToken and makes "kubectl exec" check that the
// token arrived on stdin. FAKE_KUBECTL_EXEC_FAIL makes the exec fail the way an unreachable pod does.
const fakeKubectl = `#!/bin/sh
case "$1" in
create) echo "` + fakeToken + `" ;;
exec)
  case "$*" in
    "exec -i "*" -- curl "*"-H @- "*) ;;
    *) echo "expected curl to read headers from stdin" >&2; exit 2 ;;
  esac
  [ "$(cat)" = "Authorization: Bearer ` + fakeToken + `" ] || { echo "missing header on stdin" >&2; exit 2; }
  [ -z "$FAKE_KUBECTL_EXEC_FAIL" ] || { echo "error: unable to upgrade connection" >&2; exit 1; }
  echo "fake_metric 1" ;;
*) exit 3 ;;
esac
`

// useFakeKubectl puts fakeKubectl first on PATH and returns a buffer receiving everything written to GinkgoWriter.
func useFakeKubectl(t *testing.T) *bytes.Buffer {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(fakeKubectl), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	logged := &bytes.Buffer{}
	GinkgoWriter.TeeTo(logged)
	t.Cleanup(GinkgoWriter.ClearTeeWriters)
	return logged
}

func TestGetMetricsOutputKeepsTokenOutOfLogs(t *testing.T) {
	logged := useFakeKubectl(t)

	out := GetMetricsOutput("test-ns", "curl-pod")
	if strings.Contains(logged.String(), fakeToken) {
		t.Fatalf("token found in the log:\n%s", logged.String())
	}
	if !strings.Contains(logged.String(), "running: kubectl exec") {
		t.Fatalf("expected the exec command to be logged, got:\n%s", logged.String())
	}
	if out != "fake_metric 1\n" {
		t.Fatalf("GetMetricsOutput() = %q, want the fake metrics; log:\n%s", out, logged.String())
	}
}

func TestMetricsCommandErrorDoesNotContainToken(t *testing.T) {
	logged := useFakeKubectl(t)
	t.Setenv("FAKE_KUBECTL_EXEC_FAIL", "1")

	_, err := Run(metricsCurlCommand("test-ns", "curl-pod", fakeToken))
	if err == nil || !strings.Contains(err.Error(), "unable to upgrade connection") {
		t.Fatalf("expected the simulated exec failure, got: %v", err)
	}
	if strings.Contains(err.Error(), fakeToken) || strings.Contains(logged.String(), fakeToken) {
		t.Fatalf("token found in the error or log:\nerror: %v\nlog:\n%s", err, logged.String())
	}
}
