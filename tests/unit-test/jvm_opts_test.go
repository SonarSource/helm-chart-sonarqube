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
)

const (
	jvmOptsBaselineFixture = "jvm-opts-baseline.yaml"
	jvmOptsWebHeap         = "-Xmx2g"
	jvmOptsCeHeap          = "-Xmx1g"
	sonarWebJavaOptsKey    = "sonar.web.javaOpts"
	sonarCeJavaOptsKey     = "sonar.ce.javaOpts"
	sonarWebJavaOptsExtra  = "-Dsome.other=true"
	sonarCeJavaOptsExtra   = "-Dce.other=true"
)

// jvmOptsValueKey returns the values path for the deprecated jvmOpts/jvmCeOpts knob, which sits
// under applicationNodes in sonarqube-dce but at the chart root in sonarqube.
func jvmOptsValueKey(chart agentChart, field string) string {
	if chart.name == "sonarqube-dce" {
		return "applicationNodes." + field
	}
	return field
}

// sonarPropertyValueKey escapes the dots of a sonar.properties key so it survives Helm's --set
// dotted-path parsing as a single map key instead of being split into nested maps.
func sonarPropertyValueKey(chart agentChart, property string) string {
	return chart.sonarPropertiesPath + "." + strings.ReplaceAll(property, ".", `\.`)
}

func jvmOptsAppContainer(t *testing.T, chart agentChart, fixture string, setValues map[string]string) corev1.PodSpec {
	t.Helper()
	opts := &helm.Options{
		Logger:      logger.Discard,
		ValuesFiles: []string{chart.valuesDir + "/" + fixture},
		SetValues:   setValues,
	}
	output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{chart.appTemplate})
	require.NoError(t, err)

	if chart.name == "sonarqube-dce" {
		var deployment appsv1.Deployment
		helm.UnmarshalK8SYaml(t, output, &deployment)
		return deployment.Spec.Template.Spec
	}

	var sts appsv1.StatefulSet
	helm.UnmarshalK8SYaml(t, output, &sts)
	return sts.Spec.Template.Spec
}

// Setting only the deprecated jvmOpts/jvmCeOpts (no conflicting sonarProperties key) must keep
// behaving exactly as before: it becomes the whole SONAR_*_JAVAOPTS value.
func TestJvmOptsAloneIsUsedAsIs(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := jvmOptsAppContainer(t, chart, jvmOptsBaselineFixture, map[string]string{
				jvmOptsValueKey(chart, "jvmOpts"):   jvmOptsWebHeap,
				jvmOptsValueKey(chart, "jvmCeOpts"): jvmOptsCeHeap,
			}).Containers[0]

			assert.Equal(t, jvmOptsWebHeap, findEnvByName(container, "SONAR_WEB_JAVAOPTS").Value)
			assert.Equal(t, jvmOptsCeHeap, findEnvByName(container, "SONAR_CE_JAVAOPTS").Value)
		})
	}
}

// Setting only sonar.web.javaOpts/sonar.ce.javaOpts (no jvmOpts/jvmCeOpts) must also keep behaving
// exactly as before: it becomes the whole SONAR_*_JAVAOPTS value.
func TestSonarPropertiesJavaOptsAloneIsUsedAsIs(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := jvmOptsAppContainer(t, chart, jvmOptsBaselineFixture, map[string]string{
				sonarPropertyValueKey(chart, sonarWebJavaOptsKey): sonarWebJavaOptsExtra,
				sonarPropertyValueKey(chart, sonarCeJavaOptsKey):  sonarCeJavaOptsExtra,
			}).Containers[0]

			assert.Equal(t, sonarWebJavaOptsExtra, findEnvByName(container, "SONAR_WEB_JAVAOPTS").Value)
			assert.Equal(t, sonarCeJavaOptsExtra, findEnvByName(container, "SONAR_CE_JAVAOPTS").Value)
		})
	}
}

// SONAR-32320: when both the deprecated jvmOpts/jvmCeOpts and their sonarProperties replacement are
// set, the resulting env var must combine both instead of silently dropping jvmOpts/jvmCeOpts -
// losing a heap setting like -Xmx this way could leave SonarQube running on an unbounded default
// heap.
func TestJvmOptsMergesWithSonarPropertiesJavaOpts(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := jvmOptsAppContainer(t, chart, jvmOptsBaselineFixture, map[string]string{
				jvmOptsValueKey(chart, "jvmOpts"):                 jvmOptsWebHeap,
				jvmOptsValueKey(chart, "jvmCeOpts"):               jvmOptsCeHeap,
				sonarPropertyValueKey(chart, sonarWebJavaOptsKey): sonarWebJavaOptsExtra,
				sonarPropertyValueKey(chart, sonarCeJavaOptsKey):  sonarCeJavaOptsExtra,
			}).Containers[0]

			assert.Equal(t, jvmOptsWebHeap+" "+sonarWebJavaOptsExtra, findEnvByName(container, "SONAR_WEB_JAVAOPTS").Value)
			assert.Equal(t, jvmOptsCeHeap+" "+sonarCeJavaOptsExtra, findEnvByName(container, "SONAR_CE_JAVAOPTS").Value)
		})
	}
}

// A jvmOpts/jvmCeOpts explicitly nulled in the user's values file (rather than merely left at the
// chart's default "") is not replaced by the chart default - Helm leaves it nil. Concatenating a
// nil into the printf must not leak the Go "%!s(<nil>)" placeholder into the env var.
func TestNilJvmOptsDoesNotLeakIntoSonarPropertiesJavaOpts(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := jvmOptsAppContainer(t, chart, jvmOptsBaselineFixture, map[string]string{
				jvmOptsValueKey(chart, "jvmOpts"):                 "null",
				jvmOptsValueKey(chart, "jvmCeOpts"):               "null",
				sonarPropertyValueKey(chart, sonarWebJavaOptsKey): sonarWebJavaOptsExtra,
				sonarPropertyValueKey(chart, sonarCeJavaOptsKey):  sonarCeJavaOptsExtra,
			}).Containers[0]

			assert.Equal(t, sonarWebJavaOptsExtra, findEnvByName(container, "SONAR_WEB_JAVAOPTS").Value)
			assert.Equal(t, sonarCeJavaOptsExtra, findEnvByName(container, "SONAR_CE_JAVAOPTS").Value)
		})
	}
}

// Same as above, mirrored: a nulled sonar.web.javaOpts/sonar.ce.javaOpts must not leak "%!s(<nil>)"
// into the env var either, while jvmOpts/jvmCeOpts still applies.
func TestNilSonarPropertiesJavaOptsDoesNotLeakIntoJvmOpts(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := jvmOptsAppContainer(t, chart, jvmOptsBaselineFixture, map[string]string{
				jvmOptsValueKey(chart, "jvmOpts"):                 jvmOptsWebHeap,
				jvmOptsValueKey(chart, "jvmCeOpts"):               jvmOptsCeHeap,
				sonarPropertyValueKey(chart, sonarWebJavaOptsKey): "null",
				sonarPropertyValueKey(chart, sonarCeJavaOptsKey):  "null",
			}).Containers[0]

			assert.Equal(t, jvmOptsWebHeap, findEnvByName(container, "SONAR_WEB_JAVAOPTS").Value)
			assert.Equal(t, jvmOptsCeHeap, findEnvByName(container, "SONAR_CE_JAVAOPTS").Value)
		})
	}
}
