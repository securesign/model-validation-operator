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

	"github.com/go-logr/logr"
	. "github.com/onsi/ginkgo/v2" //nolint:revive,staticcheck
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/sigstore/model-validation-operator/internal/validation"
)

// fakeToken is not a credential, the tests only check where it ends up.
const fakeToken = "fake-metrics-token-for-unit-test"

// fakeKubectl checks the ConfigMap manifest and metrics header passed on stdin.
const fakeKubectl = `#!/bin/sh
case "$1 $2" in
"create configmap")
  [ -z "$FAKE_CONFIGMAP_FAIL" ] || { echo "missing fixture" >&2; exit 1; }
  echo "kind: ConfigMap" ;;
"apply -f")
  [ "$3" = "-" ] && [ "$(cat)" = "kind: ConfigMap" ] || exit 1 ;;
"create token") echo "` + fakeToken + `" ;;
"exec -i")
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
	// Run changes the working directory to the project root.
	t.Chdir(".")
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

func TestCreateModelFixtureConfigMap(t *testing.T) {
	logged := useFakeKubectl(t)
	require.NoError(t, CreateModelFixtureConfigMap("test-ns"))
	assert.Contains(t, logged.String(), "kubectl create configmap e2e-model-fixture -n test-ns")
	assert.Contains(t, logged.String(), "--from-file="+ModelFixtureDir+"/model")
	assert.Contains(t, logged.String(), "--from-file="+ModelFixtureDir+"/keys")
	assert.Contains(t, logged.String(), "--dry-run=client")
	assert.Contains(t, logged.String(), "-o yaml")
	assert.Contains(t, logged.String(), "kubectl apply -f -")

	logged.Reset()
	t.Setenv("FAKE_CONFIGMAP_FAIL", "1")
	assert.ErrorContains(t, CreateModelFixtureConfigMap("test-ns"), "missing fixture")
	assert.NotContains(t, logged.String(), "kubectl apply")
}

func TestFixturePodDataMountsModelFiles(t *testing.T) {
	root, err := GetProjectDir()
	require.NoError(t, err)
	tmpl, err := os.ReadFile(filepath.Join(root, "test/e2e/testdata/pod_template.yaml"))
	require.NoError(t, err)
	out, err := executeTemplate(tmpl, FixturePodData("pod", "ns", "model", "batch"))
	require.NoError(t, err)
	var pod corev1.Pod
	require.NoError(t, yaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), len(out)).Decode(&pod))

	require.Len(t, pod.Spec.Volumes, 1)
	volume := pod.Spec.Volumes[0]
	require.NotNil(t, volume.ConfigMap)
	assert.Equal(t, ModelFixtureConfigMapName, volume.ConfigMap.Name)
	assert.Nil(t, volume.HostPath)

	// Mount individual files so the validator never walks ConfigMap symlinks.
	require.Len(t, pod.Spec.Containers, 1)
	mounts := pod.Spec.Containers[0].VolumeMounts
	paths := []string{
		"/data/config.json", "/data/weights.bin", "/data/model.sig",
		"/keys/test_public_key.pub", "/keys/test_invalid_public_key.pub",
	}
	require.Len(t, mounts, len(paths))
	for _, path := range paths {
		assert.Contains(t, mounts, corev1.VolumeMount{
			Name: volume.Name, MountPath: path, SubPath: filepath.Base(path), ReadOnly: true,
		})
	}
}

func TestModelFixtureVerifiesWithItsKeyOnly(t *testing.T) {
	root, err := GetProjectDir()
	require.NoError(t, err)
	dir := filepath.Join(root, ModelFixtureDir)
	verify := func(key string) error {
		return validation.Validate(t.Context(), validation.Config{
			Method:        "key",
			ModelPath:     filepath.Join(dir, "model"),
			SignaturePath: filepath.Join(dir, "model", "model.sig"),
			PublicKeyPath: filepath.Join(dir, "keys", key),
		}, logr.Discard())
	}

	require.NoError(t, verify("test_public_key.pub"))
	assert.ErrorContains(t, verify("test_invalid_public_key.pub"), "verification failed")
}
