package tests

import (
	"fmt"
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/logger"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/stretchr/testify/assert"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
)

var chartPath string = "../../charts/sonarqube"
var releaseName string = "sonarqube"
var expectedContainerImage string = "sonarqube:26.12.0.136340"
var ciImageRunSuffix string = "47105596306-1" // docker-sonarqube run that built the ci-values image
var sqStsTemplate []string = []string{"templates/sonarqube-sts.yaml"}

const communityEditionSuffix = "-community"

func newSQHelmOptions() *helm.Options {
	return &helm.Options{
		ExtraArgs: map[string][]string{"install": {"--dry-run"}},
		SetValues: map[string]string{"monitoringPasscode": "monitoring-test-passcode"}, // See SONAR-24068
		Logger:    logger.Discard,
	}
}

func renderSQStsTemplate(t *testing.T, valuesFile string, helmOptions *helm.Options) appsv1.StatefulSet {
	t.Helper()
	helmOptions.ValuesFiles = []string{valuesFile}
	output, err := helm.RenderTemplateE(t, helmOptions, chartPath, releaseName, sqStsTemplate)
	assert.NoError(t, err)
	var rendered appsv1.StatefulSet
	helm.UnmarshalK8SYaml(t, output, &rendered)
	return rendered
}

func TestInvalidSchema(t *testing.T) {
	table := []struct {
		testCaseName     string
		valuesFilesPaths []string
		expectedError    string
	}{
		{
			testCaseName:     "invalid-edition",
			valuesFilesPaths: []string{"test-cases-values/sonarqube/invalid-edition.yaml"},
			expectedError:    "The 'edition' must be either 'developer' or 'enterprise'.",
		},
		{
			testCaseName:     "no-default-edition",
			valuesFilesPaths: []string{"test-cases-values/sonarqube/invalid-no-default-edition.yaml"},
			expectedError:    "You must choose an 'edition' to install: 'developer' or 'enterprise'. If you want to use SonarQube Community Build, unset 'edition' and set 'community.enabled=true' instead.",
		},
		{
			testCaseName:     "community-disabled-no-edition",
			valuesFilesPaths: []string{"test-cases-values/sonarqube/invalid-community-disabled-no-edition.yaml"},
			expectedError:    "You must choose an 'edition' to install: 'developer' or 'enterprise'. If you want to use SonarQube Community Build, unset 'edition' and set 'community.enabled=true' instead.",
		},
		{
			testCaseName:     "invalid-community-edition",
			valuesFilesPaths: []string{"test-cases-values/sonarqube/invalid-community-edition.yaml"},
			expectedError:    "'community' is not a valid edition. If you want to use SonarQube Community Build, unset 'edition' and set 'community.enabled=true' instead.",
		},
	}

	for _, test := range table {
		t.Run(test.testCaseName, func(t *testing.T) {
			opts := newSQHelmOptions()
			opts.ValuesFiles = test.valuesFilesPaths
			_, err := helm.RenderTemplateE(t, opts, chartPath, releaseName, []string{})
			assert.Error(t, err)
			assert.Contains(t, err.Error(), test.expectedError)
		})
	}
}

func TestNoTagLatestCommunity(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-notag-latest-cb.yaml", newSQHelmOptions())

	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, expectedContainerImage+communityEditionSuffix, actualContainers[0].Image)
}

func TestNoTagAppVersionDeveloper(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-notag-appVersion-developer.yaml", newSQHelmOptions())

	chartMetadata, err := chartutil.LoadChartfile(fmt.Sprintf("%s/Chart.yaml", chartPath))
	if err != nil {
		t.Fatalf("Error loading Chart.yaml file: %s", err)
	}

	expectedImage := fmt.Sprintf("sonarqube:%s-developer", chartMetadata.AppVersion)
	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, expectedImage, actualContainers[0].Image)
}

func TestShouldUseBuildNumber(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-build-number.yaml", newSQHelmOptions())

	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, expectedContainerImage+communityEditionSuffix, actualContainers[0].Image)
}

func TestShouldUseImageTag(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-image-tag-developer.yaml", newSQHelmOptions())

	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, "sonarqube:2026.6.0-enterprise", actualContainers[0].Image)
}

func TestCustomCommunityTag(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-custom-image-values.yaml", newSQHelmOptions())

	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, "sonarqube:lts-community@sha256:3596d14feb065a31ce84cef60cc3ecfb7b47233ef860fd85c0d4e465f676c9f7", actualContainers[0].Image)
}

func TestCommunityBuildNumberEmptyTag(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-community-build-empty-tag.yaml", newSQHelmOptions())

	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, "sonarqube:12345-community", actualContainers[0].Image)
}

func TestCommunityEmptyBuildNumberEmptyTag(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-community-empty-build-empty-tag.yaml", newSQHelmOptions())
	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, "sonarqube:community", actualContainers[0].Image)
}

// TestCiValues loads the values.yaml used by CI at runtime.
func TestCiValues(t *testing.T) {
	rendered := renderSQStsTemplate(t, chartPath+"/ci/ci-values.yaml", newSQHelmOptions())
	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, "sonarsource/"+expectedContainerImage+"-"+ciImageRunSuffix+communityEditionSuffix, actualContainers[0].Image)
}

// TestCiOpenshiftVerifierValues loads the values used by the OpenShift Verifier at runtime: like
// chart-verifier, it layers openshift-verifier/values.yaml over each ci/*-values.yaml.
// chart-verifier deep-merges them, but its helm-lint check first fills the chart defaults into the
// verifier file's maps in place, and those defaults then override the ci file at install (e.g. a
// verifier agentOrchestrator.storage turned the ci file's agentOrchestrator.enabled into false).
// So the verifier file must not set a map-valued top-level key that a ci file sets too.
func TestCiOpenshiftVerifierValues(t *testing.T) {
	verifierValues, err := chartutil.ReadValuesFile(chartPath + "/openshift-verifier/values.yaml")
	assert.NoError(t, err)
	table := []struct {
		ciValuesFile  string
		expectedImage string
	}{
		{ciValuesFile: "ci-values.yaml", expectedImage: "sonarsource/" + expectedContainerImage + "-" + ciImageRunSuffix + communityEditionSuffix},
		{ciValuesFile: "agentic-values.yaml", expectedImage: "sonarqube:2026.6.0-enterprise"},
	}
	for _, tc := range table {
		t.Run(tc.ciValuesFile, func(t *testing.T) {
			ciValues, err := chartutil.ReadValuesFile(chartPath + "/ci/" + tc.ciValuesFile)
			assert.NoError(t, err)
			for key, value := range verifierValues {
				_, isMap := value.(map[string]interface{})
				_, inCiFile := ciValues[key]
				assert.False(t, isMap && inCiFile, "openshift-verifier/values.yaml sets %s, which chart-verifier would reset to the chart defaults in %s", key, tc.ciValuesFile)
			}
			helmOptions := newSQHelmOptions()
			helmOptions.ValuesFiles = []string{chartPath + "/ci/" + tc.ciValuesFile, chartPath + "/openshift-verifier/values.yaml"}
			output, err := helm.RenderTemplateE(t, helmOptions, chartPath, releaseName, sqStsTemplate)
			assert.NoError(t, err)
			var rendered appsv1.StatefulSet
			helm.UnmarshalK8SYaml(t, output, &rendered)
			actualContainers := rendered.Spec.Template.Spec.Containers
			assert.Equal(t, 1, len(actualContainers))
			assert.Equal(t, tc.expectedImage, actualContainers[0].Image)
		})
	}
}

func TestDeveloperEdition(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-developer-edition.yaml", newSQHelmOptions())
	actualContainers := rendered.Spec.Template.Spec.Containers
	assert.Equal(t, 1, len(actualContainers))
	assert.Equal(t, "sonarqube:2026.6.0-developer", actualContainers[0].Image)
}

func findVolumeByName(volumes []v1.Volume, name string) *v1.Volume {
	for _, volume := range volumes {
		if volume.Name == name {
			return &volume
		}
	}
	return nil
}

func TestHostPath(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-persistence-hostpath.yaml", newSQHelmOptions())
	volume := findVolumeByName(rendered.Spec.Template.Spec.Volumes, "sonarqube")
	assert.NotNil(t, volume, "Volume 'sonarqube' should exist but was not found")
	assert.NotNil(t, volume.HostPath, "sonarqube volume should have a HostPath source")
	assert.Equal(t, "/hostPath/path", volume.HostPath.Path)
	assert.Equal(t, v1.HostPathDirectoryOrCreate, *volume.HostPath.Type)
}

func TestPersistenceWithoutHostpath(t *testing.T) {
	rendered := renderSQStsTemplate(t, "test-cases-values/sonarqube/test-persistence-without-hostpath.yaml", newSQHelmOptions())
	volume := findVolumeByName(rendered.Spec.Template.Spec.Volumes, "sonarqube")
	assert.NotNil(t, volume, "Volume 'sonarqube' should exist but was not found")
	assert.Nil(t, volume.HostPath, "sonarqube volume should NOT have a HostPath source")
	assert.Equal(t, "sonarqube-sonarqube", volume.PersistentVolumeClaim.ClaimName)
}
