/*
Copyright 2026 Scality.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"

	"github.com/go-logr/logr/funcr"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

var _ = Describe("getRegistryServerCA", func() {
	// logs records the messages logged at the default (Info) level
	var logs []string
	var ctx context.Context

	BeforeEach(func() {
		logs = nil
		ctx = logf.IntoContext(context.Background(), funcr.New(func(_, args string) {
			logs = append(logs, args)
		}, funcr.Options{Verbosity: 0}))
	})

	serverSecret := func(node string, data map[string][]byte) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "rs-external-server-" + safeNodeName(node), Namespace: "ns"},
			Data:       data,
		}
	}

	It("returns the CA of the first certificate that has one", func() {
		c := fake.NewClientBuilder().WithObjects(
			serverSecret("node-1", map[string][]byte{"tls.crt": []byte("crt")}),
			serverSecret("node-2", map[string][]byte{"tls.crt": []byte("crt"), "ca.crt": []byte("ca")}),
		).Build()

		ca, secretName := getRegistryServerCA(ctx, c, "ns", []string{"node-1", "node-2"})

		Expect(ca).To(Equal("ca"))
		Expect(secretName).To(Equal("rs-external-server-" + safeNodeName("node-2")))
		Expect(logs).To(BeEmpty())
	})

	It("stays quiet while no certificate is issued", func() {
		c := fake.NewClientBuilder().Build()

		ca, _ := getRegistryServerCA(ctx, c, "ns", []string{"node-1"})

		Expect(ca).To(BeEmpty())
		Expect(logs).To(BeEmpty())
	})

	It("logs at the default level when the issued certificates have no CA", func() {
		c := fake.NewClientBuilder().WithObjects(
			serverSecret("node-1", map[string][]byte{"tls.crt": []byte("crt"), "tls.key": []byte("key")}),
		).Build()

		ca, _ := getRegistryServerCA(ctx, c, "ns", []string{"node-1"})

		Expect(ca).To(BeEmpty())
		Expect(logs).To(ConsistOf(SatisfyAll(
			ContainSubstring("have no ca.crt"),
			ContainSubstring("rs-external-server-"+safeNodeName("node-1")),
		)))
	})
})
