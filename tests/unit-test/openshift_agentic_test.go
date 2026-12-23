package tests

import (
	"strings"
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

// SONAR-31373: flipping OpenShift.enabled must be enough to install the agentic pack, so the
// fixture below is the whole pack with every NetworkPolicy on and gVisor left at its defaults.
const openShiftAgenticFixture = "openshift-agentic.yaml"

// Values key and literal RuntimeClass names repeated across the OpenShift agent runtime class
// tests, kept in one place so changing one of them doesn't require touching every assertion that
// uses it.
const (
	openShiftAgentRuntimeClassNameKey = "OpenShift.agentRuntimeClassName"
	kataRemoteRuntimeClass            = "kata-remote"
)

// renderOpenShift renders the given templates against the OpenShift fixture. Helm executes
// validation.yaml on every render, so a validation `fail` surfaces here regardless of which
// template is the show-only target (used by the negative case below).
func renderOpenShift(t *testing.T, chart agentChart, setValues map[string]string, templates ...string) (string, error) {
	t.Helper()
	opts := &helm.Options{
		Logger:      logger.Discard,
		ValuesFiles: []string{chart.valuesDir + "/" + openShiftAgenticFixture},
		SetValues:   setValues,
	}
	return helm.RenderTemplateE(t, opts, chart.path, chart.release, templates)
}

// openShiftNetworkPolicies returns every NetworkPolicy the chart renders - the one guarding
// SonarQube itself (two of them in sonarqube-dce: app and search), one per agent runtime family,
// and the Agent Egress Proxy's. All but the agent runtime ones carry a DNS egress rule from the
// shared helper unconditionally; the agent runtime policies only gain one once the pod actually
// has an Envoy to make the lookup pointless to withhold (see sonarqube.agentRuntime.hasEnvoy) -
// with istio.enabled defaulting to false, that fixture leaves them with none at all.
func openShiftNetworkPolicies(t *testing.T, chart agentChart, setValues map[string]string) []networkingv1.NetworkPolicy {
	t.Helper()
	output, err := renderOpenShift(t, chart, setValues,
		"templates/networkpolicy.yaml",
		"templates/agent-networkpolicy.yaml",
		"templates/agent-egress-proxy-networkpolicy.yaml",
	)
	require.NoError(t, err)

	var policies []networkingv1.NetworkPolicy
	for _, doc := range splitGvisorDocs(output) {
		if gvisorDocKind(doc) != "NetworkPolicy" {
			continue
		}
		var policy networkingv1.NetworkPolicy
		helm.UnmarshalK8SYaml(t, doc, &policy)
		policies = append(policies, policy)
	}
	require.NotEmpty(t, policies)
	return policies
}

// dnsEgressRules picks out the egress rules that are about DNS - the ones naming a port the helper
// can emit. Anything else (the orchestrator, the proxy, the search nodes) is left alone.
func dnsEgressRules(policy networkingv1.NetworkPolicy) []networkingv1.NetworkPolicyEgressRule {
	var rules []networkingv1.NetworkPolicyEgressRule
	for _, rule := range policy.Spec.Egress {
		for _, port := range rule.Ports {
			if port.Port != nil && (port.Port.IntValue() == 53 || port.Port.IntValue() == 5353) {
				rules = append(rules, rule)
				break
			}
		}
	}
	return rules
}

func portProtocols(t *testing.T, rule networkingv1.NetworkPolicyEgressRule) map[string]int {
	t.Helper()
	byProtocol := map[string]int{}
	for _, port := range rule.Ports {
		require.NotNil(t, port.Port)
		protocol := "TCP"
		if port.Protocol != nil {
			protocol = string(*port.Protocol)
		}
		byProtocol[protocol] = port.Port.IntValue()
	}
	return byProtocol
}

// On OpenShift the DNS rule has to name the openshift-dns namespace and port 5353: the platform's
// CoreDNS pods carry no k8s-app label, and OVN-Kubernetes matches egress ACLs after DNAT, so a
// port-53 rule is never hit and every pod loses DNS the moment a policy is applied.
func TestOpenShiftDnsEgressRule(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			policies := openShiftNetworkPolicies(t, chart, nil)
			for _, policy := range policies {
				t.Run(policy.Name, func(t *testing.T) {
					rules := dnsEgressRules(policy)
					if isAgentRuntimeNetworkPolicy(policy) {
						// istio.enabled defaults to false, so these pods get no Envoy and
						// correctly withhold DNS entirely (see sonarqube.agentRuntime.hasEnvoy).
						assert.Empty(t, rules, "no Envoy means no DNS egress rule to withhold in the first place")
						return
					}
					require.Len(t, rules, 1, "exactly one DNS egress rule")

					require.Len(t, rules[0].To, 1)
					peer := rules[0].To[0]
					require.NotNil(t, peer.NamespaceSelector)
					assert.Equal(t, map[string]string{"kubernetes.io/metadata.name": "openshift-dns"},
						peer.NamespaceSelector.MatchLabels)
					assert.Nil(t, peer.PodSelector, "openshift-dns pods carry no k8s-app label to select on")

					assert.Equal(t, map[string]int{"UDP": 5353, "TCP": 5353}, portProtocols(t, rules[0]))
				})
			}
		})
	}
}

// isAgentRuntimeNetworkPolicy identifies the hunter/remediation NetworkPolicies emitted by
// agent-networkpolicy.yaml, the only ones whose DNS egress rule is conditional on the pod
// actually getting an Envoy rather than being unconditional.
func isAgentRuntimeNetworkPolicy(policy networkingv1.NetworkPolicy) bool {
	return policy.Labels["sonarqube.agent/component"] == "runtime"
}

// The same rule off OpenShift must keep targeting kube-dns on 53 - this is the regression guard for
// every non-OpenShift user of both charts.
func TestDnsEgressRuleOffOpenShift(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			policies := openShiftNetworkPolicies(t, chart, map[string]string{"OpenShift.enabled": "false"})
			for _, policy := range policies {
				t.Run(policy.Name, func(t *testing.T) {
					rules := dnsEgressRules(policy)
					if isAgentRuntimeNetworkPolicy(policy) {
						// Same reasoning as TestOpenShiftDnsEgressRule: istio.enabled defaults to
						// false regardless of OpenShift.enabled, so no Envoy, no DNS rule.
						assert.Empty(t, rules, "no Envoy means no DNS egress rule to withhold in the first place")
						return
					}
					require.Len(t, rules, 1)

					require.Len(t, rules[0].To, 1)
					peer := rules[0].To[0]
					require.NotNil(t, peer.NamespaceSelector)
					assert.Empty(t, peer.NamespaceSelector.MatchLabels)
					require.NotNil(t, peer.PodSelector)
					assert.Equal(t, map[string]string{"k8s-app": "kube-dns"}, peer.PodSelector.MatchLabels)

					assert.Equal(t, map[string]int{"UDP": 53, "TCP": 53}, portProtocols(t, rules[0]))
				})
			}
		})
	}
}

// gvisor.enabled and gvisor.installer.enabled both default to true, but on OpenShift the feature
// cannot work: the installer needs containerd plus privileged/hostPID (no SCC grants that) and
// CRI-O has no runsc handler. Rendering it anyway produced a RuntimeClass the runtimes could never
// be scheduled with, while Helm still reported success - so gvisor.* is skipped wholesale and the
// runtimes are sandboxed with Kata (OpenShift.agentRuntimeClassName) instead.
func TestOpenShiftGvisorOffByDefault(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			// helm --show-only errors out when its target renders nothing at all, which is
			// exactly the expected outcome here; assert on the message so a validation
			// failure (also Error + empty output) cannot pass for it.
			output, err := renderOpenShift(t, chart, nil, "templates/gvisor.yaml")
			require.Error(t, err, "gvisor.yaml must render nothing on OpenShift")
			assert.Contains(t, err.Error(), "could not find template")
			assert.Empty(t, strings.TrimSpace(output), "no RuntimeClass and no installer DaemonSet")

			for _, deployment := range openShiftAgentRuntimes(t, chart, nil) {
				require.NotNil(t, deployment.Spec.Template.Spec.RuntimeClassName, deployment.Name)
				assert.Equal(t, "kata", *deployment.Spec.Template.Spec.RuntimeClassName,
					"%s must default to the Kata RuntimeClass on OpenShift", deployment.Name)
			}
		})
	}
}

// The Kata RuntimeClass name is a cluster fact the chart cannot know - peer-pod clusters call it
// kata-remote - so it has to be overridable, and overriding it must not start creating one.
func TestOpenShiftAgentRuntimeClassOverride(t *testing.T) {
	override := map[string]string{openShiftAgentRuntimeClassNameKey: kataRemoteRuntimeClass}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderOpenShift(t, chart, override, "templates/gvisor.yaml")
			require.Error(t, err, "the chart never creates the RuntimeClass on OpenShift")
			// Same reason as TestOpenShiftGvisorOffByDefault: without this a validation
			// failure would also be Error + empty output and pass for "renders nothing".
			assert.Contains(t, err.Error(), "could not find template")
			assert.Empty(t, strings.TrimSpace(output))

			for _, deployment := range openShiftAgentRuntimes(t, chart, override) {
				require.NotNil(t, deployment.Spec.Template.Spec.RuntimeClassName, deployment.Name)
				assert.Equal(t, kataRemoteRuntimeClass, *deployment.Spec.Template.Spec.RuntimeClassName, deployment.Name)
			}
		})
	}
}

// Emptying the name is the documented opt-out for clusters without the sandboxed containers
// operator: no runtimeClassName at all, so the runtimes are admitted under the default runtime
// rather than rejected for referencing a RuntimeClass that does not exist.
func TestOpenShiftAgentRuntimeClassOptOut(t *testing.T) {
	optOut := map[string]string{openShiftAgentRuntimeClassNameKey: ""}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for _, deployment := range openShiftAgentRuntimes(t, chart, optOut) {
				assert.Nil(t, deployment.Spec.Template.Spec.RuntimeClassName,
					"%s must carry no runtimeClassName when the name is emptied", deployment.Name)
			}
		})
	}
}

func openShiftAgentRuntimes(t *testing.T, chart agentChart, setValues map[string]string) []appsv1.Deployment {
	t.Helper()
	output, err := renderOpenShift(t, chart, setValues, agentRuntimeTemplate)
	require.NoError(t, err)

	var deployments []appsv1.Deployment
	for _, doc := range splitGvisorDocs(output) {
		var deployment appsv1.Deployment
		helm.UnmarshalK8SYaml(t, doc, &deployment)
		deployments = append(deployments, deployment)
	}
	require.Len(t, deployments, 2, "hunter and remediation")
	return deployments
}

// Every agentic workload must leave the UID/GID choice to OpenShift: restricted-v2 admits pods
// under the namespace's own uid-range and rejects any explicit runAsUser outside it, which is what
// used to keep the whole pack from ever starting.
func TestOpenShiftAgenticWorkloadsDropUids(t *testing.T) {
	templates := []string{
		agentOrchestratorTemplate,
		agentRuntimeTemplate,
		"templates/vortex.yaml",
		"templates/agent-egress-proxy.yaml",
		"templates/agent-key-derivation-hook.yaml",
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for _, template := range templates {
				t.Run(template, func(t *testing.T) {
					output, err := renderOpenShift(t, chart, nil, template)
					require.NoError(t, err)
					docs := splitGvisorDocs(output)
					require.NotEmpty(t, docs)

					for _, doc := range docs {
						// Deployment, Job and bare Pod all carry the pod template at a
						// different path, so assert on the raw manifest instead of picking a
						// typed struct per kind.
						assert.NotContains(t, doc, "runAsUser:")
						assert.NotContains(t, doc, "runAsGroup:")
						assert.NotContains(t, doc, "fsGroup:")
						// The hardening that must survive the UID stripping.
						assert.Contains(t, doc, "runAsNonRoot: true")
					}
				})
			}
		})
	}
}

// Off OpenShift the explicit UIDs must stay: they are what makes the images run as a known
// non-root user on clusters that do not assign one.
func TestAgenticWorkloadsKeepUidsOffOpenShift(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderOpenShift(t, chart,
				map[string]string{"OpenShift.enabled": "false"}, agentOrchestratorTemplate)
			require.NoError(t, err)
			assert.Contains(t, output, "runAsUser:")
		})
	}
}

// Guard against the pod-level securityContext coming back as an empty map: `{}` is not the same as
// absent to some admission plugins, and the helper relies on `with` skipping it entirely.
func TestOpenShiftOrchestratorPodSecurityContextAbsent(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderOpenShift(t, chart, nil, agentOrchestratorTemplate)
			require.NoError(t, err)

			var deployment appsv1.Deployment
			helm.UnmarshalK8SYaml(t, output, &deployment)
			assert.Nil(t, deployment.Spec.Template.Spec.SecurityContext)

			for _, container := range deployment.Spec.Template.Spec.Containers {
				assertNoExplicitUser(t, container.Name, container.SecurityContext)
			}
			for _, container := range deployment.Spec.Template.Spec.InitContainers {
				assertNoExplicitUser(t, container.Name, container.SecurityContext)
			}
		})
	}
}

// The install-oracle-jdbc-driver init containers, in the SonarQube and the orchestrator pods, must
// drop the UIDs too: the SonarQube pod's one used to take initContainers.securityContext as is,
// whose default runAsUser: 1000 restricted-v2 rejects, so the pod was never created (SONAR-32565).
func TestOpenShiftOracleJdbcDriverInitContainersDropUids(t *testing.T) {
	oracleDriver := map[string]string{"jdbcOverwrite.oracleJdbcDriver.url": "https://example.com/ojdbc11.jar"}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for _, template := range []string{chart.appTemplate, agentOrchestratorTemplate} {
				t.Run(template, func(t *testing.T) {
					output, err := renderOpenShift(t, chart, oracleDriver, template)
					require.NoError(t, err)

					var pod struct {
						Spec struct {
							Template corev1.PodTemplateSpec `json:"template"`
						} `json:"spec"`
					}
					helm.UnmarshalK8SYaml(t, output, &pod)
					found := false
					for _, container := range pod.Spec.Template.Spec.InitContainers {
						if container.Name == "install-oracle-jdbc-driver" {
							found = true
							assertNoExplicitUser(t, container.Name, container.SecurityContext)
						}
					}
					assert.True(t, found, "install-oracle-jdbc-driver init container not rendered")
				})
			}
		})
	}
}

func assertNoExplicitUser(t *testing.T, name string, securityContext *corev1.SecurityContext) {
	t.Helper()
	require.NotNil(t, securityContext, name)
	assert.Nil(t, securityContext.RunAsUser, name)
	assert.Nil(t, securityContext.RunAsGroup, name)
}

// The missing-RuntimeClass guard has to stay inert wherever it cannot reach a cluster: `lookup`
// returns nothing during `helm template` and client-side `--dry-run`, which is indistinguishable
// from "the RuntimeClass is absent". Every case below would be a hard failure against a live
// cluster without the named class; offline they must all render. The real failure is covered by
// tests/dynamic-compatibility-test (it needs --dry-run=server for `lookup` to be live).
func TestOpenShiftAgentRuntimeClassCheckSkippedWithoutCluster(t *testing.T) {
	cases := []struct {
		name string
		set  map[string]string
	}{
		{"default kata", nil},
		{"another runtime", map[string]string{openShiftAgentRuntimeClassNameKey: kataRemoteRuntimeClass}},
		{"name that cannot exist", map[string]string{openShiftAgentRuntimeClassNameKey: "no-such-runtimeclass"}},
		{"check bypassed", map[string]string{"OpenShift.skipAgentRuntimeClassCheck": "true"}},
		{"sandboxing opted out", map[string]string{openShiftAgentRuntimeClassNameKey: ""}},
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					// The guard lives in validation.yaml, which Helm renders whatever the
					// --show-only target is, so any template proves it did not fire.
					_, err := renderOpenShift(t, chart, tc.set, agentRuntimeTemplate)
					require.NoError(t, err)
				})
			}
		})
	}
}

// skipAgentRuntimeClassCheck must gate the existence check and nothing else - the runtimes still
// get sandboxed with the same RuntimeClass, so bypassing the check cannot quietly unsandbox them.
func TestOpenShiftSkipAgentRuntimeClassCheckChangesNoManifest(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			checked, err := renderOpenShift(t, chart, nil, agentRuntimeTemplate)
			require.NoError(t, err)
			bypassed, err := renderOpenShift(t, chart,
				map[string]string{"OpenShift.skipAgentRuntimeClassCheck": "true"}, agentRuntimeTemplate)
			require.NoError(t, err)
			assert.Equal(t, checked, bypassed)
		})
	}
}
