package tests

import (
	"strings"
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type istioInjectCase struct {
	name      string
	template  string
	setValues map[string]string
}

// renderWorkloadMeta renders one template off the gvisor-istio-sidecar fixture (already wired
// with agentOrchestrator/hunterAgent/remediationAgent/vortex/istio enabled) and returns the pod
// template's ObjectMeta (labels and annotations). Deployment and StatefulSet share the same
// Spec.Template.ObjectMeta shape, so unmarshalling either into appsv1.Deployment is safe (see
// agenticPodSpec).
func renderWorkloadMeta(t *testing.T, chart agentChart, template string, setValues map[string]string) metav1.ObjectMeta {
	t.Helper()
	opts := &helm.Options{
		Logger:      logger.Discard,
		ValuesFiles: []string{chart.valuesDir + "/gvisor-istio-sidecar.yaml"},
		SetValues:   setValues,
	}
	output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{template})
	require.NoError(t, err)
	for _, doc := range strings.Split(output, "\n---") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		var workload appsv1.Deployment
		helm.UnmarshalK8SYaml(t, doc, &workload)
		return workload.Spec.Template.ObjectMeta
	}
	t.Fatalf("%s rendered no workload", template)
	return metav1.ObjectMeta{}
}

// Every workload this chart puts under STRICT mTLS (peerauthentication.yaml) must also request
// its own sidecar explicitly - namespace-wide auto-injection is an external cluster policy this
// chart can't see, and without a sidecar STRICT mode doesn't degrade to "mTLS unenforced", it
// rejects all the now-plaintext-only traffic the pod can ever receive. Required as BOTH an
// annotation and a label: the sidecar-injector webhook's objectSelector is a LabelSelector and
// can only pre-filter on labels, never annotations (see sonarqube.istio.sidecarInjectAnnotation).
func TestIstioSidecarInjectAnnotation(t *testing.T) {
	shared := []istioInjectCase{
		{"agentOrchestrator", agentOrchestratorTemplate, nil},
		{"vortex", "templates/vortex.yaml", nil},
		{"agentEgressProxy", "templates/agent-egress-proxy.yaml", nil},
		{"mcp", "templates/mcp.yaml", map[string]string{"mcp.enabled": "true"}},
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			cases := append([]istioInjectCase{{"mainWorkload", chart.appTemplate, nil}}, shared...)
			if chart.name == "sonarqube-dce" {
				cases = append(cases, istioInjectCase{"searchNodes", "templates/sonarqube-search.yaml", nil})
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					meta := renderWorkloadMeta(t, chart, tc.template, tc.setValues)
					assert.Equal(t, "true", meta.Annotations[sidecarIstioInjectAnnotation])
					assert.Equal(t, "true", meta.Labels[sidecarIstioInjectAnnotation])
				})
			}
		})
	}
}

// istio.enabled=false must render no sidecar-inject annotation or label at all - it's a no-op
// outside the feature, not a default stance on injection.
func TestIstioSidecarInjectAnnotationOffWhenIstioDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			meta := renderWorkloadMeta(t, chart, agentOrchestratorTemplate, map[string]string{istioEnabledKey: "false"})
			assert.NotContains(t, meta.Annotations, sidecarIstioInjectAnnotation)
			assert.NotContains(t, meta.Labels, sidecarIstioInjectAnnotation)
		})
	}
}

// A gVisor-sandboxed runtime keeps the explicit "false" it needs (istio-init can't run under
// runsc) rather than picking up "true" just because istio.enabled is also set - the two
// annotations are mutually exclusive per pod. Checked as both an annotation and a label, same
// reasoning as TestIstioSidecarInjectAnnotation.
func TestIstioSidecarInjectAnnotationGvisorRuntimeStaysExcluded(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment := gvisorIstioRuntimeDeployment(t, chart, gvisorIstioSidecarOffFixture, "hunter", nil)
			assert.Equal(t, "false", deployment.Spec.Template.Annotations[sidecarIstioInjectAnnotation])
			assert.Equal(t, "false", deployment.Spec.Template.Labels[sidecarIstioInjectAnnotation])
		})
	}
}

// With gVisor off the runtime gets standard injection, so it must ask for a sidecar like every
// other chart-owned workload - as both an annotation and a label.
func TestIstioSidecarInjectAnnotationRuntimeInjectedWithoutGvisor(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment := gvisorIstioRuntimeDeployment(t, chart, gvisorIstioSidecarOffFixture, "hunter",
				map[string]string{"gvisor.enabled": "false"})
			assert.Equal(t, "true", deployment.Spec.Template.Annotations[sidecarIstioInjectAnnotation])
			assert.Equal(t, "true", deployment.Spec.Template.Labels[sidecarIstioInjectAnnotation])
		})
	}
}

// The agent runtime must say "false" rather than say nothing when istio.enabled is off (contrast
// TestIstioSidecarInjectAnnotationOffWhenIstioDisabled, where staying silent is right for a
// trusted workload). Its NetworkPolicy grants no DNS and no istiod egress on that path, which is
// only sound if the pod definitively has no Envoy - and injection is decided by the namespace, not
// by this chart's values, so a namespace-wide istio-injection=enabled label would otherwise hand
// the untrusted runtime a sidecar that could never resolve istiod's discoveryAddress. Both forms
// are required: the injector webhook's objectSelector is a LabelSelector and can only pre-filter
// on labels, never annotations. The Agent Egress Proxy needs the same explicit "false" for the
// same reason - see TestIstioSidecarInjectEgressProxyExcludedWhenIstioDisabled - since its own
// NetworkPolicy only grants istiod egress when istio.enabled is on.
func TestIstioSidecarInjectRuntimeExcludedWhenIstioDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			off := map[string]string{istioEnabledKey: "false"}
			for _, gvisor := range []string{"true", "false"} {
				t.Run("gvisor="+gvisor, func(t *testing.T) {
					setValues := map[string]string{istioEnabledKey: "false", "gvisor.enabled": gvisor}
					deployment := gvisorIstioRuntimeDeployment(t, chart, gvisorIstioSidecarOffFixture, "hunter", setValues)
					assert.Equal(t, "false", deployment.Spec.Template.Annotations[sidecarIstioInjectAnnotation])
					assert.Equal(t, "false", deployment.Spec.Template.Labels[sidecarIstioInjectAnnotation])
				})
			}
			// The contrast is the point: a trusted workload keeps no opinion on the same path.
			meta := renderWorkloadMeta(t, chart, agentOrchestratorTemplate, off)
			assert.NotContains(t, meta.Annotations, sidecarIstioInjectAnnotation)
			assert.NotContains(t, meta.Labels, sidecarIstioInjectAnnotation)
		})
	}
}

// The Agent Egress Proxy's own NetworkPolicy only grants istiod egress when istio.enabled is on,
// so an unexpected sidecar from a namespace-wide istio-injection=enabled label would sit
// permanently NotReady - breaking every agent runtime's only egress path. Like the agent runtime
// (TestIstioSidecarInjectRuntimeExcludedWhenIstioDisabled), it must say "false" explicitly rather
// than stay silent when istio.enabled is off.
func TestIstioSidecarInjectEgressProxyExcludedWhenIstioDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			meta := renderWorkloadMeta(t, chart, "templates/agent-egress-proxy.yaml", map[string]string{istioEnabledKey: "false"})
			assert.Equal(t, "false", meta.Annotations[sidecarIstioInjectAnnotation])
			assert.Equal(t, "false", meta.Labels[sidecarIstioInjectAnnotation])
		})
	}
}
