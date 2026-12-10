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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/scality/metalk8s-registry-operator/charts"
	"github.com/scality/metalk8s-registry-operator/internal/utils"
)

var _ = Describe("Registry Server manifests", func() {
	It("runs the server without a ServiceAccount token", func() {
		component := utils.NewRegistryComponent(context.Background())
		Expect(component.LoadManifests(charts.RegistryServerManifests)).To(Succeed())
		Expect(component.StatefulSets).To(HaveLen(1))
		Expect(component.StatefulSets[0].Spec.Template.Spec.ServiceAccountName).To(Equal("default"))
		Expect(component.StatefulSets[0].Spec.Template.Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
		Expect(component.UnstructuredObjects).To(BeEmpty())
		Expect(component.ServiceMonitors).To(BeEmpty())
	})
})

var _ = Describe("Registry Server metrics manifests", func() {
	var component *utils.RegistryComponent

	BeforeEach(func() {
		component = utils.NewRegistryComponent(context.Background())
		Expect(component.LoadManifests(charts.RegistryServerMetricsManifests)).To(Succeed())
	})

	It("declares the metrics auth resources and the ServiceMonitor", func() {
		Expect(component.StatefulSets).To(BeEmpty())
		Expect(component.ClusterRoles).To(HaveLen(1))
		Expect(component.ClusterRoles[0].Rules).To(ContainElements(
			HaveField("Resources", ConsistOf("tokenreviews")),
			HaveField("Resources", ConsistOf("subjectaccessreviews")),
		))
		Expect(component.ClusterRoleBindings).To(HaveLen(1))
		Expect(component.ServiceMonitors).To(HaveLen(1))
		// The ServiceAccount has no dedicated slice
		Expect(component.UnstructuredObjects).To(ContainElement(SatisfyAll(
			HaveField("Object", HaveKeyWithValue("kind", "ServiceAccount")),
		)))
	})

	It("scrapes the metrics port over HTTPS with the Prometheus token", func() {
		endpoints := component.ServiceMonitors[0].Spec.Endpoints
		Expect(endpoints).To(HaveLen(1))
		Expect(endpoints[0].Port).To(Equal("metrics"))
		Expect(endpoints[0].Path).To(Equal("/metrics"))
		Expect(endpoints[0].Scheme.String()).To(Equal("https"))
		Expect(endpoints[0].BearerTokenFile).To(Equal("/var/run/secrets/kubernetes.io/serviceaccount/token")) //nolint:staticcheck // checks the deprecated field of the manifest
		Expect(endpoints[0].TLSConfig).NotTo(BeNil())
		Expect(endpoints[0].TLSConfig.InsecureSkipVerify).To(BeNil())
	})

	It("moves the ServiceAccount subject and the TLS server name to the Registry namespace", func() {
		changeComponentNamespace(component, "my-namespace")

		Expect(component.ClusterRoleBindings[0].Subjects).To(ConsistOf(rbacv1.Subject{
			Kind:      "ServiceAccount",
			Name:      "metalk8s-registry-server",
			Namespace: "my-namespace",
		}))
		Expect(component.ServiceMonitors[0].Spec.Endpoints[0].TLSConfig.ServerName).To(
			HaveValue(Equal("metalk8s-registry-server.my-namespace.svc")),
		)
	})
})

var _ = Describe("setServiceMonitorCASecret", func() {
	It("sets the CA Secret of the endpoints that trust a Secret", func() {
		serviceMonitor := &monitoringv1.ServiceMonitor{}
		serviceMonitor.Spec.Endpoints = []monitoringv1.Endpoint{
			{Port: "no-tls"},
			{Port: "secret-ca"},
		}
		serviceMonitor.Spec.Endpoints[1].TLSConfig = &monitoringv1.TLSConfig{}
		serviceMonitor.Spec.Endpoints[1].TLSConfig.CA.Secret = &corev1.SecretKeySelector{Key: "ca.crt"}

		setServiceMonitorCASecret(serviceMonitor, "rs-external-server-node-1")

		Expect(serviceMonitor.Spec.Endpoints[0].TLSConfig).To(BeNil())
		Expect(serviceMonitor.Spec.Endpoints[1].TLSConfig.CA.Secret.Name).To(Equal("rs-external-server-node-1"))
		Expect(serviceMonitor.Spec.Endpoints[1].TLSConfig.CA.Secret.Key).To(Equal("ca.crt"))
	})
})
