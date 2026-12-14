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

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2" //nolint:revive
	. "github.com/onsi/gomega"    //nolint:revive
	corev1 "k8s.io/api/core/v1"

	utils "github.com/sigstore/model-validation-operator/test/utils"
)

func expectFIPSOnly(namespace, podName, containerName string) {
	if os.Getenv("E2E_FIPS_ONLY") != "1" {
		return
	}

	GinkgoHelper()
	By(fmt.Sprintf("checking FIPS-only mode in %s/%s", podName, containerName))

	var pod corev1.Pod
	Expect(utils.KubectlGetJSON("pod", podName, namespace, &pod)).To(Succeed())
	Expect(pod.Spec.NodeName).NotTo(BeEmpty())

	statuses := slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses)
	index := slices.IndexFunc(statuses, func(status corev1.ContainerStatus) bool {
		return status.Name == containerName
	})
	Expect(index).To(BeNumerically(">=", 0), "container status for %s", containerName)
	id, isContainerd := strings.CutPrefix(statuses[index].ContainerID, "containerd://")
	Expect(isContainerd && id != "").To(BeTrue(), "expected a Kind container ID for %s", containerName)

	// The images are distroless, and the agent may already have exited.
	// Inspect the launch environment recorded by containerd on the Kind node.
	cmd := exec.Command(os.Getenv("E2E_KIND_PROVIDER"), "exec", pod.Spec.NodeName, "crictl", "inspect",
		"--output", "go-template", "--template", "{{range .info.runtimeSpec.process.env}}{{println .}}{{end}}", id)
	output, err := cmd.Output()
	Expect(err).NotTo(HaveOccurred(), "could not inspect the launch environment for %s", containerName)

	// A Pod override can appear alongside the image default in the launch environment.
	var settings []string
	for _, entry := range strings.Split(string(output), "\n") {
		if strings.HasPrefix(entry, "GODEBUG=") {
			settings = append(settings, entry)
		}
	}
	Expect(settings).To(Equal([]string{"GODEBUG=fips140=only"}),
		"%s must start with GODEBUG=fips140=only", containerName)
}
