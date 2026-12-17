package tests

import (
	"encoding/json"
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"sigs.k8s.io/yaml"
)

// MCP is a standalone service deployed alongside SonarQube, like Vortex, and is independent of
// the orchestrator/hunterAgent/remediationAgent.

func renderMcp(t *testing.T, chart agentChart, fixture string, setValues map[string]string) (string, error) {
	t.Helper()
	opts := &helm.Options{
		Logger:      logger.Discard,
		ValuesFiles: []string{chart.valuesDir + "/" + fixture},
		SetValues:   setValues,
	}
	return helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{"templates/mcp.yaml"})
}

func mcpDeployment(t *testing.T, chart agentChart, fixture string, setValues map[string]string) appsv1.Deployment {
	t.Helper()
	output, err := renderMcp(t, chart, fixture, setValues)
	require.NoError(t, err)

	var deployment appsv1.Deployment
	helm.UnmarshalK8SYaml(t, output, &deployment)
	require.NotEmpty(t, deployment.Name, "no Deployment rendered by templates/mcp.yaml")
	return deployment
}

func TestMcpRecreatesPodBeforeReusingDataVolume(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment := mcpDeployment(t, chart, "mcp-enabled.yaml", nil)
			assert.Equal(t, appsv1.RecreateDeploymentStrategyType, deployment.Spec.Strategy.Type)
			assert.Nil(t, deployment.Spec.Strategy.RollingUpdate)
			require.NotNil(t, deployment.Spec.Replicas)
			assert.EqualValues(t, 1, *deployment.Spec.Replicas)
			volume := findVolumeByName(deployment.Spec.Template.Spec.Volumes, "mcp-data")
			require.NotNil(t, volume)
			require.NotNil(t, volume.PersistentVolumeClaim)
			assert.Equal(t, deployment.Name, volume.PersistentVolumeClaim.ClaimName)
		})
	}
}

func TestMcpUpgradeClearsDefaultRollingUpdate(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderMcp(t, chart, "mcp-enabled.yaml", nil)
			require.NoError(t, err)
			desired, err := yaml.YAMLToJSON([]byte(output))
			require.NoError(t, err)
			var previous map[string]interface{}
			require.NoError(t, json.Unmarshal(desired, &previous))
			spec := previous["spec"].(map[string]interface{})
			delete(spec, "strategy")
			original, err := json.Marshal(previous)
			require.NoError(t, err)
			spec["strategy"] = map[string]interface{}{
				"type": "RollingUpdate",
				"rollingUpdate": map[string]interface{}{
					"maxSurge": "25%", "maxUnavailable": "25%",
				},
			}
			live, err := json.Marshal(previous)
			require.NoError(t, err)
			metadata, err := strategicpatch.NewPatchMetaFromStruct(appsv1.Deployment{})
			require.NoError(t, err)
			patch, err := strategicpatch.CreateThreeWayMergePatch(original, desired, live, metadata, true)
			require.NoError(t, err)
			updated, err := strategicpatch.StrategicMergePatch(live, patch, appsv1.Deployment{})
			require.NoError(t, err)
			var deployment appsv1.Deployment
			require.NoError(t, json.Unmarshal(updated, &deployment))
			assert.Equal(t, appsv1.RecreateDeploymentStrategyType, deployment.Spec.Strategy.Type)
			assert.Nil(t, deployment.Spec.Strategy.RollingUpdate)
		})
	}
}

// MCP's own scheduling settings take precedence over the chart's global ones.
func TestMcpSchedulingWinsOverGlobal(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			podSpec := mcpDeployment(t, chart, "mcp-global-scheduling.yaml", nil).Spec.Template.Spec

			assert.Equal(t, map[string]string{"mcp": "true"}, podSpec.NodeSelector)

			require.Len(t, podSpec.Tolerations, 1)
			assert.Equal(t, "mcp", podSpec.Tolerations[0].Key)

			require.NotNil(t, podSpec.Affinity)
			require.NotNil(t, podSpec.Affinity.NodeAffinity)
			terms := podSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
			require.Len(t, terms, 1)
			require.Len(t, terms[0].MatchExpressions, 1)
			assert.Equal(t, "mcp", terms[0].MatchExpressions[0].Key)
		})
	}
}

// The built-in wait-for-sonarqube init container follows initContainers.resources, like every
// other init container, for clusters that require resources on all of them (SONAR-33186).
func TestMcpWaitForSonarqubeResources(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			t.Run("unset renders no resources", func(t *testing.T) {
				initContainers := mcpDeployment(t, chart, "mcp-enabled.yaml", nil).Spec.Template.Spec.InitContainers
				waitFor := findInitContainerByName(initContainers, "wait-for-sonarqube")
				require.NotNil(t, waitFor)
				assert.Empty(t, waitFor.Resources.Requests)
				assert.Empty(t, waitFor.Resources.Limits)
			})

			t.Run("set renders initContainers.resources", func(t *testing.T) {
				initContainers := mcpDeployment(t, chart, "mcp-enabled.yaml", initContainersResources).Spec.Template.Spec.InitContainers
				waitFor := findInitContainerByName(initContainers, "wait-for-sonarqube")
				require.NotNil(t, waitFor)
				assertInitContainersResources(t, waitFor.Resources)
			})
		})
	}
}
