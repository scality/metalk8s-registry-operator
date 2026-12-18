/*
Copyright 2025 Scality.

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

package integration

import (
	"context"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gstruct"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	cmv1 "github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1"
	cmmetav1 "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	metalk8sv1alpha1 "github.com/scality/metalk8s-registry-operator/api/v1alpha1"
)

// legacyMTLSCAHashAnnotation is the annotation that restarted the node agent pods
// when the mTLS CA changed. The node agent now reloads the CA file instead.
const legacyMTLSCAHashAnnotation = "registry.metalk8s.scality.com/mtls-ca-hash"

// nolint:dupl
var _ = Describe("Registry Controller", func() {
	ctx := context.Background()
	timeout := 10 * time.Second
	interval := 1 * time.Second

	const secretNamespace = "metalk8s-secret"

	BeforeEach(func() {
		By("Loading the registry node agent manifests")
		registryNodeAgentManifests, err := os.ReadFile("../../dist/registry-node-agent.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(registryNodeAgent.LoadManifests(registryNodeAgentManifests)).To(Succeed())
		// We flush ValidatingWebhookConfigurations because in envtest there is no webhook server,
		// so the API server call times out and status is never updated.
		registryNodeAgent.ValidatingWebhookConfigurations = registryNodeAgent.ValidatingWebhookConfigurations[:0]

		By("Loading the registry server agent manifests")
		registryServerManifests, err := os.ReadFile("../../charts/registry-server.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(registryServer.LoadManifests(registryServerManifests)).To(Succeed())

		By("creating the namespace and CA secret required by the Registry")
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: secretNamespace}}
		if err := k8sClient.Create(ctx, ns); err != nil && !errors.IsAlreadyExists(err) {
			Expect(err).NotTo(HaveOccurred())
		}
		caSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "registry-agent-mtls-ca", Namespace: secretNamespace},
			Data:       map[string][]byte{"ca.crt": []byte("dummy-ca-cert")},
		}
		if err := k8sClient.Create(ctx, caSecret); err != nil && !errors.IsAlreadyExists(err) {
			Expect(err).NotTo(HaveOccurred())
		}
	})

	AfterEach(func() {
		By("deleting the CA secret")
		caSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "registry-agent-mtls-ca", Namespace: secretNamespace},
		}
		Expect(k8sClient.Delete(ctx, caSecret)).To(Succeed())

		By("flushing the registry node agent and registry server resources")
		registryNodeAgent.Flush()
		registryServer.Flush()
	})

	Context("When reconciling a new resource without selected nodes on registry", func() {
		It("should successfully reconcile the resource with a zero status", func() {
			resourceName := "test-new-resource"
			typeNamespacedName := types.NamespacedName{
				Name: resourceName,
			}

			By("creating the custom resource for the Kind Registry")
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: resourceName,
				},
			}

			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-1"),
					NodeSelector: map[string]string{
						"registry": "test2",
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-server",
							Tag:        ptr.To("v1.0.0"),
							PullPolicy: ptr.To(corev1.PullNever),
							PullSecrets: []corev1.LocalObjectReference{
								{
									Name: "registry-pull-secret",
								},
							},
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{},
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-agent",
							Tag:        ptr.To("v1.2.3"),
							PullPolicy: ptr.To(corev1.PullAlways),
							PullSecrets: []corev1.LocalObjectReference{
								{
									Name: "registry-pull-secret",
								},
							},
						},
					},
				}
				return nil
			})

			Expect(err).NotTo(HaveOccurred())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)

			By("checking the custom resource for the Kind Registry")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, typeNamespacedName, createdResource)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.SelectedNodes).To(BeEmpty())
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryUnavailable"),
					"Message":            Equal("The registry is not available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotAvailable"),
					"Message":            Equal("The registry agent is not available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(BeEmpty())

			By("deleting the custom resource for the Kind Registry")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)
		})
	})

	Context("When reconciling a new resource with selected nodes on registry", func() {
		It("should successfully reconcile the resource with a non-zero status", func() {
			resourceName := "test-new-resource-with-nodes"
			typeNamespacedName := types.NamespacedName{
				Name: resourceName,
			}

			By("Creating Nodes with labels matching the registry resource to add selected nodes")
			node3Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-3",
					Labels: map[string]string{
						"registry": "test3",
					},
				},
			}
			node4Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-4",
					Labels: map[string]string{
						"registry": "test3",
					},
				},
			}
			// Use your k8sClient to create the node
			Expect(k8sClient.Create(ctx, node3Resource)).To(Succeed())
			Expect(k8sClient.Create(ctx, node4Resource)).To(Succeed())

			node3Resource.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.3"}}
			node4Resource.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.4"}}
			Expect(k8sClient.Status().Update(ctx, node3Resource)).To(Succeed())
			Expect(k8sClient.Status().Update(ctx, node4Resource)).To(Succeed())

			DeferCleanup(func() {
				_ = k8sClient.Delete(ctx, node3Resource)
				_ = k8sClient.Delete(ctx, node4Resource)
			})

			By("creating the custom resource for the Kind Registry")
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: resourceName,
				},
			}

			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-2"),
					NodeSelector: map[string]string{
						"registry": "test3",
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-server",
							Tag:        ptr.To("v1.0.0"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{},
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-agent",
							Tag:        ptr.To("v1.2.3"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
				}
				return nil
			})

			Expect(err).NotTo(HaveOccurred())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)

			By("checking the custom resource for the Kind Registry")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, typeNamespacedName, createdResource)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeTrue()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(Equal(2)))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.SelectedNodes).To(ConsistOf("node-3", "node-4"))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAvailable"),
					"Message":            Equal("The registry is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentAvailable"),
					"Message":            Equal("The registry agent is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-3"))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-4"))
			Expect(createdResource.Status.StatusPerNode["node-3"].Agent.Available).To(BeTrue())
			Expect(createdResource.Status.StatusPerNode["node-4"].Agent.Available).To(BeTrue())

			By("checking the generated Services")
			serviceResource1 := &corev1.Service{}
			serviceResource2 := &corev1.Service{}
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-internal-server-node-3",
						Namespace: "namespace-test-2",
					},
					serviceResource1,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-internal-server-node-4",
						Namespace: "namespace-test-2",
					},
					serviceResource2,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			By("checking the generated External Server Certificates")
			extServerCertificateResource1 := &cmv1.Certificate{}
			extServerCertificateResource2 := &cmv1.Certificate{}
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-external-server-node-3",
						Namespace: "namespace-test-2",
					},
					extServerCertificateResource1,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-external-server-node-4",
						Namespace: "namespace-test-2",
					},
					extServerCertificateResource2,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			By("checking the generated INternal Server Certificates")
			intServerCertificateResource1 := &cmv1.Certificate{}
			intServerCertificateResource2 := &cmv1.Certificate{}
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-internal-server-node-3",
						Namespace: "namespace-test-2",
					},
					intServerCertificateResource1,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-internal-server-node-4",
						Namespace: "namespace-test-2",
					},
					intServerCertificateResource2,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			By("checking the generated Internal Client Certificates")
			intClientCertificateResource1 := &cmv1.Certificate{}
			intClientCertificateResource2 := &cmv1.Certificate{}
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-internal-client-node-3",
						Namespace: "namespace-test-2",
					},
					intClientCertificateResource1,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "rna-internal-client-node-4",
						Namespace: "namespace-test-2",
					},
					intClientCertificateResource2,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			By("checking the generated StatefulSets")
			statefulSetResource1 := &appsv1.StatefulSet{}
			statefulSetResource2 := &appsv1.StatefulSet{}
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "metalk8s-registry-node-agent-node-3",
						Namespace: "namespace-test-2",
					},
					statefulSetResource1,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())
			Eventually(func() bool {
				err := k8sClient.Get(
					ctx,
					types.NamespacedName{
						Name:      "metalk8s-registry-node-agent-node-4",
						Namespace: "namespace-test-2",
					},
					statefulSetResource2,
				)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			By("waiting for the registry reachability IPs in status")
			updatedResource := &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, typeNamespacedName, updatedResource)).To(Succeed())
				g.Expect(updatedResource.Status.ClusterIP).NotTo(BeEmpty())
				g.Expect(updatedResource.Status.NodeIPs).To(ConsistOf("10.0.0.3", "10.0.0.4"))
			}, timeout, interval).Should(Succeed())

			By("checking the registry server ClusterIP Service")
			rsService := &corev1.Service{}
			Expect(k8sClient.Get(
				ctx,
				types.NamespacedName{Name: "metalk8s-registry-server", Namespace: "namespace-test-2"},
				rsService,
			)).To(Succeed())
			Expect(rsService.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
			Expect(rsService.Spec.ClusterIP).To(Equal(updatedResource.Status.ClusterIP))

			By("checking the registry server cert SANs include the node IP, the ClusterIP and the Service DNS names")
			rsCert := &cmv1.Certificate{}
			Expect(k8sClient.Get(
				ctx,
				types.NamespacedName{Name: "rs-external-server-node-3", Namespace: "namespace-test-2"},
				rsCert,
			)).To(Succeed())
			Expect(rsCert.Spec.IPAddresses).To(ContainElements("10.0.0.3", rsService.Spec.ClusterIP))
			Expect(rsCert.Spec.DNSNames).To(ContainElements(
				"metalk8s-registry-server",
				"metalk8s-registry-server.namespace-test-2",
				"metalk8s-registry-server.namespace-test-2.svc",
				"metalk8s-registry-server.namespace-test-2.svc.cluster.local",
			))

			By("checking the generated containerd mirror ConfigMap")
			mirrorCM := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-containerd-mirror",
				Namespace: "namespace-test-2",
			}, mirrorCM)).To(Succeed())
			Expect(mirrorCM.Annotations).To(HaveKeyWithValue("registry.metalk8s.scality.com/certs-d-subdir", "_default"))
			Expect(mirrorCM.OwnerReferences).NotTo(BeEmpty())
			hosts := mirrorCM.Data["hosts.toml"]
			Expect(hosts).To(HavePrefix("[host.\"https://" + rsService.Spec.ClusterIP + ":5000\"]"))
			Expect(hosts).To(ContainSubstring("[host.\"https://10.0.0.3:5000\"]"))
			Expect(hosts).To(ContainSubstring("[host.\"https://10.0.0.4:5000\"]"))

			By("checking the registry server StatefulSet uses host networking and binds to the node IP")
			rsStatefulSet := &appsv1.StatefulSet{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-server-node-3",
				Namespace: "namespace-test-2",
			}, rsStatefulSet)).To(Succeed())
			Expect(rsStatefulSet.Spec.Template.Spec.HostNetwork).To(BeTrue())
			Expect(rsStatefulSet.Spec.Template.Spec.Containers[0].Env).To(
				ContainElement(corev1.EnvVar{Name: "HTTP_ADDR", Value: "10.0.0.3:5000"}),
			)

			By("checking the registry server metrics listener is off while monitoring is disabled")
			Expect(rsStatefulSet.Spec.Template.Spec.Containers[0].Env).NotTo(ContainElement(
				HaveField("Name", HavePrefix("METRICS_")),
			))
			Expect(rsStatefulSet.Spec.Template.Spec.Containers[0].Env).NotTo(ContainElement(HaveField("Name", "REGISTRY_NAME")))
			Expect(rsStatefulSet.Spec.Template.Spec.Containers[0].Ports).NotTo(ContainElement(HaveField("Name", "metrics")))
			Expect(rsService.Spec.Ports).NotTo(ContainElement(HaveField("Name", "metrics")))

			By("checking the registry server has no token nor metrics permissions while monitoring is disabled")
			Expect(rsStatefulSet.Spec.Template.Spec.ServiceAccountName).To(Equal("default"))
			Expect(rsStatefulSet.Spec.Template.Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			Expect(errors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-server",
				Namespace: "namespace-test-2",
			}, &corev1.ServiceAccount{}))).To(BeTrue())
			Expect(errors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
				Name: "metalk8s-registry-server-metrics-auth-rolebinding",
			}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
			Expect(errors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
				Name: "metalk8s-registry-server-metrics-auth-role",
			}, &rbacv1.ClusterRole{}))).To(BeTrue())

			By("waiting for the containerd mirror sync status")
			Eventually(func(g Gomega) {
				updated := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, typeNamespacedName, updated)).To(Succeed())
				g.Expect(updated.Status.MirrorSyncAvailable).To(HaveValue(BeTrue()))
				// envtest runs no DaemonSet controller: desired == ready == 0, so the
				// DaemonSet is vacuously ready.
				g.Expect(updated.Status.MirrorSyncReady).To(HaveValue(BeTrue()))
			}, timeout, interval).Should(Succeed())

			By("checking the node agent StatefulSet volumes keep the base manifest settings")
			rnaSts := &appsv1.StatefulSet{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-node-agent-node-3",
				Namespace: "namespace-test-2",
			}, rnaSts)).To(Succeed())
			volumes := map[string]corev1.VolumeSource{}
			for _, volume := range rnaSts.Spec.Template.Spec.Volumes {
				volumes[volume.Name] = volume.VolumeSource
			}
			archives := volumes["metalk8s-registry-node-agent-archives"]
			Expect(archives.HostPath).NotTo(BeNil())
			Expect(archives.HostPath.Path).To(Equal("/srv/scality/metalk8s/archives"))
			// The type must come from the base manifest, not be forced by the operator.
			Expect(archives.HostPath.Type).To(HaveValue(Equal(corev1.HostPathDirectoryOrCreate)))
			solutions := volumes["metalk8s-registry-node-agent-solutions"]
			Expect(solutions.HostPath).NotTo(BeNil())
			Expect(solutions.HostPath.Path).To(Equal("/srv/scality/metalk8s/solutions"))
			Expect(solutions.HostPath.Type).To(HaveValue(Equal(corev1.HostPathDirectoryOrCreate)))

			By("checking the node agent manager uses the host paths for archives and solutions")
			manager := rnaSts.Spec.Template.Spec.Containers[0]
			Expect(manager.Env).To(ContainElements(
				corev1.EnvVar{Name: "SOLUTION_ARCHIVES_LOCATION", Value: "/srv/scality/metalk8s/archives"},
				corev1.EnvVar{Name: "SOLUTIONS_LOCATION", Value: "/srv/scality/metalk8s/solutions"},
			))
			managerMounts := map[string]corev1.VolumeMount{}
			for _, mount := range manager.VolumeMounts {
				managerMounts[mount.Name] = mount
			}
			Expect(managerMounts["metalk8s-registry-node-agent-archives"].MountPath).
				To(Equal("/srv/scality/metalk8s/archives"))
			Expect(managerMounts["metalk8s-registry-node-agent-solutions"].MountPath).
				To(Equal("/srv/scality/metalk8s/solutions"))
			// Only the mount path changes: the propagation comes from the base manifest.
			Expect(managerMounts["metalk8s-registry-node-agent-archives"].MountPropagation).
				To(HaveValue(Equal(corev1.MountPropagationBidirectional)))

			By("checking the setup init container uses the host paths")
			setup := rnaSts.Spec.Template.Spec.InitContainers[0]
			Expect(setup.Env).To(ContainElements(
				corev1.EnvVar{Name: "SOLUTION_ARCHIVES_LOCATION", Value: "/srv/scality/metalk8s/archives"},
				corev1.EnvVar{Name: "SOLUTIONS_LOCATION", Value: "/srv/scality/metalk8s/solutions"},
			))
			setupMounts := map[string]string{}
			for _, mount := range setup.VolumeMounts {
				setupMounts[mount.Name] = mount.MountPath
			}
			Expect(setupMounts).To(HaveKeyWithValue("metalk8s-registry-node-agent-archives", "/srv/scality/metalk8s/archives"))
			Expect(setupMounts).To(HaveKeyWithValue("metalk8s-registry-node-agent-solutions", "/srv/scality/metalk8s/solutions"))

			By("checking the node agent garbage collector is enabled by default")
			Expect(rnaSts.Spec.Template.Spec.Containers[0].Env).To(
				ContainElement(corev1.EnvVar{Name: "REGISTRY_DISABLE_GC", Value: "false"}),
			)

			setGarbageCollectorDisable := func(disable bool) {
				Eventually(func(g Gomega) {
					updated := &metalk8sv1alpha1.Registry{}
					g.Expect(k8sClient.Get(ctx, typeNamespacedName, updated)).To(Succeed())
					updated.Spec.Agent.GarbageCollector = &metalk8sv1alpha1.GarbageCollectorSpec{Disable: disable}
					g.Expect(k8sClient.Update(ctx, updated)).To(Succeed())
				}, timeout, interval).Should(Succeed())
			}
			expectDisableGCEnv := func(value string) {
				Eventually(func(g Gomega) {
					sts := &appsv1.StatefulSet{}
					g.Expect(k8sClient.Get(ctx, types.NamespacedName{
						Name:      "metalk8s-registry-node-agent-node-3",
						Namespace: "namespace-test-2",
					}, sts)).To(Succeed())
					g.Expect(sts.Spec.Template.Spec.Containers[0].Env).To(
						ContainElement(corev1.EnvVar{Name: "REGISTRY_DISABLE_GC", Value: value}),
					)
				}, timeout, interval).Should(Succeed())
			}

			By("disabling the node agent garbage collector")
			setGarbageCollectorDisable(true)
			expectDisableGCEnv("true")

			By("enabling the node agent garbage collector again")
			setGarbageCollectorDisable(false)
			expectDisableGCEnv("false")

			By("checking the containerd mirror sync DaemonSet")
			syncDS := &appsv1.DaemonSet{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-containerd-mirror-sync",
				Namespace: "namespace-test-2",
			}, syncDS)).To(Succeed())
			Expect(syncDS.OwnerReferences).NotTo(BeEmpty())
			container := syncDS.Spec.Template.Spec.Containers[0]
			Expect(container.Image).To(Equal(
				metalk8sv1alpha1.FileReflectorImageRegistry + "/" +
					metalk8sv1alpha1.FileReflectorImageName + ":" + metalk8sv1alpha1.FileReflectorImageTag,
			))
			Expect(container.Args).To(Equal([]string{
				"--source=/source",
				"--target=/target",
				"--file-mode=0644",
				"--owner=0:0",
			}))
			Expect(syncDS.Spec.Template.Spec.NodeSelector).To(
				Equal(map[string]string{"kubernetes.io/os": "linux"}),
			)
			Expect(container.SecurityContext.RunAsNonRoot).To(HaveValue(BeTrue()))
			Expect(container.SecurityContext.Capabilities.Drop).To(
				Equal([]corev1.Capability{"ALL"}),
			)
			Expect(container.SecurityContext.Capabilities.Add).To(ConsistOf(
				corev1.Capability("DAC_OVERRIDE"),
				corev1.Capability("FOWNER"),
				corev1.Capability("CHOWN"),
			))
			Expect(container.VolumeMounts[0].MountPath).To(Equal("/source"))
			Expect(container.VolumeMounts[0].ReadOnly).To(BeTrue())
			syncVolumes := syncDS.Spec.Template.Spec.Volumes
			Expect(syncVolumes[0].ConfigMap.Name).To(Equal("metalk8s-registry-containerd-mirror"))
			Expect(syncVolumes[0].ConfigMap.Items).To(BeEmpty())
			Expect(syncVolumes[1].HostPath.Path).To(Equal("/etc/containerd/certs.d/_default"))

			By("deleting the custom resource for the Kind Registry")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)
		})
	})

	Context("When reconciling a new resource with no matching nodes on registry", func() {
		It("should successfully reconcile the resource with a zero status", func() {
			resourceName := "test-new-resource-with-no-matching-nodes"
			typeNamespacedName := types.NamespacedName{
				Name: resourceName,
			}

			By("Creating Nodes with labels not matching the registry resource")
			node5Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-5",
					Labels: map[string]string{
						"registry": "wrong",
					},
				},
			}
			node6Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-6",
					Labels: map[string]string{
						"registry": "wrong",
					},
				},
			}
			// Use your k8sClient to create the node
			Expect(k8sClient.Create(ctx, node5Resource)).To(Succeed())
			Expect(k8sClient.Create(ctx, node6Resource)).To(Succeed())

			DeferCleanup(func() {
				_ = k8sClient.Delete(ctx, node5Resource)
				_ = k8sClient.Delete(ctx, node6Resource)
			})

			By("creating the custom resource for the Kind Registry")
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: resourceName,
				},
			}

			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-3"),
					NodeSelector: map[string]string{
						"registry": "test4",
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-server",
							Tag:        ptr.To("v1.0.0"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{},
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-agent",
							Tag:        ptr.To("v1.2.3"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
				}
				return nil
			})

			Expect(err).NotTo(HaveOccurred())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)

			By("checking the custom resource for the Kind Registry")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, typeNamespacedName, createdResource)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.SelectedNodes).To(BeEmpty())
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryUnavailable"),
					"Message":            Equal("The registry is not available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotAvailable"),
					"Message":            Equal("The registry agent is not available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(BeEmpty())

			By("deleting the custom resource for the Kind Registry")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)
		})
	})

	Context("When a node is removed from the registry (no longer matches selector)", func() {
		It("should reconcile and update status to reflect the remaining selected nodes", func() {
			resourceName := "test-resource-with-removing-a-node"
			typeNamespacedName := types.NamespacedName{
				Name: resourceName,
			}

			By("Creating Nodes with labels matching the registry resource to add selected nodes")
			node7Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-7",
					Labels: map[string]string{
						"registry": "test5",
					},
				},
			}
			node8Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-8",
					Labels: map[string]string{
						"registry": "test5",
					},
				},
			}
			// Use your k8sClient to create the node
			Expect(k8sClient.Create(ctx, node7Resource)).To(Succeed())
			Expect(k8sClient.Create(ctx, node8Resource)).To(Succeed())

			node7Resource.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.7"}}
			node8Resource.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.8"}}
			Expect(k8sClient.Status().Update(ctx, node7Resource)).To(Succeed())
			Expect(k8sClient.Status().Update(ctx, node8Resource)).To(Succeed())

			DeferCleanup(func() {
				_ = k8sClient.Delete(ctx, node7Resource)
				_ = k8sClient.Delete(ctx, node8Resource)
			})

			By("creating the custom resource for the Kind Registry")
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: resourceName,
				},
			}

			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-4"),
					NodeSelector: map[string]string{
						"registry": "test5",
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-server",
							Tag:        ptr.To("v2.0.0"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{},
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-agent",
							Tag:        ptr.To("v2.3.4"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
				}
				return nil
			})

			Expect(err).NotTo(HaveOccurred())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)

			By("checking the custom resource for the Kind Registry")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, typeNamespacedName, createdResource)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeTrue()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(Equal(2)))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.SelectedNodes).To(ConsistOf("node-7", "node-8"))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAvailable"),
					"Message":            Equal("The registry is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentAvailable"),
					"Message":            Equal("The registry agent is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-7"))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-8"))
			Expect(createdResource.Status.StatusPerNode["node-7"].Agent.Available).To(BeTrue())
			Expect(createdResource.Status.StatusPerNode["node-8"].Agent.Available).To(BeTrue())

			By("Removing a Node from the registry")
			node8Resource = &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-8",
					Labels: map[string]string{
						"registry": "test5-removed",
					},
				},
			}
			// Use your k8sClient to update the node
			Expect(k8sClient.Update(ctx, node8Resource)).To(Succeed())

			By("checking the custom resource for the Kind Registry")
			createdResource = &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, typeNamespacedName, createdResource)).To(Succeed())
				g.Expect(createdResource.Status.SelectedNodes).To(ConsistOf("node-7"))
			}, timeout, interval).Should(Succeed())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeTrue()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(Equal(1)))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAvailable"),
					"Message":            Equal("The registry is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentAvailable"),
					"Message":            Equal("The registry agent is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-7"))
			Expect(createdResource.Status.StatusPerNode).To(Not(HaveKey("node-8")))
			Expect(createdResource.Status.StatusPerNode["node-7"].Agent.Available).To(BeTrue())

			By("checking the containerd mirror ConfigMap dropped the removed node's host")
			mirrorCM := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-containerd-mirror",
				Namespace: "namespace-test-4",
			}, mirrorCM)).To(Succeed())
			hosts := mirrorCM.Data["hosts.toml"]
			Expect(hosts).To(ContainSubstring("[host.\"https://10.0.0.7:5000\"]"))
			// Match the full host entry: the ClusterIP randomly assigned by the API
			// server (e.g. 10.0.0.85) could contain "10.0.0.8" as a substring.
			Expect(hosts).NotTo(ContainSubstring("[host.\"https://10.0.0.8:5000\"]"))

			By("deleting the custom resource for the Kind Registry")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)
		})
	})

	Context("When all nodes are removed from the registry (no longer matches selector)", func() {
		It("should reconcile and update status to reflect the no selected nodes", func() {
			resourceName := "test-resource-with-removing-all-nodes"
			typeNamespacedName := types.NamespacedName{
				Name: resourceName,
			}

			By("Creating Nodes with labels matching the registry resource to add selected nodes")
			node9Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-9",
					Labels: map[string]string{
						"registry": "test6",
					},
				},
			}
			node10Resource := &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-10",
					Labels: map[string]string{
						"registry": "test6",
					},
				},
			}
			// Use your k8sClient to create the node
			Expect(k8sClient.Create(ctx, node9Resource)).To(Succeed())
			Expect(k8sClient.Create(ctx, node10Resource)).To(Succeed())

			DeferCleanup(func() {
				_ = k8sClient.Delete(ctx, node9Resource)
				_ = k8sClient.Delete(ctx, node10Resource)
			})

			By("creating the custom resource for the Kind Registry")
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: resourceName,
				},
			}

			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-5"),
					NodeSelector: map[string]string{
						"registry": "test6",
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-server",
							Tag:        ptr.To("v3.0.0"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{},
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:   "ghcr.io/scality",
							Name:       "metalk8s-registry-agent",
							Tag:        ptr.To("v3.4.5"),
							PullPolicy: ptr.To(corev1.PullIfNotPresent),
						},
					},
				}
				return nil
			})

			Expect(err).NotTo(HaveOccurred())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)

			By("checking the custom resource for the Kind Registry")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, typeNamespacedName, createdResource)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeTrue()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(Equal(2)))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(Equal(0)))
			Expect(createdResource.Status.SelectedNodes).To(ConsistOf("node-9", "node-10"))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAvailable"),
					"Message":            Equal("The registry is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionTrue),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentAvailable"),
					"Message":            Equal("The registry agent is available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-9"))
			Expect(createdResource.Status.StatusPerNode).To(HaveKey("node-10"))
			Expect(createdResource.Status.StatusPerNode["node-9"].Agent.Available).To(BeTrue())
			Expect(createdResource.Status.StatusPerNode["node-10"].Agent.Available).To(BeTrue())

			By("Removing all Nodes from the registry")
			node9Resource = &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-9",
					Labels: map[string]string{
						"registry": "test6-removed",
					},
				},
			}
			node10Resource = &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-10",
					Labels: map[string]string{
						"registry": "test6-removed",
					},
				},
			}
			// Use your k8sClient to update the nodes
			Expect(k8sClient.Update(ctx, node9Resource)).To(Succeed())
			Expect(k8sClient.Update(ctx, node10Resource)).To(Succeed())

			By("checking the custom resource for the Kind Registry")
			createdResource = &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, typeNamespacedName, createdResource)).To(Succeed())
				g.Expect(createdResource.Status.SelectedNodes).To(BeEmpty())
			}, timeout, interval).Should(Succeed())

			Expect(createdResource.Spec).To(Equal(resource.Spec))
			Expect(createdResource.Status.Available).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Ready).To(HaveValue(BeFalse()))
			Expect(createdResource.Status.Replicas).To(HaveValue(BeZero()))
			Expect(createdResource.Status.ReadyServerReplicas).To(HaveValue(BeZero()))
			Expect(createdResource.Status.ReadyAgentReplicas).To(HaveValue(BeZero()))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Available"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryUnavailable"),
					"Message":            Equal("The registry is not available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("Ready"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryNotReady"),
					"Message":            Equal("The registry is not ready."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentAvailable"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotAvailable"),
					"Message":            Equal("The registry agent is not available."),
				}),
			))
			Expect(createdResource.Status.Conditions).To(ContainElement(
				gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Type":               Equal("AgentReady"),
					"Status":             Equal(metav1.ConditionFalse),
					"ObservedGeneration": Equal(int64(1)),
					"Reason":             Equal("RegistryAgentNotReady"),
					"Message":            Equal("The registry agent is not ready."),
				}),
			))
			Expect(createdResource.Status.StatusPerNode).To(BeEmpty())

			By("deleting the custom resource for the Kind Registry")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)
		})
	})

	Context("When reconciling the containerd mirror ConfigMap with a server CA", func() {
		It("includes ca.crt and deletes the ConfigMap when mirrorPropagation is disabled", func() {
			resourceName := "test-mirror-ca"
			namespace := "namespace-mirror-ca"
			cmName := "metalk8s-registry-containerd-mirror"

			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name:   "ca-node-a",
				Labels: map[string]string{"registry": "mirror-ca"},
			}}
			Expect(k8sClient.Create(ctx, node)).To(Succeed())
			node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.2.1"}}
			Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, node) })

			Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}})).To(Succeed())
			caSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "rs-external-server-ca-node-a", Namespace: namespace},
				Data:       map[string][]byte{"ca.crt": []byte("dummy-server-ca")},
			}
			Expect(k8sClient.Create(ctx, caSecret)).To(Succeed())

			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To(namespace),
					NodeSelector:  map[string]string{"registry": "mirror-ca"},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry: "ghcr.io/scality",
							Name:     "metalk8s-registry-server",
							Tag:      ptr.To("v1.0.0"),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry: "ghcr.io/scality",
							Name:     "metalk8s-registry-agent",
							Tag:      ptr.To("v1.2.3"),
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("waiting for the node IPs in status")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, createdResource)).To(Succeed())
				g.Expect(createdResource.Status.NodeIPs).To(ConsistOf("10.0.2.1"))
			}, timeout, interval).Should(Succeed())

			By("checking ca.crt is present in the ConfigMap")
			cm := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: cmName, Namespace: namespace}, cm)).To(Succeed())
			Expect(cm.Data).To(HaveKeyWithValue("ca.crt", "dummy-server-ca"))

			By("disabling mirrorPropagation deletes the ConfigMap")
			updatedResource := &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, updatedResource)).To(Succeed())
				updatedResource.Spec.MirrorPropagation = &metalk8sv1alpha1.MirrorPropagationSpec{Enabled: false}
				g.Expect(k8sClient.Update(ctx, updatedResource)).To(Succeed())
			}, timeout, interval).Should(Succeed())
			// Sync on the conditions observing the new generation: the ConfigMap
			// deletion happens before the status is patched.
			Eventually(func(g Gomega) {
				current := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, current)).To(Succeed())
				g.Expect(current.Status.Conditions).To(ContainElement(
					gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
						"Type":               Equal("Available"),
						"ObservedGeneration": Equal(updatedResource.Generation),
					}),
				))
			}, timeout, interval).Should(Succeed())
			err = k8sClient.Get(ctx, types.NamespacedName{Name: cmName, Namespace: namespace}, &corev1.ConfigMap{})
			Expect(errors.IsNotFound(err)).To(BeTrue())

			By("checking the mirror sync status is reset and the global status not degraded when disabled")
			Eventually(func(g Gomega) {
				current := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, current)).To(Succeed())
				g.Expect(current.Status.MirrorSyncAvailable).To(HaveValue(BeFalse()))
				g.Expect(current.Status.MirrorSyncReady).To(HaveValue(BeFalse()))
				// A disabled mirror sync must not degrade the global status.
				g.Expect(current.Status.Available).To(HaveValue(BeTrue()))
			}, timeout, interval).Should(Succeed())

			By("checking the sync DaemonSet is deleted too")
			err = k8sClient.Get(
				ctx,
				types.NamespacedName{Name: "metalk8s-registry-containerd-mirror-sync", Namespace: namespace},
				&appsv1.DaemonSet{},
			)
			Expect(errors.IsNotFound(err)).To(BeTrue())
		})
	})

	Context("When reconciling the containerd mirror ConfigMap with no selected nodes", func() {
		It("keeps only the ClusterIP host", func() {
			resourceName := "test-mirror-no-nodes"
			namespace := "namespace-mirror-nonodes"
			cmName := "metalk8s-registry-containerd-mirror"

			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To(namespace),
					NodeSelector:  map[string]string{"registry": "mirror-none"},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry: "ghcr.io/scality",
							Name:     "metalk8s-registry-server",
							Tag:      ptr.To("v1.0.0"),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry: "ghcr.io/scality",
							Name:     "metalk8s-registry-agent",
							Tag:      ptr.To("v1.2.3"),
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("waiting for the ClusterIP in status")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, createdResource)).To(Succeed())
				g.Expect(createdResource.Status.ClusterIP).NotTo(BeEmpty())
			}, timeout, interval).Should(Succeed())
			Expect(createdResource.Status.NodeIPs).To(BeEmpty())

			By("checking the registry server Service matches the status ClusterIP")
			rsService := &corev1.Service{}
			Expect(k8sClient.Get(
				ctx,
				types.NamespacedName{Name: "metalk8s-registry-server", Namespace: namespace},
				rsService,
			)).To(Succeed())
			Expect(rsService.Spec.ClusterIP).To(Equal(createdResource.Status.ClusterIP))

			By("checking the ConfigMap only contains the ClusterIP host")
			expectedHosts := "[host.\"https://" + createdResource.Status.ClusterIP + ":5000\"]\n" +
				"  capabilities = [\"pull\", \"resolve\"]\n" +
				"  ca = \"ca.crt\"\n"
			cm := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: cmName, Namespace: namespace}, cm)).To(Succeed())
			Expect(cm.Data["hosts.toml"]).To(Equal(expectedHosts))
		})
	})

	Context("When reconciling the containerd mirror sync DaemonSet with custom fields", func() {
		It("propagates image, path, scheduling and ignore paths to the DaemonSet", func() {
			resourceName := "test-mirror-sync-custom"
			namespace := "namespace-mirror-sync-custom"

			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To(namespace),
					NodeSelector:  map[string]string{"registry": "mirror-sync-custom"},
					MirrorPropagation: &metalk8sv1alpha1.MirrorPropagationSpec{
						Enabled: true,
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry:    "registry.example.com",
							Name:        "custom-reflector",
							Tag:         ptr.To("v9.9.9"),
							PullSecrets: []corev1.LocalObjectReference{{Name: "regcred"}},
						},
						ContainerdConfigPath: "/var/lib/containerd/certs.d",
						NodeSelector:         map[string]string{"kubernetes.io/arch": "amd64"},
						Tolerations: []corev1.Toleration{{
							Key:      "node-role.kubernetes.io/bootstrap",
							Operator: corev1.TolerationOpExists,
							Effect:   corev1.TaintEffectNoSchedule,
						}},
						IgnorePaths: []string{"legacy.invalid", "other.invalid"},
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry: "ghcr.io/scality",
							Name:     "metalk8s-registry-server",
							Tag:      ptr.To("v1.0.0"),
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
						Image: &metalk8sv1alpha1.ImageSpec{
							Registry: "ghcr.io/scality",
							Name:     "metalk8s-registry-agent",
							Tag:      ptr.To("v1.2.3"),
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("waiting for the mirror sync available status")
			Eventually(func(g Gomega) {
				updated := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, updated)).To(Succeed())
				g.Expect(updated.Status.MirrorSyncAvailable).To(HaveValue(BeTrue()))
			}, timeout, interval).Should(Succeed())

			By("checking the sync DaemonSet carries the custom fields")
			ds := &appsv1.DaemonSet{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-containerd-mirror-sync",
				Namespace: namespace,
			}, ds)).To(Succeed())
			container := ds.Spec.Template.Spec.Containers[0]
			Expect(container.Image).To(Equal("registry.example.com/custom-reflector:v9.9.9"))
			Expect(container.Args).To(Equal([]string{
				"--source=/source",
				"--target=/target",
				"--ignore=legacy.invalid",
				"--ignore=other.invalid",
				"--file-mode=0644",
				"--owner=0:0",
			}))
			Expect(ds.Spec.Template.Spec.NodeSelector).To(
				Equal(map[string]string{"kubernetes.io/arch": "amd64"}),
			)
			Expect(ds.Spec.Template.Spec.Tolerations).To(HaveLen(1))
			Expect(ds.Spec.Template.Spec.Tolerations[0].Key).To(
				Equal("node-role.kubernetes.io/bootstrap"),
			)
			Expect(ds.Spec.Template.Spec.ImagePullSecrets).To(
				ConsistOf(corev1.LocalObjectReference{Name: "regcred"}),
			)
			Expect(ds.Spec.Template.Spec.Volumes[1].HostPath.Path).To(
				Equal("/var/lib/containerd/certs.d/_default"),
			)

			By("clearing mirrorPropagation drops the tolerations and pull secrets")
			updatedResource := &metalk8sv1alpha1.Registry{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, updatedResource)).To(Succeed())
				updatedResource.Spec.MirrorPropagation = nil
				g.Expect(k8sClient.Update(ctx, updatedResource)).To(Succeed())
			}, timeout, interval).Should(Succeed())
			// Sync on the conditions observing the new generation: the DaemonSet is
			// reconciled before the status is patched.
			Eventually(func(g Gomega) {
				current := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, current)).To(Succeed())
				g.Expect(current.Status.Conditions).To(ContainElement(
					gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
						"Type":               Equal("Available"),
						"ObservedGeneration": Equal(updatedResource.Generation),
					}),
				))
			}, timeout, interval).Should(Succeed())
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-containerd-mirror-sync",
				Namespace: namespace,
			}, ds)).To(Succeed())
			Expect(ds.Spec.Template.Spec.Tolerations).To(BeEmpty())
			Expect(ds.Spec.Template.Spec.ImagePullSecrets).To(BeEmpty())
		})
	})

	Context("When reconciling a registry with an FQDN node name", func() {
		It("creates per-node resources with valid shortened names", func() {
			resourceName := "test-fqdn-node"
			namespace := "namespace-fqdn-node"
			fqdnNodeName := "ip-172-30-200-101.eu-north-1.compute.internal"

			By("creating a node with an EKS-style FQDN name")
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name:   fqdnNodeName,
				Labels: map[string]string{"registry": "fqdn-node"},
			}}
			Expect(k8sClient.Create(ctx, node)).To(Succeed())
			node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.30.200.101"}}
			Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, node) })

			By("creating the Registry")
			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To(namespace),
					NodeSelector:  map[string]string{"registry": "fqdn-node"},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("checking the registry becomes available")
			Eventually(func(g Gomega) {
				updated := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, updated)).To(Succeed())
				g.Expect(updated.Status.Available).To(HaveValue(BeTrue()))
				g.Expect(updated.Status.SelectedNodes).To(ConsistOf(fqdnNodeName))
			}, timeout, interval).Should(Succeed())

			By("checking the per-node StatefulSets carry valid shortened names")
			stsList := &appsv1.StatefulSetList{}
			Expect(k8sClient.List(ctx, stsList,
				client.InNamespace(namespace),
				client.MatchingLabels(map[string]string{"node": fqdnNodeName}),
			)).To(Succeed())
			Expect(stsList.Items).To(HaveLen(2))
			for _, sts := range stsList.Items {
				Expect(len(sts.Name)).To(BeNumerically("<=", 52))
				Expect(sts.Name).NotTo(ContainSubstring("."))
			}

			By("checking the per-node StatefulSets start their pods in parallel")
			for _, sts := range stsList.Items {
				Expect(sts.Spec.PodManagementPolicy).To(Equal(appsv1.ParallelPodManagement))
			}

			By("checking the per-node Service carries a valid shortened name")
			serviceList := &corev1.ServiceList{}
			Expect(k8sClient.List(ctx, serviceList,
				client.InNamespace(namespace),
				client.MatchingLabels(map[string]string{"node": fqdnNodeName}),
			)).To(Succeed())
			Expect(serviceList.Items).To(HaveLen(1))
			Expect(len(serviceList.Items[0].Name)).To(BeNumerically("<=", 63))
			Expect(serviceList.Items[0].Name).NotTo(ContainSubstring("."))

			By("checking the per-node Certificates carry valid CNs")
			certList := &cmv1.CertificateList{}
			Expect(k8sClient.List(ctx, certList,
				client.InNamespace(namespace),
				client.MatchingLabels(map[string]string{"node": fqdnNodeName}),
			)).To(Succeed())
			Expect(certList.Items).NotTo(BeEmpty())
			for _, cert := range certList.Items {
				Expect(len(cert.Spec.CommonName)).To(BeNumerically("<=", 64))
				for _, dnsName := range cert.Spec.DNSNames {
					for _, label := range strings.Split(dnsName, ".") {
						Expect(len(label)).To(BeNumerically("<=", 63))
					}
				}
			}
		})
	})

	Context("When reconciling a registry with tolerations and a priority class", func() {
		It("propagates the tolerations and the priority class to the per-node StatefulSets", func() {
			resourceName := "test-tolerations"
			namespace := "namespace-tolerations"
			nodeName := "node-tolerations"
			tolerations := []corev1.Toleration{{
				Key:      "node-role.kubernetes.io/infra",
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			}}

			By("creating a node matching the registry selector")
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name:   nodeName,
				Labels: map[string]string{"registry": "tolerations"},
			}}
			Expect(k8sClient.Create(ctx, node)).To(Succeed())
			node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.30.200.102"}}
			Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, node) })

			By("creating the Registry with tolerations and a priority class")
			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:          ptr.To("info"),
					ArchivesPath:      ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath:     ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:         ptr.To(namespace),
					NodeSelector:      map[string]string{"registry": "tolerations"},
					Tolerations:       tolerations,
					PriorityClassName: ptr.To("registry-critical"),
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("checking both StatefulSets carry the tolerations and the priority class")
			Eventually(func(g Gomega) {
				stsList := &appsv1.StatefulSetList{}
				g.Expect(k8sClient.List(ctx, stsList,
					client.InNamespace(namespace),
					client.MatchingLabels(map[string]string{"node": nodeName}),
				)).To(Succeed())
				g.Expect(stsList.Items).To(HaveLen(2))
				for _, sts := range stsList.Items {
					g.Expect(sts.Spec.Template.Spec.Tolerations).To(Equal(tolerations))
					g.Expect(sts.Spec.Template.Spec.PriorityClassName).To(Equal("registry-critical"))
				}
			}, timeout, interval).Should(Succeed())

			By("clearing the tolerations and the priority class drops them from both StatefulSets")
			Eventually(func(g Gomega) {
				updated := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, updated)).To(Succeed())
				updated.Spec.Tolerations = nil
				updated.Spec.PriorityClassName = nil
				g.Expect(k8sClient.Update(ctx, updated)).To(Succeed())
			}, timeout, interval).Should(Succeed())
			Eventually(func(g Gomega) {
				stsList := &appsv1.StatefulSetList{}
				g.Expect(k8sClient.List(ctx, stsList,
					client.InNamespace(namespace),
					client.MatchingLabels(map[string]string{"node": nodeName}),
				)).To(Succeed())
				g.Expect(stsList.Items).To(HaveLen(2))
				for _, sts := range stsList.Items {
					g.Expect(sts.Spec.Template.Spec.Tolerations).To(BeEmpty())
					g.Expect(sts.Spec.Template.Spec.PriorityClassName).To(BeEmpty())
				}
			}, timeout, interval).Should(Succeed())
		})
	})

	Context("When reconciling a registry using an mTLS CA secret", func() {
		It("copies the mTLS CA to the node agent and follows its rotation without a pod restart", func() {
			resourceName := "test-mtls-ca-copy"
			namespace := "test-mtls-ca-copy"

			By("creating a node matching the registry selector")
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name:   "mtls-ca-copy-node",
				Labels: map[string]string{"registry": "mtls-ca-copy"},
			}}
			Expect(k8sClient.Create(ctx, node)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, node) })

			By("creating the Registry")
			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To(namespace),
					NodeSelector:  map[string]string{"registry": "mtls-ca-copy"},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("waiting for the registry to become available")
			Eventually(func(g Gomega) {
				updated := &metalk8sv1alpha1.Registry{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, updated)).To(Succeed())
				g.Expect(updated.Status.SelectedNodes).To(ConsistOf("mtls-ca-copy-node"))
			}, timeout, interval).Should(Succeed())

			stsName := types.NamespacedName{Name: "metalk8s-registry-node-agent-mtls-ca-copy-node", Namespace: namespace}
			externalClientCAName := types.NamespacedName{Name: "rna-external-client", Namespace: namespace}

			By("checking the node agent StatefulSet pod template has no mTLS CA hash annotation")
			rnaSts := &appsv1.StatefulSet{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, stsName, rnaSts)).To(Succeed())
				g.Expect(rnaSts.Spec.Template.Annotations).NotTo(HaveKey(legacyMTLSCAHashAnnotation))
			}, timeout, interval).Should(Succeed())

			By("checking a drifted node agent StatefulSet is restored from the base manifest")
			expectedArgs := rnaSts.Spec.Template.Spec.Containers[0].Args
			Expect(expectedArgs).NotTo(BeEmpty())
			rnaSts.Spec.Template.Spec.Containers[0].Args = expectedArgs[:len(expectedArgs)-1]
			Expect(k8sClient.Update(ctx, rnaSts)).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, stsName, rnaSts)).To(Succeed())
				g.Expect(rnaSts.Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
			}, timeout, interval).Should(Succeed())

			By("checking the external client CA secret holds a copy of the mTLS CA")
			externalClientCASecret := &corev1.Secret{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, externalClientCAName, externalClientCASecret)).To(Succeed())
				g.Expect(externalClientCASecret.Data).To(HaveKeyWithValue("ca.crt", []byte("dummy-ca-cert")))
				g.Expect(externalClientCASecret.Annotations).NotTo(HaveKey(legacyMTLSCAHashAnnotation))
			}, timeout, interval).Should(Succeed())

			By("rotating the mTLS CA secret")
			generation := rnaSts.Generation
			caSecret := &corev1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "registry-agent-mtls-ca",
				Namespace: secretNamespace,
			}, caSecret)).To(Succeed())
			caSecret.Data["ca.crt"] = []byte("rotated-ca-cert")
			Expect(k8sClient.Update(ctx, caSecret)).To(Succeed())

			By("checking the external client CA secret follows the rotation")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, externalClientCAName, externalClientCASecret)).To(Succeed())
				g.Expect(externalClientCASecret.Data).To(HaveKeyWithValue("ca.crt", []byte("rotated-ca-cert")))
			}, timeout, interval).Should(Succeed())

			// The node agent reloads the CA file, so its pods must not be restarted.
			By("checking the node agent StatefulSet is not changed by the rotation")
			Consistently(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, stsName, rnaSts)).To(Succeed())
				g.Expect(rnaSts.Generation).To(Equal(generation))
				g.Expect(rnaSts.Spec.Template.Annotations).NotTo(HaveKey(legacyMTLSCAHashAnnotation))
			}, 3*time.Second, interval).Should(Succeed())
		})
	})

	Context("When a registry changes its mTLS CASecretRef", func() {
		It("copies the new CA secret, follows its rotations and ignores the previous one", func() {
			resourceName := "test-mtls-ca-change"
			namespace := "test-mtls-ca-change"

			By("creating a second CA secret the registry will switch to")
			newCASecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "registry-agent-mtls-ca-new", Namespace: secretNamespace},
				Data:       map[string][]byte{"ca.crt": []byte("new-ca-cert")},
			}
			Expect(k8sClient.Create(ctx, newCASecret)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, newCASecret) })

			By("creating a node matching the registry selector")
			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name:   "mtls-ca-change-node",
				Labels: map[string]string{"registry": "mtls-ca-change"},
			}}
			Expect(k8sClient.Create(ctx, node)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, node) })

			By("creating the Registry referencing the original CA secret")
			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			mutate := func(caSecretName string) func() error {
				return func() error {
					resource.Spec = metalk8sv1alpha1.RegistrySpec{
						LogLevel:      ptr.To("info"),
						ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
						SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
						Namespace:     ptr.To(namespace),
						NodeSelector:  map[string]string{"registry": "mtls-ca-change"},
						Server: metalk8sv1alpha1.RegistryServerSpec{
							CertificateIssuerRef: cmmetav1.IssuerReference{
								Name: "registry-server-issuer",
								Kind: "ClusterIssuer",
							},
						},
						Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
							Authentication: metalk8sv1alpha1.AuthenticationSpec{
								MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
									CASecretRef: corev1.SecretReference{
										Name:      caSecretName,
										Namespace: secretNamespace,
									},
								},
							},
						},
					}
					return nil
				}
			}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, mutate("registry-agent-mtls-ca"))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			externalClientCAName := types.NamespacedName{Name: "rna-external-client", Namespace: namespace}
			externalClientCASecret := &corev1.Secret{}
			expectExternalClientCA := func(caCert string) func(g Gomega) {
				return func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, externalClientCAName, externalClientCASecret)).To(Succeed())
					g.Expect(externalClientCASecret.Data).To(HaveKeyWithValue("ca.crt", []byte(caCert)))
				}
			}

			By("waiting for the external client CA secret to hold the original CA")
			Eventually(expectExternalClientCA("dummy-ca-cert"), timeout, interval).Should(Succeed())

			By("switching the registry's CASecretRef to the new CA secret")
			_, err = controllerutil.CreateOrUpdate(ctx, k8sClient, resource, mutate("registry-agent-mtls-ca-new"))
			Expect(err).NotTo(HaveOccurred())
			Eventually(expectExternalClientCA("new-ca-cert"), timeout, interval).Should(Succeed())

			By("rotating the new CA secret and checking the registry follows it")
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "registry-agent-mtls-ca-new",
				Namespace: secretNamespace,
			}, newCASecret)).To(Succeed())
			newCASecret.Data["ca.crt"] = []byte("new-ca-cert-rotated")
			Expect(k8sClient.Update(ctx, newCASecret)).To(Succeed())
			Eventually(expectExternalClientCA("new-ca-cert-rotated"), timeout, interval).Should(Succeed())

			By("rotating the original CA secret and checking the registry stays on the new one")
			originalCASecret := &corev1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "registry-agent-mtls-ca",
				Namespace: secretNamespace,
			}, originalCASecret)).To(Succeed())
			originalCASecret.Data["ca.crt"] = []byte("dummy-ca-cert-rotated")
			Expect(k8sClient.Update(ctx, originalCASecret)).To(Succeed())
			Consistently(expectExternalClientCA("new-ca-cert-rotated"), 3*time.Second, interval).Should(Succeed())

			By("checking the node agent StatefulSet pod template has no mTLS CA hash annotation")
			rnaSts := &appsv1.StatefulSet{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-node-agent-mtls-ca-change-node",
				Namespace: namespace,
			}, rnaSts)).To(Succeed())
			Expect(rnaSts.Spec.Template.Annotations).NotTo(HaveKey(legacyMTLSCAHashAnnotation))
		})
	})

	Context("When reconciling a registry with CRD ServiceMonitor", func() {
		It("adds a labelled ServiceMonitor targeting the registry and deletes it once monitoring is disabled", func() {
			resourceName := "test-service-monitor"
			typeNamespacedName := types.NamespacedName{
				Name: resourceName,
			}

			By("creating the custom resource for the Kind Registry")
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: resourceName,
				},
			}

			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-6"),
					NodeSelector:  map[string]string{"registry": "service-monitor"},
					Monitoring: &metalk8sv1alpha1.MonitoringSpec{
						Enabled:          true,
						PrometheusLabels: map[string]string{"release": "kube-prometheus-stack"},
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
					},
				}
				return nil
			})

			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			// Wait for all reconciliations loop to be done
			time.Sleep(1 * time.Second)

			By("checking the custom resource for the Kind Registry")
			createdResource := &metalk8sv1alpha1.Registry{}
			Eventually(func() bool {
				err := k8sClient.Get(ctx, typeNamespacedName, createdResource)
				return err == nil
			}, timeout, interval).Should(BeTrue())

			By("checking the registry node agent ServiceMonitor is owned by the Registry")
			serviceMonitorName := types.NamespacedName{
				Name:      "metalk8s-registry-node-agent-controller-manager-metrics-monitor",
				Namespace: "namespace-test-6",
			}
			serviceMonitor := &monitoringv1.ServiceMonitor{}
			Eventually(func() error {
				return k8sClient.Get(ctx, serviceMonitorName, serviceMonitor)
			}, timeout, interval).Should(Succeed())
			Expect(metav1.IsControlledBy(serviceMonitor, createdResource)).To(BeTrue())
			Expect(serviceMonitor.Labels).To(HaveKeyWithValue("release", "kube-prometheus-stack"))

			By("checking the ServiceMonitor is recreated once deleted")
			deletedUID := serviceMonitor.UID
			Expect(k8sClient.Delete(ctx, serviceMonitor)).To(Succeed())
			Eventually(func() (types.UID, error) {
				err := k8sClient.Get(ctx, serviceMonitorName, serviceMonitor)
				return serviceMonitor.UID, err
			}, timeout, interval).ShouldNot(Equal(deletedUID))

			By("disabling monitoring and checking the ServiceMonitor is deleted")
			Expect(k8sClient.Get(ctx, typeNamespacedName, createdResource)).To(Succeed())
			createdResource.Spec.Monitoring.Enabled = false
			Expect(k8sClient.Update(ctx, createdResource)).To(Succeed())
			Eventually(func() bool {
				err := k8sClient.Get(ctx, serviceMonitorName, &monitoringv1.ServiceMonitor{})
				return errors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue())
		})

		It("does not add a ServiceMonitor when the monitoring section is omitted", func() {
			resource := &metalk8sv1alpha1.Registry{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-service-monitor-disabled",
				},
				Spec: metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To("namespace-test-7"),
					NodeSelector:  map[string]string{"registry": "service-monitor-disabled"},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			By("checking the registry node agent ServiceAccount is reconciled")
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      "metalk8s-registry-node-agent-controller-manager",
					Namespace: "namespace-test-7",
				}, &corev1.ServiceAccount{})
			}, timeout, interval).Should(Succeed())

			By("checking no ServiceMonitor is created")
			Consistently(func() bool {
				err := k8sClient.Get(ctx, types.NamespacedName{
					Name:      "metalk8s-registry-node-agent-controller-manager-metrics-monitor",
					Namespace: "namespace-test-7",
				}, &monitoringv1.ServiceMonitor{})
				return errors.IsNotFound(err)
			}, 2*time.Second, interval).Should(BeTrue())
		})

		It("adds the registry server ServiceMonitor once its CA is issued, deletes it when monitoring is off", func() {
			resourceName := "test-rs-service-monitor"
			namespace := "namespace-rs-service-monitor"
			serviceMonitorName := types.NamespacedName{
				Name:      "metalk8s-registry-server-metrics-monitor",
				Namespace: namespace,
			}

			node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
				Name:   "rs-monitor-node",
				Labels: map[string]string{"registry": "rs-service-monitor"},
			}}
			Expect(k8sClient.Create(ctx, node)).To(Succeed())
			node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.3.1"}}
			Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, node) })

			resource := &metalk8sv1alpha1.Registry{ObjectMeta: metav1.ObjectMeta{Name: resourceName}}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, resource, func() error {
				resource.Spec = metalk8sv1alpha1.RegistrySpec{
					LogLevel:      ptr.To("info"),
					ArchivesPath:  ptr.To("/srv/scality/metalk8s/archives"),
					SolutionsPath: ptr.To("/srv/scality/metalk8s/solutions"),
					Namespace:     ptr.To(namespace),
					NodeSelector:  map[string]string{"registry": "rs-service-monitor"},
					Monitoring: &metalk8sv1alpha1.MonitoringSpec{
						Enabled:          true,
						PrometheusLabels: map[string]string{"release": "kube-prometheus-stack"},
					},
					Server: metalk8sv1alpha1.RegistryServerSpec{
						CertificateIssuerRef: cmmetav1.IssuerReference{
							Name: "registry-server-issuer",
							Kind: "ClusterIssuer",
						},
					},
					Agent: metalk8sv1alpha1.RegistryNodeAgentSpec{
						Authentication: metalk8sv1alpha1.AuthenticationSpec{
							MTLS: metalk8sv1alpha1.MTLSAuthenticationSpec{
								CASecretRef: corev1.SecretReference{
									Name:      "registry-agent-mtls-ca",
									Namespace: secretNamespace,
								},
							},
						},
					},
				}
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { deleteResource(ctx, k8sClient, resource) })

			rsStatefulSetName := types.NamespacedName{Name: "metalk8s-registry-server-rs-monitor-node", Namespace: namespace}
			rsServiceName := types.NamespacedName{Name: "metalk8s-registry-server", Namespace: namespace}

			By("checking the registry server metrics listener binds to the node IP while monitoring is enabled")
			Eventually(func(g Gomega) {
				sts := &appsv1.StatefulSet{}
				g.Expect(k8sClient.Get(ctx, rsStatefulSetName, sts)).To(Succeed())
				g.Expect(sts.Spec.Template.Spec.Containers[0].Env).To(ContainElements(
					corev1.EnvVar{Name: "METRICS_ADDR", Value: "10.0.3.1:5003"},
					corev1.EnvVar{Name: "METRICS_TLS_CERT_FILE_PATH", Value: "/certs/server/external/tls.crt"},
					corev1.EnvVar{Name: "METRICS_TLS_KEY_FILE_PATH", Value: "/certs/server/external/tls.key"},
					corev1.EnvVar{Name: "REGISTRY_NAME", Value: "rs-monitor-node"},
				))
				g.Expect(sts.Spec.Template.Spec.Containers[0].Ports).To(ContainElement(SatisfyAll(
					HaveField("Name", "metrics"),
					HaveField("ContainerPort", int32(5003)),
				)))
				g.Expect(sts.Spec.Template.Spec.ServiceAccountName).To(Equal("metalk8s-registry-server"))
				g.Expect(sts.Spec.Template.Spec.AutomountServiceAccountToken).To(HaveValue(BeTrue()))
				svc := &corev1.Service{}
				g.Expect(k8sClient.Get(ctx, rsServiceName, svc)).To(Succeed())
				g.Expect(svc.Spec.Ports).To(ContainElement(SatisfyAll(
					HaveField("Name", "metrics"),
					HaveField("Port", int32(5003)),
				)))
			}, timeout, interval).Should(Succeed())

			By("checking the registry server can authenticate and authorize metrics scrapes")
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      "metalk8s-registry-server",
				Namespace: namespace,
			}, &corev1.ServiceAccount{})).To(Succeed())
			rsMetricsAuthBinding := &rbacv1.ClusterRoleBinding{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: "metalk8s-registry-server-metrics-auth-rolebinding",
			}, rsMetricsAuthBinding)).To(Succeed())
			Expect(rsMetricsAuthBinding.RoleRef.Name).To(Equal("metalk8s-registry-server-metrics-auth-role"))
			Expect(rsMetricsAuthBinding.Subjects).To(ConsistOf(rbacv1.Subject{
				Kind:      "ServiceAccount",
				Name:      "metalk8s-registry-server",
				Namespace: namespace,
			}))
			rsMetricsAuthRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: "metalk8s-registry-server-metrics-auth-role",
			}, rsMetricsAuthRole)).To(Succeed())
			Expect(rsMetricsAuthRole.Rules).To(ContainElements(
				HaveField("Resources", ConsistOf("tokenreviews")),
				HaveField("Resources", ConsistOf("subjectaccessreviews")),
			))

			By("checking no registry server ServiceMonitor is created while the server CA is not issued")
			Consistently(func() bool {
				err := k8sClient.Get(ctx, serviceMonitorName, &monitoringv1.ServiceMonitor{})
				return errors.IsNotFound(err)
			}, 2*time.Second, interval).Should(BeTrue())

			By("issuing the registry server certificate of the node (no cert-manager in envtest)")
			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "rs-external-server-rs-monitor-node", Namespace: namespace},
				Data:       map[string][]byte{"ca.crt": []byte("dummy-server-ca")},
			})).To(Succeed())
			// The Secret is not owned by the Registry: trigger a reconciliation
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, resource)).To(Succeed())
			resource.Spec.LogLevel = ptr.To("debug")
			Expect(k8sClient.Update(ctx, resource)).To(Succeed())

			By("checking the registry server ServiceMonitor is labelled, owned and trusts the server CA")
			serviceMonitor := &monitoringv1.ServiceMonitor{}
			Eventually(func() error {
				return k8sClient.Get(ctx, serviceMonitorName, serviceMonitor)
			}, timeout, interval).Should(Succeed())
			Expect(metav1.IsControlledBy(serviceMonitor, resource)).To(BeTrue())
			Expect(serviceMonitor.Labels).To(HaveKeyWithValue("release", "kube-prometheus-stack"))
			Expect(serviceMonitor.Spec.Selector.MatchLabels).To(
				HaveKeyWithValue("app.kubernetes.io/name", "metalk8s-registry-server"),
			)
			Expect(serviceMonitor.Spec.Endpoints).To(HaveLen(1))
			Expect(serviceMonitor.Spec.Endpoints[0].Port).To(Equal("metrics"))
			Expect(serviceMonitor.Spec.Endpoints[0].TLSConfig).NotTo(BeNil())
			Expect(serviceMonitor.Spec.Endpoints[0].TLSConfig.CA.Secret).NotTo(BeNil())
			Expect(serviceMonitor.Spec.Endpoints[0].TLSConfig.CA.Secret.Name).To(Equal("rs-external-server-rs-monitor-node"))
			Expect(serviceMonitor.Spec.Endpoints[0].TLSConfig.ServerName).To(
				HaveValue(Equal("metalk8s-registry-server." + namespace + ".svc")),
			)

			By("disabling monitoring and checking the registry server ServiceMonitor is deleted")
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: resourceName}, resource)).To(Succeed())
			resource.Spec.Monitoring.Enabled = false
			Expect(k8sClient.Update(ctx, resource)).To(Succeed())
			Eventually(func() bool {
				err := k8sClient.Get(ctx, serviceMonitorName, &monitoringv1.ServiceMonitor{})
				return errors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue())

			By("checking the registry server metrics listener, ports, token and permissions are removed")
			Eventually(func(g Gomega) {
				sts := &appsv1.StatefulSet{}
				g.Expect(k8sClient.Get(ctx, rsStatefulSetName, sts)).To(Succeed())
				g.Expect(sts.Spec.Template.Spec.Containers[0].Env).NotTo(ContainElement(
					HaveField("Name", HavePrefix("METRICS_")),
				))
				g.Expect(sts.Spec.Template.Spec.Containers[0].Env).NotTo(ContainElement(HaveField("Name", "REGISTRY_NAME")))
				g.Expect(sts.Spec.Template.Spec.Containers[0].Ports).NotTo(ContainElement(HaveField("Name", "metrics")))
				g.Expect(sts.Spec.Template.Spec.ServiceAccountName).To(Equal("default"))
				g.Expect(sts.Spec.Template.Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
				svc := &corev1.Service{}
				g.Expect(k8sClient.Get(ctx, rsServiceName, svc)).To(Succeed())
				g.Expect(svc.Spec.Ports).NotTo(ContainElement(HaveField("Name", "metrics")))
				g.Expect(errors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
					Name:      "metalk8s-registry-server",
					Namespace: namespace,
				}, &corev1.ServiceAccount{}))).To(BeTrue())
				g.Expect(errors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
					Name: "metalk8s-registry-server-metrics-auth-rolebinding",
				}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
				g.Expect(errors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
					Name: "metalk8s-registry-server-metrics-auth-role",
				}, &rbacv1.ClusterRole{}))).To(BeTrue())
			}, timeout, interval).Should(Succeed())
		})
	})
})
