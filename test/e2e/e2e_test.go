//go:build e2e
// +build e2e

/*
Copyright 2026.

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

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/trussiumhq/trussium-operator/test/utils"
)

const namespace = "trussium-operator-system"

const serviceAccountName = "trussium-operator-controller-manager"

const metricsServiceName = "trussium-operator-controller-manager-metrics-service"

const metricsRoleBindingName = "trussium-operator-metrics-binding"

const (
	runtimeResourceName = "smoke-runtime"

	runtimeImageRepository = "ghcr.io/trussiumhq/trussium"

	initialRuntimeImageTag  = "1.17.0"
	upgradedRuntimeImageTag = "1.22.0"

	runtimeImage = runtimeImageRepository + ":" + initialRuntimeImageTag

	upgradedRuntimeImage = runtimeImageRepository + ":" + upgradedRuntimeImageTag

	runtimeConfigChecksumAnnotation = "runtime.trussium.io/config-checksum"

	runtimeProviderBaseURLEnvironment = "TRUSSIUM_PROVIDER__BASE_URL"

	initialRuntimeModel = "llama3.2"

	initialRuntimeProviderBaseURL = "http://ollama.default.svc.cluster.local:11434"
	updatedRuntimeProviderBaseURL = "http://ollama-updated.default.svc.cluster.local:11434"

	runtimeUpgradeStartedEvent = "RuntimeUpgradeStarted"

	runtimeUpgradeCompletedEvent = "RuntimeUpgradeCompleted"

	upgradeCompleteReason = "UpgradeComplete"
)

var _ = Describe("Manager", Ordered, func() {
	var controllerPodName string

	BeforeAll(func() {
		By("creating manager namespace")

		cmd := exec.Command(
			"kubectl",
			"create",
			"ns",
			namespace,
		)

		_, err := utils.Run(cmd)
		Expect(err).NotTo(
			HaveOccurred(),
			"Failed to create namespace",
		)

		By(
			"labeling the namespace to enforce the restricted security policy",
		)

		cmd = exec.Command(
			"kubectl",
			"label",
			"--overwrite",
			"ns",
			namespace,
			"pod-security.kubernetes.io/enforce=restricted",
		)

		_, err = utils.Run(cmd)
		Expect(err).NotTo(
			HaveOccurred(),
			"Failed to label namespace with restricted policy",
		)

		By("installing CRDs")

		cmd = exec.Command(
			"make",
			"install",
		)

		_, err = utils.Run(cmd)
		Expect(err).NotTo(
			HaveOccurred(),
			"Failed to install CRDs",
		)

		By("deploying the controller-manager")

		cmd = exec.Command(
			"make",
			"deploy",
			fmt.Sprintf(
				"IMG=%s",
				managerImage,
			),
		)

		_, err = utils.Run(cmd)
		Expect(err).NotTo(
			HaveOccurred(),
			"Failed to deploy the controller-manager",
		)
	})

	AfterAll(func() {
		By(
			"cleaning up the curl pod for metrics",
		)

		cmd := exec.Command(
			"kubectl",
			"delete",
			"pod",
			"curl-metrics",
			"-n",
			namespace,
		)

		_, _ = utils.Run(cmd)

		By(
			"cleaning up the metrics ClusterRoleBinding",
		)

		cmd = exec.Command(
			"kubectl",
			"delete",
			"clusterrolebinding",
			metricsRoleBindingName,
			"--ignore-not-found",
		)

		_, _ = utils.Run(cmd)

		By(
			"undeploying the controller-manager",
		)

		cmd = exec.Command(
			"make",
			"undeploy",
		)

		_, _ = utils.Run(cmd)

		By("uninstalling CRDs")

		cmd = exec.Command(
			"make",
			"uninstall",
		)

		_, _ = utils.Run(cmd)

		By("removing manager namespace")

		cmd = exec.Command(
			"kubectl",
			"delete",
			"ns",
			namespace,
		)

		_, _ = utils.Run(cmd)
	})

	AfterEach(func() {
		specReport := CurrentSpecReport()

		if specReport.Failed() {
			By(
				"Fetching controller manager pod logs",
			)

			cmd := exec.Command(
				"kubectl",
				"logs",
				controllerPodName,
				"-n",
				namespace,
			)

			controllerLogs, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Controller logs:\n%s\n",
					controllerLogs,
				)
			} else {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Failed to get Controller logs: %s\n",
					err,
				)
			}

			By(
				"Fetching Kubernetes events",
			)

			cmd = exec.Command(
				"kubectl",
				"get",
				"events",
				"-n",
				namespace,
				"--sort-by=.lastTimestamp",
			)

			eventsOutput, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Kubernetes events:\n%s\n",
					eventsOutput,
				)
			} else {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Failed to get Kubernetes events: %s\n",
					err,
				)
			}

			By(
				"Fetching curl-metrics logs",
			)

			cmd = exec.Command(
				"kubectl",
				"logs",
				"curl-metrics",
				"-n",
				namespace,
			)

			metricsOutput, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Metrics logs:\n%s\n",
					metricsOutput,
				)
			} else {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Failed to get curl-metrics logs: %s\n",
					err,
				)
			}

			By(
				"Fetching controller manager pod description",
			)

			cmd = exec.Command(
				"kubectl",
				"describe",
				"pod",
				controllerPodName,
				"-n",
				namespace,
			)

			podDescription, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Pod description:\n%s\n",
					podDescription,
				)
			} else {
				_, _ = fmt.Fprintf(
					GinkgoWriter,
					"Failed to describe controller pod: %s\n",
					err,
				)
			}
		}
	})

	SetDefaultEventuallyTimeout(
		2 * time.Minute,
	)

	SetDefaultEventuallyPollingInterval(
		time.Second,
	)

	Context("Manager", func() {
		It(
			"should run successfully",
			func() {
				By(
					"validating that the controller-manager pod is running as expected",
				)

				verifyControllerUp := func(
					g Gomega,
				) {
					cmd := exec.Command(
						"kubectl",
						"get",
						"pods",
						"-l",
						"control-plane=controller-manager",
						"-o",
						"go-template={{ range .items }}"+
							"{{ if not .metadata.deletionTimestamp }}"+
							"{{ .metadata.name }}"+
							"{{ \"\\n\" }}"+
							"{{ end }}"+
							"{{ end }}",
						"-n",
						namespace,
					)

					podOutput, err :=
						utils.Run(cmd)

					g.Expect(err).NotTo(
						HaveOccurred(),
					)

					podNames :=
						utils.GetNonEmptyLines(
							podOutput,
						)

					g.Expect(podNames).To(
						HaveLen(1),
					)

					controllerPodName =
						podNames[0]

					g.Expect(
						controllerPodName,
					).To(
						ContainSubstring(
							"controller-manager",
						),
					)

					cmd = exec.Command(
						"kubectl",
						"get",
						"pods",
						controllerPodName,
						"-o",
						"jsonpath={.status.phase}",
						"-n",
						namespace,
					)

					output, err :=
						utils.Run(cmd)

					g.Expect(err).NotTo(
						HaveOccurred(),
					)

					g.Expect(output).To(
						Equal("Running"),
					)
				}

				Eventually(
					verifyControllerUp,
				).Should(
					Succeed(),
				)
			},
		)

		It(
			"should ensure the metrics endpoint is serving metrics",
			func() {
				By(
					"creating a ClusterRoleBinding for the service account to allow access to metrics",
				)

				cmd := exec.Command(
					"kubectl",
					"create",
					"clusterrolebinding",
					metricsRoleBindingName,
					"--clusterrole=trussium-operator-metrics-reader",
					"--serviceaccount=trussium-operator-system:trussium-operator-controller-manager",
				)

				_, err := utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
					"Failed to create ClusterRoleBinding",
				)

				By(
					"validating that the metrics service is available",
				)

				cmd = exec.Command(
					"kubectl",
					"get",
					"service",
					metricsServiceName,
					"-n",
					namespace,
				)

				_, err = utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				By(
					"getting the service account token",
				)

				token, err :=
					serviceAccountToken()

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Expect(token).NotTo(
					BeEmpty(),
				)

				By(
					"ensuring the controller pod is ready",
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pod",
							controllerPodName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.conditions[?(@.type=='Ready')].status}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("True"),
						)
					},
					3*time.Minute,
					time.Second,
				).Should(
					Succeed(),
				)

				By(
					"verifying that the controller manager is serving the metrics server",
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"logs",
							controllerPodName,
							"-n",
							namespace,
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							ContainSubstring(
								"Serving metrics server",
							),
						)
					},
					3*time.Minute,
					time.Second,
				).Should(
					Succeed(),
				)

				// +kubebuilder:scaffold:e2e-metrics-webhooks-readiness

				By(
					"creating the curl-metrics pod to access the metrics endpoint",
				)

				cmd = exec.Command(
					"kubectl",
					"run",
					"curl-metrics",
					"--restart=Never",
					"--namespace",
					namespace,
					"--image=curlimages/curl:latest",
					"--overrides",
					fmt.Sprintf(
						`{
							"spec": {
								"containers": [{
									"name": "curl",
									"image": "curlimages/curl:latest",
									"command": ["/bin/sh", "-c"],
									"args": [
										"for i in $(seq 1 30); do curl -v -k -H 'Authorization: Bearer %s' https://%s.%s.svc.cluster.local:8443/metrics && exit 0 || sleep 2; done; exit 1"
									],
									"securityContext": {
										"readOnlyRootFilesystem": true,
										"allowPrivilegeEscalation": false,
										"capabilities": {
											"drop": ["ALL"]
										},
										"runAsNonRoot": true,
										"runAsUser": 1000,
										"seccompProfile": {
											"type": "RuntimeDefault"
										}
									}
								}],
								"serviceAccountName": "%s"
							}
						}`,
						token,
						metricsServiceName,
						namespace,
						serviceAccountName,
					),
				)

				_, err = utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"curl-metrics",
							"-o",
							"jsonpath={.status.phase}",
							"-n",
							namespace,
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("Succeeded"),
						)
					},
					5*time.Minute,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						metricsOutput, err :=
							getMetricsOutput()

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(
							metricsOutput,
						).To(
							ContainSubstring(
								"< HTTP/1.1 200 OK",
							),
						)
					},
					2*time.Minute,
				).Should(
					Succeed(),
				)
			},
		)

		It(
			"should reconcile a TrussiumRuntime into managed Kubernetes resources",
			func() {
				runtimeManifest :=
					fmt.Sprintf(`
apiVersion: runtime.trussium.io/v1alpha1
kind: TrussiumRuntime
metadata:
  name: %s
  namespace: %s
spec:
  image:
    repository: %s
    tag: %s
    pullPolicy: IfNotPresent
  replicas: 0
  provider:
    type: ollama
    model: %s
    baseURL: %s
  service:
    type: ClusterIP
    port: 9000
`,
						runtimeResourceName,
						namespace,
						runtimeImageRepository,
						initialRuntimeImageTag,
						initialRuntimeModel,
						initialRuntimeProviderBaseURL,
					)

				cmd := exec.Command(
					"kubectl",
					"apply",
					"-f",
					"-",
				)

				cmd.Stdin =
					strings.NewReader(
						runtimeManifest,
					)

				_, err := utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				managedResources := []string{
					"configmap",
					"serviceaccount",
					"service",
					"deployment",
					"poddisruptionbudget",
				}

				for _, resourceType := range managedResources {
					resourceType := resourceType

					Eventually(
						func(g Gomega) {
							cmd := exec.Command(
								"kubectl",
								"get",
								resourceType,
								runtimeResourceName,
								"-n",
								namespace,
							)

							_, err :=
								utils.Run(cmd)

							g.Expect(err).NotTo(
								HaveOccurred(),
							)
						},
					).Should(
						Succeed(),
					)
				}

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"deployment",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.spec.replicas}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("0"),
						)
					},
				).Should(
					Succeed(),
				)

				for _, resourceType := range managedResources {
					resourceType := resourceType

					Eventually(
						func(g Gomega) {
							cmd := exec.Command(
								"kubectl",
								"get",
								resourceType,
								runtimeResourceName,
								"-n",
								namespace,
								"-o",
								"jsonpath={.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}",
							)

							output, err :=
								utils.Run(cmd)

							g.Expect(err).NotTo(
								HaveOccurred(),
							)

							g.Expect(output).To(
								Equal(
									"TrussiumRuntime/" +
										runtimeResourceName,
								),
							)
						},
					).Should(
						Succeed(),
					)
				}
			},
		)

		It(
			"should run a real Trussium runtime pod and satisfy its health probes",
			func() {
				cmd := exec.Command(
					"kubectl",
					"patch",
					"trussiumruntime",
					runtimeResourceName,
					"-n",
					namespace,
					"--type=merge",
					"-p",
					`{"spec":{"replicas":1}}`,
				)

				_, err := utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"deployment",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.availableReplicas}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("1"),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				var runtimePodName string

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"-n",
							namespace,
							"-l",
							fmt.Sprintf(
								"app.kubernetes.io/instance=%s",
								runtimeResourceName,
							),
							"-o",
							"jsonpath={.items[0].metadata.name}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).NotTo(
							BeEmpty(),
						)

						runtimePodName =
							output
					},
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pod",
							runtimePodName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.conditions[?(@.type=='Ready')].status}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("True"),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				cmd = exec.Command(
					"kubectl",
					"get",
					"deployment",
					runtimeResourceName,
					"-n",
					namespace,
					"-o",
					"jsonpath={.spec.template.spec.containers[?(@.name=='trussium')].image}",
				)

				output, err :=
					utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Expect(output).To(
					Equal(runtimeImage),
				)

				probePaths := map[string]string{
					"startupProbe":   "/health/live",
					"livenessProbe":  "/health/live",
					"readinessProbe": "/health/ready",
				}

				for probe, expectedPath := range probePaths {
					cmd = exec.Command(
						"kubectl",
						"get",
						"deployment",
						runtimeResourceName,
						"-n",
						namespace,
						"-o",
						fmt.Sprintf(
							"jsonpath={.spec.template.spec.containers[?(@.name=='trussium')].%s.httpGet.path}",
							probe,
						),
					)

					output, err =
						utils.Run(cmd)

					Expect(err).NotTo(
						HaveOccurred(),
					)

					Expect(output).To(
						Equal(expectedPath),
					)

					cmd = exec.Command(
						"kubectl",
						"get",
						"deployment",
						runtimeResourceName,
						"-n",
						namespace,
						"-o",
						fmt.Sprintf(
							"jsonpath={.spec.template.spec.containers[?(@.name=='trussium')].%s.httpGet.port}",
							probe,
						),
					)

					output, err =
						utils.Run(cmd)

					Expect(err).NotTo(
						HaveOccurred(),
					)

					Expect(output).To(
						Equal("http"),
					)
				}
			},
		)

		It(
			"should roll the runtime pod when provider configuration changes",
			func() {
				var previousPodName string

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"-n",
							namespace,
							"-l",
							fmt.Sprintf(
								"app.kubernetes.io/instance=%s",
								runtimeResourceName,
							),
							"-o",
							"go-template={{ range .items }}"+
								"{{ if not .metadata.deletionTimestamp }}"+
								"{{ .metadata.name }}"+
								"{{ \"\\n\" }}"+
								"{{ end }}"+
								"{{ end }}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						podNames :=
							utils.GetNonEmptyLines(
								output,
							)

						g.Expect(podNames).To(
							HaveLen(1),
						)

						previousPodName =
							podNames[0]
					},
				).Should(
					Succeed(),
				)

				cmd := exec.Command(
					"kubectl",
					"get",
					"deployment",
					runtimeResourceName,
					"-n",
					namespace,
					"-o",
					fmt.Sprintf(
						"jsonpath={.spec.template.metadata.annotations.%s}",
						strings.ReplaceAll(
							runtimeConfigChecksumAnnotation,
							".",
							"\\.",
						),
					),
				)

				previousChecksum, err :=
					utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Expect(
					previousChecksum,
				).NotTo(
					BeEmpty(),
				)

				patch := fmt.Sprintf(
					`{"spec":{"provider":{"baseURL":"%s"}}}`,
					updatedRuntimeProviderBaseURL,
				)

				cmd = exec.Command(
					"kubectl",
					"patch",
					"trussiumruntime",
					runtimeResourceName,
					"-n",
					namespace,
					"--type=merge",
					"-p",
					patch,
				)

				_, err = utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"configmap",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							fmt.Sprintf(
								"jsonpath={.data.%s}",
								strings.ReplaceAll(
									runtimeProviderBaseURLEnvironment,
									".",
									"\\.",
								),
							),
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal(
								updatedRuntimeProviderBaseURL,
							),
						)
					},
				).Should(
					Succeed(),
				)

				var updatedChecksum string

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"deployment",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							fmt.Sprintf(
								"jsonpath={.spec.template.metadata.annotations.%s}",
								strings.ReplaceAll(
									runtimeConfigChecksumAnnotation,
									".",
									"\\.",
								),
							),
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).NotTo(
							BeEmpty(),
						)

						g.Expect(output).NotTo(
							Equal(
								previousChecksum,
							),
						)

						updatedChecksum =
							output
					},
				).Should(
					Succeed(),
				)

				Expect(
					updatedChecksum,
				).NotTo(
					Equal(previousChecksum),
				)

				cmd = exec.Command(
					"kubectl",
					"get",
					"deployment",
					runtimeResourceName,
					"-n",
					namespace,
					"-o",
					"jsonpath={.spec.template.spec.containers[?(@.name=='trussium')].image}",
				)

				output, err :=
					utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Expect(output).To(
					Equal(runtimeImage),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"deployment",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.metadata.generation}/{.status.observedGeneration}/{.status.updatedReplicas}/{.status.readyReplicas}/{.status.availableReplicas}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						parts :=
							strings.Split(
								output,
								"/",
							)

						g.Expect(parts).To(
							HaveLen(5),
						)

						g.Expect(parts[1]).To(
							Equal(parts[0]),
						)

						g.Expect(parts[2]).To(
							Equal("1"),
						)

						g.Expect(parts[3]).To(
							Equal("1"),
						)

						g.Expect(parts[4]).To(
							Equal("1"),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				var replacementPodName string

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"-n",
							namespace,
							"-l",
							fmt.Sprintf(
								"app.kubernetes.io/instance=%s",
								runtimeResourceName,
							),
							"-o",
							"go-template={{ range .items }}"+
								"{{ if not .metadata.deletionTimestamp }}"+
								"{{ .metadata.name }}"+
								"{{ \"\\n\" }}"+
								"{{ end }}"+
								"{{ end }}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						podNames :=
							utils.GetNonEmptyLines(
								output,
							)

						replacementPodName = ""

						for _, podName := range podNames {
							if podName !=
								previousPodName {
								replacementPodName =
									podName

								break
							}
						}

						g.Expect(
							replacementPodName,
						).NotTo(
							BeEmpty(),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pod",
							replacementPodName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.conditions[?(@.type=='Ready')].status}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("True"),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pod",
							previousPodName,
							"-n",
							namespace,
							"--ignore-not-found",
							"-o",
							"name",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(
							strings.TrimSpace(
								output,
							),
						).To(
							BeEmpty(),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"-n",
							namespace,
							"-l",
							fmt.Sprintf(
								"app.kubernetes.io/instance=%s",
								runtimeResourceName,
							),
							"-o",
							"go-template={{ range .items }}"+
								"{{ if not .metadata.deletionTimestamp }}"+
								"{{ .metadata.name }}"+
								"{{ \"\\n\" }}"+
								"{{ end }}"+
								"{{ end }}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						podNames :=
							utils.GetNonEmptyLines(
								output,
							)

						g.Expect(podNames).To(
							ConsistOf(
								replacementPodName,
							),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)
			},
		)

		It(
			"should complete a real Trussium runtime image upgrade",
			func() {
				var previousPodName string

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"-n",
							namespace,
							"-l",
							fmt.Sprintf(
								"app.kubernetes.io/instance=%s",
								runtimeResourceName,
							),
							"-o",
							"go-template={{ range .items }}"+
								"{{ if not .metadata.deletionTimestamp }}"+
								"{{ .metadata.name }}"+
								"{{ \"\\n\" }}"+
								"{{ end }}"+
								"{{ end }}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						podNames :=
							utils.GetNonEmptyLines(
								output,
							)

						g.Expect(podNames).To(
							HaveLen(1),
						)

						previousPodName =
							podNames[0]
					},
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"trussiumruntime",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.lastSuccessfulImage}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal(runtimeImage),
						)
					},
				).Should(
					Succeed(),
				)

				patch := fmt.Sprintf(
					`{"spec":{"image":{"tag":"%s"}}}`,
					upgradedRuntimeImageTag,
				)

				cmd := exec.Command(
					"kubectl",
					"patch",
					"trussiumruntime",
					runtimeResourceName,
					"-n",
					namespace,
					"--type=merge",
					"-p",
					patch,
				)

				_, err := utils.Run(cmd)

				Expect(err).NotTo(
					HaveOccurred(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"deployment",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.spec.template.spec.containers[?(@.name=='trussium')].image}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal(
								upgradedRuntimeImage,
							),
						)
					},
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"events",
							"-n",
							namespace,
							"--field-selector",
							fmt.Sprintf(
								"involvedObject.name=%s,reason=%s",
								runtimeResourceName,
								runtimeUpgradeStartedEvent,
							),
							"-o",
							"jsonpath={.items[*].reason}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(
							strings.Fields(
								output,
							),
						).To(
							ContainElement(
								runtimeUpgradeStartedEvent,
							),
						)
					},
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"deployment",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.availableReplicas}/{.status.updatedReplicas}/{.status.replicas}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("1/1/1"),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				var upgradedPodName string

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pods",
							"-n",
							namespace,
							"-l",
							fmt.Sprintf(
								"app.kubernetes.io/instance=%s",
								runtimeResourceName,
							),
							"-o",
							"go-template={{ range .items }}"+
								"{{ if not .metadata.deletionTimestamp }}"+
								"{{ .metadata.name }}"+
								"{{ \"\\n\" }}"+
								"{{ end }}"+
								"{{ end }}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						podNames :=
							utils.GetNonEmptyLines(
								output,
							)

						for _, podName := range podNames {
							if podName !=
								previousPodName {
								upgradedPodName =
									podName

								break
							}
						}

						g.Expect(
							upgradedPodName,
						).NotTo(
							BeEmpty(),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"pod",
							upgradedPodName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.conditions[?(@.type=='Ready')].status}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal("True"),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"trussiumruntime",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.conditions[?(@.type=='Upgrading')].status}/{.status.conditions[?(@.type=='Upgrading')].reason}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(output).To(
							Equal(
								"False/" +
									upgradeCompleteReason,
							),
						)
					},
					5*time.Minute,
					2*time.Second,
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"trussiumruntime",
							runtimeResourceName,
							"-n",
							namespace,
							"-o",
							"jsonpath={.status.desiredImage}/{.status.currentImage}/{.status.lastSuccessfulImage}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						expected :=
							upgradedRuntimeImage +
								"/" +
								upgradedRuntimeImage +
								"/" +
								upgradedRuntimeImage

						g.Expect(output).To(
							Equal(expected),
						)
					},
				).Should(
					Succeed(),
				)

				Eventually(
					func(g Gomega) {
						cmd := exec.Command(
							"kubectl",
							"get",
							"events",
							"-n",
							namespace,
							"--field-selector",
							fmt.Sprintf(
								"involvedObject.name=%s,reason=%s",
								runtimeResourceName,
								runtimeUpgradeCompletedEvent,
							),
							"-o",
							"jsonpath={.items[*].reason}",
						)

						output, err :=
							utils.Run(cmd)

						g.Expect(err).NotTo(
							HaveOccurred(),
						)

						g.Expect(
							strings.Fields(
								output,
							),
						).To(
							ContainElement(
								runtimeUpgradeCompletedEvent,
							),
						)
					},
				).Should(
					Succeed(),
				)
			},
		)

		It("should report simulated accelerator scheduling failure and route to a ready CPU fallback", func() {
			const servingRuntimeName = "accelerator-fallback-smoke"
			defer func() {
				cmd := exec.Command("kubectl", "delete", "trussiumruntime", servingRuntimeName, "-n", namespace, "--ignore-not-found", "--wait=false")
				_, _ = utils.Run(cmd)
			}()

			manifest := fmt.Sprintf(`apiVersion: runtime.trussium.io/v1alpha1
kind: TrussiumRuntime
metadata:
  name: %s
  namespace: %s
spec:
  replicas: 0
  image:
    repository: %s
    tag: %s
  provider:
    type: openai
    model: test-model
  modelServing:
    mode: auto
    fallbackEnabled: true
    profiles:
      - name: simulated-gpu
        kind: gpu
        container:
          name: server
          image: nginxinc/nginx-unprivileged:1.27-alpine
          ports:
            - name: http
              containerPort: 8080
          resources:
            requests:
              vendor.example/gpu: "1"
            limits:
              vendor.example/gpu: "1"
          securityContext:
            runAsNonRoot: true
            allowPrivilegeEscalation: false
            capabilities:
              drop: [ALL]
            seccompProfile:
              type: RuntimeDefault
          readinessProbe:
            httpGet:
              path: /
              port: http
            periodSeconds: 5
      - name: cpu
        kind: cpu
        container:
          name: server
          image: nginxinc/nginx-unprivileged:1.27-alpine
          ports:
            - name: http
              containerPort: 8080
          securityContext:
            runAsNonRoot: true
            allowPrivilegeEscalation: false
            capabilities:
              drop: [ALL]
            seccompProfile:
              type: RuntimeDefault
          readinessProbe:
            httpGet:
              path: /
              port: http
            periodSeconds: 5
`, servingRuntimeName, namespace, runtimeImageRepository, initialRuntimeImageTag)
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(manifest)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create simulated accelerator serving profile")

			By("waiting for the operator to select the ready CPU fallback")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "trussiumruntime", servingRuntimeName, "-n", namespace, "-o", "jsonpath={.status.modelServing.activeProfile}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("cpu"))
			}, 3*time.Minute, 2*time.Second).Should(Succeed())

			cmd = exec.Command("kubectl", "get", "service", servingRuntimeName+"-model-serving", "-n", namespace, "-o", `go-template={{ index .spec.selector "runtime.trussium.io/serving-profile" }}`)
			output, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(output).To(Equal("cpu"), "the stable service must route to the CPU fallback")

			cmd = exec.Command("kubectl", "get", "trussiumruntime", servingRuntimeName, "-n", namespace, "-o", "jsonpath={.status.modelServing.fallbackReason}")
			output, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(output).To(ContainSubstring("Unschedulable"), "fallback status should preserve the scheduler reason")

			By("verifying the CPU serving Deployment reaches readiness")
			cmd = exec.Command("kubectl", "wait", "--for=condition=Available", "deployment/"+servingRuntimeName+"-serve-cpu", "-n", namespace, "--timeout=3m")
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			By("confirming the GPU profile remains a simulated unscheduled request")
			cmd = exec.Command("kubectl", "get", "pods", "-n", namespace, "-l", "runtime.trussium.io/serving-profile=simulated-gpu", "-o", "jsonpath={.items[0].status.conditions[?(@.type=='PodScheduled')].reason}")
			output, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			Expect(output).To(Equal("Unschedulable"))
		})

		It("should reconcile TrussiumSandbox with git-clone init container, Service, NetworkPolicy, and clean up on deletion", func() {
			const (
				sandboxNamespace = "trussium-sandbox-e2e"
				sandboxName      = "e2e-sandbox"
				secretName       = "sandbox-git-token"
				secretKey        = "token"
				projectID        = "proj-e2e"
				repoURL          = "https://github.com/trussiumhq/trussium-operator.git"
				branch           = "main"
			)

			By("creating an isolated namespace for the TrussiumSandbox E2E test")
			cmd := exec.Command("kubectl", "create", "ns", sandboxNamespace)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create sandbox E2E namespace")
			DeferCleanup(func() {
				cleanupCmd := exec.Command("kubectl", "delete", "ns", sandboxNamespace, "--ignore-not-found", "--wait=false")
				_, _ = utils.Run(cleanupCmd)
			})

			By("creating the Git token Secret referenced by gitTokenSecretRef")
			secretManifest := fmt.Sprintf(`apiVersion: v1
kind: Secret
metadata:
  name: %s
  namespace: %s
type: Opaque
stringData:
  %s: dummy-e2e-token
`, secretName, sandboxNamespace, secretKey)
			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(secretManifest)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create git token Secret")

			By("creating the TrussiumSandbox CR")
			sandboxManifest := fmt.Sprintf(`apiVersion: runtime.trussium.io/v1alpha1
kind: TrussiumSandbox
metadata:
  name: %s
  namespace: %s
spec:
  projectId: %s
  repoUrl: %s
  branch: %s
  gitTokenSecretRef:
    name: %s
    key: %s
  enforceNetworkPolicy: true
`, sandboxName, sandboxNamespace, projectID, repoURL, branch, secretName, secretKey)
			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(sandboxManifest)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create TrussiumSandbox CR")

			By("waiting for TrussiumSandbox status to become Ready with endpointUrl")
			expectedEndpoint := fmt.Sprintf("http://%s.%s.svc.cluster.local:8080/v1/mcp", sandboxName, sandboxNamespace)
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "trussiumsandbox", sandboxName, "-n", sandboxNamespace, "-o", "jsonpath={.status.phase},{.status.endpointUrl}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("Ready," + expectedEndpoint))
			}, 2*time.Minute, 2*time.Second).Should(Succeed())

			By("verifying the sandbox Pod has git-clone init container, /workspace mount, and GIT_TOKEN SecretKeyRef")
			var podSpec struct {
				Spec struct {
					Volumes []struct {
						Name     string         `json:"name"`
						EmptyDir map[string]any `json:"emptyDir"`
					} `json:"volumes"`
					InitContainers []struct {
						Name         string `json:"name"`
						VolumeMounts []struct {
							Name      string `json:"name"`
							MountPath string `json:"mountPath"`
						} `json:"volumeMounts"`
						Env []struct {
							Name      string `json:"name"`
							Value     string `json:"value"`
							ValueFrom *struct {
								SecretKeyRef *struct {
									Name string `json:"name"`
									Key  string `json:"key"`
								} `json:"secretKeyRef"`
							} `json:"valueFrom"`
						} `json:"env"`
					} `json:"initContainers"`
					Containers []struct {
						Name         string `json:"name"`
						VolumeMounts []struct {
							Name      string `json:"name"`
							MountPath string `json:"mountPath"`
						} `json:"volumeMounts"`
					} `json:"containers"`
				} `json:"spec"`
			}
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "pod", sandboxName, "-n", sandboxNamespace, "--request-timeout=20s", "-o", "json")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(json.Unmarshal([]byte(output), &podSpec)).To(Succeed())
			}, 1*time.Minute, 2*time.Second).Should(Succeed())

			Expect(podSpec.Spec.Volumes).To(ContainElement(SatisfyAll(
				HaveField("Name", "workspace"),
				HaveField("EmptyDir", Not(BeNil())),
			)))

			Expect(podSpec.Spec.InitContainers).To(HaveLen(1))
			initContainer := podSpec.Spec.InitContainers[0]
			Expect(initContainer.Name).To(Equal("git-clone"))
			Expect(initContainer.VolumeMounts).To(ContainElement(SatisfyAll(
				HaveField("Name", "workspace"),
				HaveField("MountPath", "/workspace"),
			)))

			envMap := make(map[string]string)
			var gitTokenSecretName, gitTokenSecretKey string
			for _, envVar := range initContainer.Env {
				if envVar.Name == "GIT_TOKEN" && envVar.ValueFrom != nil && envVar.ValueFrom.SecretKeyRef != nil {
					gitTokenSecretName = envVar.ValueFrom.SecretKeyRef.Name
					gitTokenSecretKey = envVar.ValueFrom.SecretKeyRef.Key
					continue
				}
				envMap[envVar.Name] = envVar.Value
			}
			Expect(envMap).To(HaveKeyWithValue("REPO_URL", repoURL))
			Expect(envMap).To(HaveKeyWithValue("GIT_BRANCH", branch))
			Expect(gitTokenSecretName).To(Equal(secretName))
			Expect(gitTokenSecretKey).To(Equal(secretKey))

			Expect(podSpec.Spec.Containers).To(HaveLen(1))
			Expect(podSpec.Spec.Containers[0].Name).To(Equal("sandbox"))
			Expect(podSpec.Spec.Containers[0].VolumeMounts).To(ContainElement(SatisfyAll(
				HaveField("Name", "workspace"),
				HaveField("MountPath", "/workspace"),
			)))

			By("verifying the sandbox Service exists with port 8080 and matching selector")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "service", sandboxName, "-n", sandboxNamespace, "-o", "jsonpath={.spec.ports[0].port},{.spec.ports[0].targetPort},{.spec.selector.app\\.kubernetes\\.io/instance}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("8080,8080," + sandboxName))
			}, 1*time.Minute, 2*time.Second).Should(Succeed())

			By("verifying the sandbox NetworkPolicy exists with ingress on port 8080")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "networkpolicy", sandboxName, "-n", sandboxNamespace, "-o", "jsonpath={.spec.podSelector.matchLabels.app\\.kubernetes\\.io/instance},{.spec.policyTypes[0]},{.spec.ingress[0].ports[0].port}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal(sandboxName + ",Ingress,8080"))
			}, 1*time.Minute, 2*time.Second).Should(Succeed())

			By("deleting the TrussiumSandbox CR and verifying owned resources are cleaned up")
			cmd = exec.Command("kubectl", "delete", "trussiumsandbox", sandboxName, "-n", sandboxNamespace)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to delete TrussiumSandbox CR")

			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "pod,service,networkpolicy", sandboxName, "-n", sandboxNamespace, "--ignore-not-found", "-o", "name")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(strings.TrimSpace(output)).To(BeEmpty())
			}, 2*time.Minute, 2*time.Second).Should(Succeed())
		})

		It("should reconcile TrussiumRuntime with harness and mcpSandbox enabled and clean up on disable", func() {
			const (
				harnessNamespace   = "trussium-harness-e2e"
				harnessRuntimeName = "harness-smoke"
				harnessResource    = harnessRuntimeName + "-harness"
			)

			By("creating an isolated namespace for the Harness E2E test")
			cmd := exec.Command("kubectl", "create", "ns", harnessNamespace)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create harness E2E namespace")
			DeferCleanup(func() {
				cleanupCmd := exec.Command("kubectl", "delete", "ns", harnessNamespace, "--ignore-not-found", "--wait=false")
				_, _ = utils.Run(cleanupCmd)
			})

			By("creating the trussium-mcp-sandbox Secret for MCP_SANDBOX_TOKEN")
			cmd = exec.Command("kubectl", "create", "secret", "generic", "trussium-mcp-sandbox",
				"-n", harnessNamespace,
				"--from-literal=token=e2e-sandbox-token")
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create trussium-mcp-sandbox Secret")

			By("creating the trussium-fleet-approval Secret for FLEET_APPROVAL_SECRET")
			const fleetApprovalSecretValue = "e2e-fleet-approval-secret-0123456789abcdef"
			cmd = exec.Command("kubectl", "create", "secret", "generic", "trussium-fleet-approval",
				"-n", harnessNamespace,
				"--from-literal=secret="+fleetApprovalSecretValue)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create trussium-fleet-approval Secret")

			harnessImageRepo := os.Getenv("HARNESS_E2E_IMAGE_REPO")
			harnessImageTag := os.Getenv("HARNESS_E2E_IMAGE_TAG")
			if harnessImageTag == "" {
				harnessImageTag = "e2e"
			}
			mcpSandboxImageRepo := os.Getenv("MCP_SANDBOX_E2E_IMAGE_REPO")
			mcpSandboxImageTag := os.Getenv("MCP_SANDBOX_E2E_IMAGE_TAG")
			if mcpSandboxImageTag == "" {
				mcpSandboxImageTag = "e2e"
			}

			mcpSandboxSection := "  mcpSandbox:\n    enabled: true\n"
			if mcpSandboxImageRepo != "" {
				mcpSandboxSection = fmt.Sprintf(`  mcpSandbox:
    enabled: true
    image:
      repository: %s
      tag: %s
      pullPolicy: IfNotPresent
`, mcpSandboxImageRepo, mcpSandboxImageTag)
			}

			harnessSection := `  harness:
    enabled: true
    codingModel: qwen2.5-coder:32b
    persistence:
      enabled: true
    fleet:
      enabled: true
      approvalSecretRef:
        name: trussium-fleet-approval
        key: secret
`
			if harnessImageRepo != "" {
				harnessSection = fmt.Sprintf(`  harness:
    enabled: true
    image:
      repository: %s
      tag: %s
      pullPolicy: IfNotPresent
    codingModel: qwen2.5-coder:32b
    persistence:
      enabled: true
    fleet:
      enabled: true
      approvalSecretRef:
        name: trussium-fleet-approval
        key: secret
`, harnessImageRepo, harnessImageTag)
			}

			By("creating the TrussiumRuntime CR with harness and mcpSandbox enabled")
			manifest := fmt.Sprintf(`apiVersion: runtime.trussium.io/v1alpha1
kind: TrussiumRuntime
metadata:
  name: %s
  namespace: %s
spec:
  replicas: 0
  image:
    repository: %s
    tag: %s
  provider:
    type: openai
    model: test-model
%s%s`, harnessRuntimeName, harnessNamespace, runtimeImageRepository, initialRuntimeImageTag, mcpSandboxSection, harnessSection)
			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(manifest)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create TrussiumRuntime with harness enabled")

			By("verifying <name>-harness Deployment, Service, and NetworkPolicy are reconciled")
			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "deployment", harnessResource, "-n", harnessNamespace, "-o", "json")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())

				var dep struct {
					Spec struct {
						Template struct {
							Spec struct {
								Containers []struct {
									Env []struct {
										Name      string `json:"name"`
										Value     string `json:"value"`
										ValueFrom *struct {
											SecretKeyRef *struct {
												Name string `json:"name"`
												Key  string `json:"key"`
											} `json:"secretKeyRef"`
										} `json:"valueFrom"`
									} `json:"env"`
								} `json:"containers"`
							} `json:"spec"`
						} `json:"template"`
					} `json:"spec"`
				}
				g.Expect(json.Unmarshal([]byte(output), &dep)).To(Succeed())
				g.Expect(dep.Spec.Template.Spec.Containers).To(HaveLen(1))

				envMap := make(map[string]string)
				var sandboxSecretName, sandboxSecretKey string
				for _, envVar := range dep.Spec.Template.Spec.Containers[0].Env {
					if envVar.Name == "MCP_SANDBOX_TOKEN" && envVar.ValueFrom != nil && envVar.ValueFrom.SecretKeyRef != nil {
						sandboxSecretName = envVar.ValueFrom.SecretKeyRef.Name
						sandboxSecretKey = envVar.ValueFrom.SecretKeyRef.Key
						continue
					}
					envMap[envVar.Name] = envVar.Value
				}
				g.Expect(envMap).To(HaveKeyWithValue("TRUSSIUM_URL", fmt.Sprintf("http://%s.%s.svc.cluster.local:9000", harnessRuntimeName, harnessNamespace)))
				g.Expect(envMap).To(HaveKeyWithValue("TRUSSIUM_HARNESS_DB", "/var/lib/trussium-harness/harness.db"))
				g.Expect(envMap).To(HaveKeyWithValue("TRUSSIUM_CODING_MODEL", "qwen2.5-coder:32b"))
				g.Expect(envMap).To(HaveKeyWithValue("MCP_SANDBOX_URL", fmt.Sprintf("http://%s-mcp-sandbox.%s.svc.cluster.local:8080/v1/mcp", harnessRuntimeName, harnessNamespace)))
				g.Expect(sandboxSecretName).To(Equal("trussium-mcp-sandbox"))
				g.Expect(sandboxSecretKey).To(Equal("token"))
			}, 2*time.Minute, 2*time.Second).Should(Succeed())

			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "service", harnessResource, "-n", harnessNamespace, "-o", "jsonpath={.spec.ports[0].port}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("8787"))
			}, 1*time.Minute, 2*time.Second).Should(Succeed())

			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "networkpolicy", harnessResource, "-n", harnessNamespace, "-o", "jsonpath={.spec.ingress[0].ports[0].port}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("8787"))
			}, 1*time.Minute, 2*time.Second).Should(Succeed())

			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "trussiumruntime", harnessRuntimeName, "-n", harnessNamespace, "-o", "jsonpath={.status.harnessUrl}")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal(fmt.Sprintf("http://%s.%s.svc.cluster.local:8787", harnessResource, harnessNamespace)))
			}, 1*time.Minute, 2*time.Second).Should(Succeed())

			if harnessImageRepo != "" {
				By("waiting for <name>-harness Pod to become Ready and status.harnessReady to be true")
				Eventually(func(g Gomega) {
					cmd := exec.Command("kubectl", "get", "pods",
						"-l", fmt.Sprintf("app.kubernetes.io/name=trussium-agent-harness,app.kubernetes.io/instance=%s", harnessRuntimeName),
						"-n", harnessNamespace,
						"-o", "jsonpath={.items[0].status.conditions[?(@.type=='Ready')].status}")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).To(Equal("True"))

					cmd = exec.Command("kubectl", "get", "trussiumruntime", harnessRuntimeName, "-n", harnessNamespace, "-o", "jsonpath={.status.harnessReady}")
					output, err = utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).To(Equal("true"))
				}, 3*time.Minute, 2*time.Second).Should(Succeed())
			}

			if mcpSandboxImageRepo != "" {
				By("waiting for <name>-mcp-sandbox Pod to become Ready")
				Eventually(func(g Gomega) {
					cmd := exec.Command("kubectl", "get", "pods",
						"-l", fmt.Sprintf("app.kubernetes.io/name=trussium-mcp-sandbox,app.kubernetes.io/instance=%s", harnessRuntimeName),
						"-n", harnessNamespace,
						"-o", "jsonpath={.items[0].status.conditions[?(@.type=='Ready')].status}")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).To(Equal("True"))
				}, 3*time.Minute, 2*time.Second).Should(Succeed())
			}

			if harnessImageRepo != "" && mcpSandboxImageRepo != "" {
				nodeID := harnessRuntimeName + "-mcp-sandbox"
				harnessLabel := fmt.Sprintf("app.kubernetes.io/name=trussium-agent-harness,app.kubernetes.io/instance=%s", harnessRuntimeName)

				getHarnessPod := func(g Gomega) string {
					cmd := exec.Command("kubectl", "get", "pods", "-l", harnessLabel, "-n", harnessNamespace, "-o", "jsonpath={.items[0].metadata.name}")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(strings.TrimSpace(output)).NotTo(BeEmpty())
					return strings.TrimSpace(output)
				}

				By("verifying GET /api/nodes returns the auto-registered MCP sandbox node without leaking secrets")
				var seededMCPURL string
				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--",
						"python", "-c", "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8787/api/nodes').read().decode())")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).To(ContainSubstring(nodeID))
					g.Expect(output).NotTo(ContainSubstring("e2e-sandbox-token"))
					g.Expect(output).NotTo(ContainSubstring(fleetApprovalSecretValue))
					var resp struct {
						Nodes []struct {
							NodeID string `json:"node_id"`
							MCPURL string `json:"mcp_url"`
						} `json:"nodes"`
					}
					g.Expect(json.Unmarshal([]byte(strings.TrimSpace(output)), &resp)).To(Succeed())
					var found bool
					for _, n := range resp.Nodes {
						if n.NodeID == nodeID {
							g.Expect(n.MCPURL).To(HaveSuffix("/v1/mcp"), "node %s mcp_url: %q", nodeID, n.MCPURL)
							seededMCPURL = n.MCPURL
							found = true
						}
					}
					g.Expect(found).To(BeTrue(), "expected node %s in /api/nodes response: %s", nodeID, output)
				}, 2*time.Minute, 2*time.Second).Should(Succeed())

				By("verifying authenticated POST tools/list JSON-RPC call against seeded mcp_url from Harness Pod")
				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					py := fmt.Sprintf(
						"import json, urllib.request; req=urllib.request.Request(%q, data=json.dumps({'jsonrpc':'2.0','id':1,'method':'tools/list'}).encode(), headers={'Content-Type':'application/json','Authorization':'Bearer e2e-sandbox-token'}, method='POST'); resp=urllib.request.urlopen(req); print(json.dumps({'status':resp.status,'body':json.loads(resp.read().decode())}))",
						seededMCPURL,
					)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--", "python", "-c", py)
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					var rpcResp struct {
						Status int `json:"status"`
						Body   struct {
							Result struct {
								Tools []map[string]any `json:"tools"`
							} `json:"result"`
						} `json:"body"`
					}
					g.Expect(json.Unmarshal([]byte(strings.TrimSpace(output)), &rpcResp)).To(Succeed())
					g.Expect(rpcResp.Status).To(Equal(200), "tools/list response: %s", output)
					g.Expect(rpcResp.Body.Result.Tools).NotTo(BeEmpty(), "expected non-empty result.tools in: %s", output)
				}, 2*time.Minute, 2*time.Second).Should(Succeed())

				By("verifying unapproved mutating POST tools/call write_file fails closed")
				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					py := fmt.Sprintf(
						"import json, urllib.error, urllib.request; req=urllib.request.Request(%q, data=json.dumps({'jsonrpc':'2.0','id':2,'method':'tools/call','params':{'name':'write_file','arguments':{'path':'blocked.txt','content':'nope'}}}).encode(), headers={'Content-Type':'application/json','Authorization':'Bearer e2e-sandbox-token'}, method='POST')\ntry:\n resp=urllib.request.urlopen(req); print(resp.read().decode())\nexcept urllib.error.HTTPError as e:\n print(e.read().decode())",
						seededMCPURL,
					)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--", "python", "-c", py)
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					lower := strings.ToLower(output)
					g.Expect(
						strings.Contains(lower, "approval permit required") || strings.Contains(lower, "tool disabled by node policy"),
					).To(BeTrue(), "expected fail-closed mutation error, got: %s", output)
				}, 2*time.Minute, 2*time.Second).Should(Succeed())

				By("verifying POST /api/nodes/<node>/test succeeds with online: true")
				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					py := fmt.Sprintf("import urllib.request; req=urllib.request.Request('http://127.0.0.1:8787/api/nodes/%s/test', method='POST'); print(urllib.request.urlopen(req).read().decode())", nodeID)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--", "python", "-c", py)
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					var resp struct {
						Node struct {
							Online bool `json:"online"`
						} `json:"node"`
					}
					g.Expect(json.Unmarshal([]byte(strings.TrimSpace(output)), &resp)).To(Succeed())
					g.Expect(resp.Node.Online).To(BeTrue(), "node test response: %s", output)
				}, 2*time.Minute, 2*time.Second).Should(Succeed())

				By("deleting the Harness Pod and verifying the registered node persists after restart")
				var oldPod string
				Eventually(func(g Gomega) {
					oldPod = getHarnessPod(g)
				}, 30*time.Second, 2*time.Second).Should(Succeed())
				cmd = exec.Command("kubectl", "delete", "pod", oldPod, "-n", harnessNamespace)
				_, err = utils.Run(cmd)
				Expect(err).NotTo(HaveOccurred(), "Failed to delete Harness Pod")

				Eventually(func(g Gomega) {
					newPod := getHarnessPod(g)
					g.Expect(newPod).NotTo(Equal(oldPod))
					cmd := exec.Command("kubectl", "get", "pod", newPod, "-n", harnessNamespace,
						"-o", "jsonpath={.status.conditions[?(@.type=='Ready')].status}")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).To(Equal("True"))
				}, 3*time.Minute, 2*time.Second).Should(Succeed())

				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--",
						"python", "-c", "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8787/api/nodes').read().decode())")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).To(ContainSubstring(nodeID))
				}, 2*time.Minute, 2*time.Second).Should(Succeed())

				By("deploying a TrussiumSandbox CR with harnessRef and verifying automatic fleet registration and deregistration")
				const autoregSandboxName = "sbx-autoreg-e2e"
				autoregManifest := fmt.Sprintf(`apiVersion: runtime.trussium.io/v1alpha1
kind: TrussiumSandbox
metadata:
  name: %s
  namespace: %s
spec:
  projectId: proj-autoreg-e2e
  harnessRef:
    name: %s
  tokenSecretRef:
    name: trussium-mcp-sandbox
    key: token
  approvalSecretRef:
    name: trussium-fleet-approval
    key: secret
  allowInsecureHTTP: true
  enforceNetworkPolicy: true
`, autoregSandboxName, harnessNamespace, harnessRuntimeName)
				cmd = exec.Command("kubectl", "apply", "-f", "-")
				cmd.Stdin = strings.NewReader(autoregManifest)
				_, err = utils.Run(cmd)
				Expect(err).NotTo(HaveOccurred(), "Failed to create auto-registered TrussiumSandbox CR")

				expectedAutoregURL := fmt.Sprintf("http://%s.%s.svc.cluster.local:8080/v1/mcp", autoregSandboxName, harnessNamespace)
				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--",
						"python", "-c", "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8787/api/nodes').read().decode())")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(output).NotTo(ContainSubstring("e2e-sandbox-token"))
					g.Expect(output).NotTo(ContainSubstring(fleetApprovalSecretValue))
					var resp struct {
						Nodes []struct {
							NodeID string `json:"node_id"`
							MCPURL string `json:"mcp_url"`
						} `json:"nodes"`
					}
					g.Expect(json.Unmarshal([]byte(strings.TrimSpace(output)), &resp)).To(Succeed())
					var found bool
					for _, n := range resp.Nodes {
						if n.NodeID == autoregSandboxName {
							g.Expect(n.MCPURL).To(Equal(expectedAutoregURL))
							found = true
						}
					}
					g.Expect(found).To(BeTrue(), "expected auto-registered node %s in /api/nodes response: %s", autoregSandboxName, output)
				}, 2*time.Minute, 2*time.Second).Should(Succeed())

				By("deleting the TrussiumSandbox CR and verifying it is automatically removed from GET /api/nodes")
				cmd = exec.Command("kubectl", "delete", "trussiumsandbox", autoregSandboxName, "-n", harnessNamespace)
				_, err = utils.Run(cmd)
				Expect(err).NotTo(HaveOccurred(), "Failed to delete auto-registered TrussiumSandbox CR")

				Eventually(func(g Gomega) {
					podName := getHarnessPod(g)
					cmd := exec.Command("kubectl", "exec", "-n", harnessNamespace, podName, "-c", "harness", "--",
						"python", "-c", "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8787/api/nodes').read().decode())")
					output, err := utils.Run(cmd)
					g.Expect(err).NotTo(HaveOccurred())
					var resp struct {
						Nodes []struct {
							NodeID string `json:"node_id"`
						} `json:"nodes"`
					}
					g.Expect(json.Unmarshal([]byte(strings.TrimSpace(output)), &resp)).To(Succeed())
					for _, n := range resp.Nodes {
						g.Expect(n.NodeID).NotTo(Equal(autoregSandboxName), "expected %s to be deregistered from /api/nodes: %s", autoregSandboxName, output)
					}
				}, 2*time.Minute, 2*time.Second).Should(Succeed())
			}

			By("disabling harness and verifying <name>-harness resources are cleaned up")
			cmd = exec.Command("kubectl", "patch", "trussiumruntime", harnessRuntimeName, "-n", harnessNamespace, "--type=merge", "-p", `{"spec":{"harness":{"enabled":false}}}`)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to disable harness")

			Eventually(func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "deployment,service,networkpolicy", harnessResource, "-n", harnessNamespace, "--ignore-not-found", "-o", "name")
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(strings.TrimSpace(output)).To(BeEmpty())
			}, 2*time.Minute, 2*time.Second).Should(Succeed())

			By("deleting the TrussiumRuntime CR")
			cmd = exec.Command("kubectl", "delete", "trussiumruntime", harnessRuntimeName, "-n", harnessNamespace)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to delete TrussiumRuntime CR")
		})

		// +kubebuilder:scaffold:e2e-webhooks-checks
	})
})

func serviceAccountToken() (
	string,
	error,
) {
	const tokenRequestRawString = `{
		"apiVersion": "authentication.k8s.io/v1",
		"kind": "TokenRequest"
	}`

	secretName := fmt.Sprintf(
		"%s-token-request",
		serviceAccountName,
	)

	tokenRequestFile := filepath.Join(
		"/tmp",
		secretName,
	)

	err := os.WriteFile(
		tokenRequestFile,
		[]byte(tokenRequestRawString),
		os.FileMode(0o644),
	)
	if err != nil {
		return "", err
	}

	var out string

	Eventually(
		func(g Gomega) {
			cmd := exec.Command(
				"kubectl",
				"create",
				"--raw",
				fmt.Sprintf(
					"/api/v1/namespaces/%s/serviceaccounts/%s/token",
					namespace,
					serviceAccountName,
				),
				"-f",
				tokenRequestFile,
			)

			output, err :=
				cmd.CombinedOutput()

			g.Expect(err).NotTo(
				HaveOccurred(),
			)

			var token tokenRequest

			err = json.Unmarshal(
				output,
				&token,
			)

			g.Expect(err).NotTo(
				HaveOccurred(),
			)

			out =
				token.Status.Token
		},
	).Should(
		Succeed(),
	)

	return out, err
}

func getMetricsOutput() (
	string,
	error,
) {
	cmd := exec.Command(
		"kubectl",
		"logs",
		"curl-metrics",
		"-n",
		namespace,
	)

	return utils.Run(cmd)
}

type tokenRequest struct {
	Status struct {
		Token string `json:"token"`
	} `json:"status"`
}
