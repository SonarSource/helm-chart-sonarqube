package tests

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

// Values keys, fixture/template paths and literal values shared by the agent orchestrator
// dependency validation, CA truststore, Istio sidecar injection and values schema tests, kept in
// one place so changing one of them doesn't require touching every test file that asserts on it.
const (
	agentOrchestratorTemplate             = "templates/agent-orchestrator.yaml"
	jdbcOverwriteJdbcURLKey               = "jdbcOverwrite.jdbcUrl"
	jdbcOverwriteEnabledKey               = "jdbcOverwrite.enabled"
	hunterAgentEnabledKey                 = "hunterAgent.enabled"
	remediationAgentEnabledKey            = "remediationAgent.enabled"
	agentOrchestratorEnabledKey           = "agentOrchestrator.enabled"
	agentOrchestratorImageRepositoryKey   = "agentOrchestrator.image.repository"
	exampleAgentOrchestratorImage         = "example.com/agent-orchestrator"
	agenticSigningSecretExistingSecretKey = "agenticSigningSecret.existingSecret"
	agentOrchestratorStorageBucketKey     = "agentOrchestrator.storage.bucket"
	agentOrchestratorCoreDbJdbcURLKey     = "agentOrchestrator.coreDb.jdbcUrl"
	agentOrchestratorCoreDbEndpointKey    = "agentOrchestrator.coreDb.endpoint"
	agentOrchestratorCoreDbNameKey        = "agentOrchestrator.coreDb.name"
	customCAVolumeName                    = "custom-ca"
	orchestratorTruststoreVolumeName      = "orchestrator-truststore"
	istioMeshSidecarMeshPortKey           = "istio.meshSidecar.meshPort"
	sidecarIstioInjectAnnotation          = "sidecar.istio.io/inject"
	istioEnabledKey                       = "istio.enabled"
	gvisorIstioSidecarOffFixture          = "gvisor-istio-sidecar-off.yaml"
	agenticStorageName                    = "agentic-storage"
	// httpScheme is the scheme every in-cluster agentic address in this test suite uses - kept
	// as its own constant (rather than inlined in httpURL) so it's never retyped as a literal.
	httpScheme = "http"
)

// agentVolumeMountsByName / agentVolumesByName index a pod's mounts and volumes by name, so a test
// can assert on the one entry it is about without also pinning every unrelated entry another
// feature legitimately adds to the same pod.
func agentVolumeMountsByName(mounts []corev1.VolumeMount) map[string]corev1.VolumeMount {
	byName := map[string]corev1.VolumeMount{}
	for _, m := range mounts {
		byName[m.Name] = m
	}
	return byName
}

func agentVolumesByName(volumes []corev1.Volume) map[string]corev1.Volume {
	byName := map[string]corev1.Volume{}
	for _, v := range volumes {
		byName[v.Name] = v
	}
	return byName
}

// agentChart describes one chart the agentic pack test suite runs against.
type agentChart struct {
	name      string
	path      string
	release   string
	valuesDir string
	// appTemplate is the path of the template rendering the SonarQube application pod - the
	// two charts name it differently.
	appTemplate string
	// appConfigMapSuffix is appended to fullnamePrefix() to get the name of the ConfigMap holding
	// the application nodes' conf/sonar.properties. templates/config.yaml renders a single
	// ConfigMap in sonarqube, but an app one plus a search one in sonarqube-dce.
	appConfigMapSuffix string
	// sonarPropertiesPath is the values path holding the user's own conf/sonar.properties entries -
	// top-level in sonarqube, under the application nodes in sonarqube-dce.
	sonarPropertiesPath string
	// hasEgressProxy is true for charts that route agent runtime egress through a dedicated Agent
	// Egress Proxy component instead of the legacy networkPolicy.egressAllow escape hatch.
	hasEgressProxy bool
	// hasAgenticKeys is true for charts that derive per-hop agentic signing keys from
	// agenticSigningSecret and mount them on the consuming pods (SONAR-32065). Both charts have
	// the feature; the flag stays so a chart that ever drops it can opt out of the whole file.
	hasAgenticKeys bool
}

// fullnamePrefix is "<release>-<chart>", e.g. "sonarqube-dce-sonarqube-dce" or
// "sonarqube-sonarqube" - the prefix `sonarqube.fullname` produces for every agentic resource name.
func (c agentChart) fullnamePrefix() string {
	return c.release + "-" + c.name
}

// httpURL prefixes host with httpScheme, the scheme every in-cluster agentic address in this test
// suite uses - kept as the single place that builds the URL so it's never retyped (and never
// silently becomes https) across the various *URL helpers in this file.
func httpURL(host string) string {
	return httpScheme + "://" + host
}

// agentProxyURL is the expected value of a runtime's HTTP_PROXY whenever the hand-authored mesh
// sidecar is off. Runtimes address the Agent Egress Proxy by the ClusterIP kubelet publishes as a
// service-link variable (<SERVICE>_SERVICE_HOST), never by its DNS name: resolving that one name
// was the only reason an agent container ever needed a resolver, and agent-networkpolicy.yaml now
// omits kube-dns egress entirely on this path. kubelet expands the $(VAR) reference when it builds
// the container's environment, so the pod sees a literal IP.
func (c agentChart) agentProxyURL() string {
	serviceEnvName := strings.ToUpper(strings.ReplaceAll(c.fullnamePrefix()+"-agent-egress-proxy", "-", "_"))
	return httpURL("$(" + serviceEnvName + "_SERVICE_HOST):3128")
}

// orchestratorURL is the expected value of the sonar.*.orchestrator.url properties once the
// orchestrator is enabled. Charts with an Agent Egress Proxy (hasEgressProxy) route runtime
// traffic through Squid, whose own DNS resolver ignores /etc/resolv.conf's search list and so can
// never resolve a bare Service name - those charts render a fully qualified in-cluster hostname
// instead of the short one the other chart still uses. None of these tests set an explicit
// namespace, so Helm's "default" applies.
func (c agentChart) orchestratorURL() string {
	host := c.fullnamePrefix() + "-agent-orchestrator"
	if c.hasEgressProxy {
		host += ".default.svc.cluster.local"
	}
	return httpURL(host + ":8080")
}

// remediationSonarQubeURL is the fully qualified in-cluster URL the remediation runtime calls
// SonarQube Server at directly for rule-info/analysis-creation, bypassing the orchestrator -
// honouring webContext the same way AGENTIC_SONARQUBE_URL does. Fully qualified, not the bare
// short name, for the same reason as orchestratorURL: Squid's own DNS resolver ignores
// /etc/resolv.conf's search list.
func (c agentChart) remediationSonarQubeURL(webContext string) string {
	return httpURL(c.fullnamePrefix() + ".default.svc.cluster.local:9000" + webContext)
}

var agentCharts = []agentChart{
	{"sonarqube-dce", dceChartPath, dceReleaseName, "test-cases-values/sonarqube-dce", "templates/sonarqube-application.yaml", "-app-config", "applicationNodes.sonarProperties", true, true},
	{"sonarqube", chartPath, releaseName, "test-cases-values/sonarqube", "templates/sonarqube-sts.yaml", "-config", "sonarProperties", true, true},
}

// assertSchedulingWinsOverGlobal asserts that podSpec carries the nodeSelector/toleration/affinity
// trio a runtime's own scheduling settings render under key, shared by the Agent Orchestrator and
// Agent Runtime "scheduling wins over global" tests - the two components use the same pattern
// (nodeSelector[key]=true, one toleration on key, one required node-affinity term on key) with only
// the key itself differing (the family, or "orchestrator").
func assertSchedulingWinsOverGlobal(t *testing.T, podSpec corev1.PodSpec, key string) {
	t.Helper()

	assert.Equal(t, map[string]string{key: "true"}, podSpec.NodeSelector)

	require.Len(t, podSpec.Tolerations, 1)
	assert.Equal(t, key, podSpec.Tolerations[0].Key)

	require.NotNil(t, podSpec.Affinity)
	require.NotNil(t, podSpec.Affinity.NodeAffinity)
	terms := podSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	require.Len(t, terms, 1)
	require.Len(t, terms[0].MatchExpressions, 1)
	assert.Equal(t, key, terms[0].MatchExpressions[0].Key)
}
