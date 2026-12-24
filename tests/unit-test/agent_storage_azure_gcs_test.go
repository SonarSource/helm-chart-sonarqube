package tests

import (
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// Fixture names, template paths, values keys and sample credentials repeated across the Azure and
// GCS storage tests in this file, kept in one place so changing one of them doesn't require
// touching every test case that references it.
const (
	vortexEnabledFixture                        = "vortex-enabled.yaml"
	vortexSecretTemplate                        = "templates/vortex-secret.yaml"
	vortexStorageTypeKey                        = "vortexAnalysis.storage.type"
	vortexStorageAzureContainerKey              = "vortexAnalysis.storage.azure.container"
	vortexStorageAzureConnectionStringKey       = "vortexAnalysis.storage.azure.connectionString"
	orchestratorStorageTypeKey                  = "agentOrchestrator.storage.type"
	orchestratorStorageBucketKey                = "agentOrchestrator.storage.bucket"
	orchestratorStorageAzureContainerKey        = "agentOrchestrator.storage.azure.container"
	orchestratorStorageAzureConnectionStringKey = "agentOrchestrator.storage.azure.connectionString"
	orchestratorStorageExistingSecretKey        = "agentOrchestrator.storage.existingSecret"
	agentOrchestratorSecretTemplate             = "templates/agent-orchestrator-secret.yaml"
	devStorageConnectionString                  = "UseDevelopmentStorage=true"
	agentJobsContainer                          = "agent-jobs"
	gcsProjectID                                = "my-project"
	gcsCredentialsJSON                          = "service-account-key"
	mySecretName                                = "my-secret"
	noChartManagedSecretMsg                     = "no chart-managed Secret is rendered when existingSecret is set"
)

func renderVortexDeploymentFromFixture(t *testing.T, chart agentChart, setValues map[string]string) (appsv1.Deployment, error) {
	t.Helper()
	return renderDeployment(t, chart, vortexEnabledFixture, "templates/vortex.yaml", setValues)
}

func renderStorageSecret(t *testing.T, chart agentChart, fixture, template string, setValues map[string]string) corev1.Secret {
	t.Helper()
	opts := &helm.Options{
		Logger:      logger.Discard,
		ValuesFiles: []string{chart.valuesDir + "/" + fixture},
		SetValues:   setValues,
	}
	output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{template})
	require.NoError(t, err)
	var secret corev1.Secret
	helm.UnmarshalK8SYaml(t, output, &secret)
	return secret
}

func assertSecretEnv(t *testing.T, container corev1.Container, name, secretName string) {
	t.Helper()
	env := findEnvByName(container, name)
	require.NotNil(t, env, "%s must be set", name)
	require.NotNil(t, env.ValueFrom)
	require.NotNil(t, env.ValueFrom.SecretKeyRef)
	assert.Equal(t, secretName, env.ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, name, env.ValueFrom.SecretKeyRef.Key)
}

// Azure and GCS have no region, and Azure addresses a container instead of a bucket, so neither
// may be asked for a region (and Azure not for a bucket) the way S3 is.
func TestVortexAzureAndGCSNeedNoRegion(t *testing.T) {
	cases := map[string]map[string]string{
		"AZURE without region and bucket": {
			vortexStorageTypeKey:                  "AZURE",
			"vortexAnalysis.storage.region":       "",
			"vortexAnalysis.storage.bucket":       "",
			vortexStorageAzureContainerKey:        "ctx",
			vortexStorageAzureConnectionStringKey: "cs",
		},
		"GCS without region": {
			vortexStorageTypeKey:            "GCS",
			"vortexAnalysis.storage.region": "",
		},
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for name, setValues := range cases {
				t.Run(name, func(t *testing.T) {
					_, err := renderVortexDeploymentFromFixture(t, chart, setValues)
					require.NoError(t, err)
				})
			}
		})
	}
}

func TestVortexGCSStillRequiresBucket(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			_, err := renderVortexDeploymentFromFixture(t, chart, map[string]string{
				vortexStorageTypeKey:            "GCS",
				"vortexAnalysis.storage.bucket": "",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "vortexAnalysis.storage.bucket is not set")
		})
	}
}

func TestVortexAzureStorage(t *testing.T) {
	setValues := map[string]string{
		vortexStorageTypeKey:                  "AZURE",
		vortexStorageAzureContainerKey:        "analysis-context",
		vortexStorageAzureConnectionStringKey: devStorageConnectionString,
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment, err := renderVortexDeploymentFromFixture(t, chart, setValues)
			require.NoError(t, err)
			container := deployment.Spec.Template.Spec.Containers[0]

			assert.Equal(t, "AZURE", findEnvByName(container, "SONAR_AGENTIC_STORAGE_TYPE").Value)
			assert.Equal(t, "analysis-context", findEnvByName(container, "SONAR_AGENTIC_STORAGE_AZURE_CONTAINER").Value)
			assertSecretEnv(t, container, "SONAR_AGENTIC_STORAGE_AZURE_CONNECTION_STRING", chart.fullnamePrefix()+vortexFullnameSuffix)
			assert.Nil(t, findEnvByName(container, "SONAR_AGENTIC_STORAGE_ACCESS_KEY"), "S3 keys are not wired for AZURE")
			assert.Nil(t, findEnvByName(container, "SONAR_AGENTIC_STORAGE_GCS_PROJECT_ID"))

			secret := renderStorageSecret(t, chart, vortexEnabledFixture, vortexSecretTemplate, setValues)
			assert.Equal(t, devStorageConnectionString, string(secret.Data["SONAR_AGENTIC_STORAGE_AZURE_CONNECTION_STRING"]))
			assert.NotContains(t, secret.Data, "SONAR_AGENTIC_STORAGE_ACCESS_KEY")
		})
	}
}

func TestVortexGCSStorage(t *testing.T) {
	setValues := map[string]string{
		vortexStorageTypeKey:                         "GCS",
		"vortexAnalysis.storage.gcs.projectId":       gcsProjectID,
		"vortexAnalysis.storage.gcs.credentialsJson": gcsCredentialsJSON,
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment, err := renderVortexDeploymentFromFixture(t, chart, setValues)
			require.NoError(t, err)
			container := deployment.Spec.Template.Spec.Containers[0]

			assert.Equal(t, gcsProjectID, findEnvByName(container, "SONAR_AGENTIC_STORAGE_GCS_PROJECT_ID").Value)
			assertSecretEnv(t, container, "SONAR_AGENTIC_STORAGE_GCS_CREDENTIALS_JSON", chart.fullnamePrefix()+vortexFullnameSuffix)

			secret := renderStorageSecret(t, chart, vortexEnabledFixture, vortexSecretTemplate, setValues)
			assert.Equal(t, gcsCredentialsJSON, string(secret.Data["SONAR_AGENTIC_STORAGE_GCS_CREDENTIALS_JSON"]))
		})
	}
}

// With no credentials JSON the env var must be absent, so the client falls back to Application
// Default Credentials (Workload Identity).
func TestVortexGCSWithoutCredentialsUsesApplicationDefaults(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment, err := renderVortexDeploymentFromFixture(t, chart, map[string]string{vortexStorageTypeKey: "GCS"})
			require.NoError(t, err)
			container := deployment.Spec.Template.Spec.Containers[0]
			assert.Nil(t, findEnvByName(container, "SONAR_AGENTIC_STORAGE_GCS_CREDENTIALS_JSON"))
		})
	}
}

func TestAgentOrchestratorAzureStorage(t *testing.T) {
	setValues := map[string]string{
		orchestratorStorageTypeKey:                  "AZURE",
		orchestratorStorageAzureContainerKey:        agentJobsContainer,
		orchestratorStorageAzureConnectionStringKey: devStorageConnectionString,
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := renderAgentOrchestrator(t, chart, setValues).Spec.Template.Spec.Containers[0]

			assert.Equal(t, "AZURE", findEnvByName(container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_TYPE").Value)
			assert.Equal(t, agentJobsContainer, findEnvByName(container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_AZURE_CONTAINER").Value)
			assertSecretEnv(t, container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_AZURE_CONNECTION_STRING", chart.fullnamePrefix()+"-agent-orchestrator")
			assert.Nil(t, findEnvByName(container, "AGENTIC_STORAGE_ACCESS_KEY"), "S3 keys are not wired for AZURE")

			secret := renderStorageSecret(t, chart, "agent-orchestrator-enabled.yaml", agentOrchestratorSecretTemplate, setValues)
			assert.Equal(t, devStorageConnectionString, string(secret.Data["SONAR_AGENTIC_ORCHESTRATOR_STORAGE_AZURE_CONNECTION_STRING"]))
		})
	}
}

// An existingSecret supplies the Azure connection string under its long env var name, and the
// chart renders no Secret of its own for it.
func TestAgentOrchestratorAzureStorageExistingSecret(t *testing.T) {
	setValues := map[string]string{
		orchestratorStorageTypeKey:           "AZURE",
		orchestratorStorageAzureContainerKey: agentJobsContainer,
		orchestratorStorageExistingSecretKey: "my-azure-secret",
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := renderAgentOrchestrator(t, chart, setValues).Spec.Template.Spec.Containers[0]
			assertSecretEnv(t, container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_AZURE_CONNECTION_STRING", "my-azure-secret")
			assert.Nil(t, findEnvByName(container, "AGENTIC_STORAGE_ACCESS_KEY"))

			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/agent-orchestrator-enabled.yaml"},
				SetValues:   setValues,
			}
			_, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{agentOrchestratorSecretTemplate})
			require.Error(t, err, noChartManagedSecretMsg)
		})
	}
}

func TestAgentOrchestratorGCSStorage(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			t.Run("service account key", func(t *testing.T) {
				setValues := map[string]string{
					orchestratorStorageTypeKey:                      "GCS",
					orchestratorStorageBucketKey:                    agentJobsContainer,
					"agentOrchestrator.storage.gcs.projectId":       gcsProjectID,
					"agentOrchestrator.storage.gcs.credentialsJson": gcsCredentialsJSON,
				}
				container := renderAgentOrchestrator(t, chart, setValues).Spec.Template.Spec.Containers[0]
				assert.Equal(t, gcsProjectID, findEnvByName(container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_PROJECT_ID").Value)
				assertSecretEnv(t, container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_CREDENTIALS_JSON", chart.fullnamePrefix()+"-agent-orchestrator")

				secret := renderStorageSecret(t, chart, "agent-orchestrator-enabled.yaml", agentOrchestratorSecretTemplate, setValues)
				assert.Equal(t, gcsCredentialsJSON, string(secret.Data["SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_CREDENTIALS_JSON"]))
			})
			t.Run("application default credentials", func(t *testing.T) {
				container := renderAgentOrchestrator(t, chart, map[string]string{
					orchestratorStorageTypeKey: "GCS",
				}).Spec.Template.Spec.Containers[0]
				assert.Nil(t, findEnvByName(container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_CREDENTIALS_JSON"))
			})
		})
	}
}

// The Azure and GCS env vars are scoped to their own type, so an S3 install renders none of them.
func TestAgentStorageAzureGCSEnvAbsentForS3(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			orchestrator := renderAgentOrchestrator(t, chart, nil).Spec.Template.Spec.Containers[0]
			for _, name := range []string{
				"SONAR_AGENTIC_ORCHESTRATOR_STORAGE_AZURE_CONTAINER",
				"SONAR_AGENTIC_ORCHESTRATOR_STORAGE_AZURE_CONNECTION_STRING",
				"SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_PROJECT_ID",
				"SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_CREDENTIALS_JSON",
			} {
				assert.Nil(t, findEnvByName(orchestrator, name), name)
			}
			vortex, err := renderVortexDeploymentFromFixture(t, chart, nil)
			require.NoError(t, err)
			for _, name := range []string{
				"SONAR_AGENTIC_STORAGE_AZURE_CONTAINER",
				"SONAR_AGENTIC_STORAGE_AZURE_CONNECTION_STRING",
				"SONAR_AGENTIC_STORAGE_GCS_PROJECT_ID",
				"SONAR_AGENTIC_STORAGE_GCS_CREDENTIALS_JSON",
			} {
				assert.Nil(t, findEnvByName(vortex.Spec.Template.Spec.Containers[0], name), name)
			}
		})
	}
}

// Azure addresses its container, so an empty bucket is fine but an empty container is not.
func TestAgentOrchestratorAzureRequiresContainerNotBucket(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			_, err := renderAgentOrchestratorDeployment(t, chart, map[string]string{
				orchestratorStorageTypeKey:                  "AZURE",
				orchestratorStorageBucketKey:                "",
				orchestratorStorageAzureContainerKey:        agentJobsContainer,
				orchestratorStorageAzureConnectionStringKey: "cs",
			})
			require.NoError(t, err)

			_, err = renderAgentOrchestratorDeployment(t, chart, map[string]string{
				orchestratorStorageTypeKey:                  "AZURE",
				orchestratorStorageAzureContainerKey:        "",
				orchestratorStorageAzureConnectionStringKey: "cs",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "agentOrchestrator.storage.azure.container is not set")
		})
	}
}

func TestVortexAzureRequiresContainer(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			_, err := renderVortexDeploymentFromFixture(t, chart, map[string]string{
				vortexStorageTypeKey:                  "AZURE",
				vortexStorageAzureContainerKey:        "",
				vortexStorageAzureConnectionStringKey: "cs",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "vortexAnalysis.storage.azure.container is not set")
		})
	}
}

// AZURE has no credential-less fallback (managed identity is unsupported), so it needs either an
// inline connection string or an existingSecret.
func TestAzureRequiresConnectionStringOrExistingSecret(t *testing.T) {
	cases := map[string]struct {
		prefix string
		base   map[string]string
		render func(*testing.T, agentChart, map[string]string) error
	}{
		"vortex": {
			prefix: "vortexAnalysis.storage",
			base: map[string]string{
				vortexStorageTypeKey:           "AZURE",
				vortexStorageAzureContainerKey: "ctx",
			},
			render: func(t *testing.T, chart agentChart, setValues map[string]string) error {
				_, err := renderVortexDeploymentFromFixture(t, chart, setValues)
				return err
			},
		},
		"orchestrator": {
			prefix: "agentOrchestrator.storage",
			base: map[string]string{
				orchestratorStorageTypeKey:           "AZURE",
				orchestratorStorageAzureContainerKey: "jobs",
			},
			render: func(t *testing.T, chart agentChart, setValues map[string]string) error {
				_, err := renderAgentOrchestratorDeployment(t, chart, setValues)
				return err
			},
		},
	}
	for _, chart := range agentCharts {
		for name, tc := range cases {
			t.Run(chart.name+"/"+name, func(t *testing.T) {
				err := tc.render(t, chart, tc.base)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "neither "+tc.prefix+".azure.connectionString nor "+tc.prefix+".existingSecret is set")

				for _, key := range []string{tc.prefix + ".azure.connectionString", tc.prefix + ".existingSecret"} {
					setValues := map[string]string{key: "value"}
					for k, v := range tc.base {
						setValues[k] = v
					}
					require.NoError(t, tc.render(t, chart, setValues), key)
				}
			})
		}
	}
}

// With an existingSecret the Vortex env vars point at it and the chart renders no Secret of its own.
func TestVortexExistingSecretForAzureAndGCS(t *testing.T) {
	cases := map[string]struct {
		setValues map[string]string
		envName   string
	}{
		"AZURE": {
			setValues: map[string]string{
				vortexStorageTypeKey:           "AZURE",
				vortexStorageAzureContainerKey: "ctx",
			},
			envName: "SONAR_AGENTIC_STORAGE_AZURE_CONNECTION_STRING",
		},
		"GCS": {
			setValues: map[string]string{vortexStorageTypeKey: "GCS"},
			envName:   "SONAR_AGENTIC_STORAGE_GCS_CREDENTIALS_JSON",
		},
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for name, tc := range cases {
				t.Run(name, func(t *testing.T) {
					tc.setValues["vortexAnalysis.storage.existingSecret"] = mySecretName
					deployment, err := renderVortexDeploymentFromFixture(t, chart, tc.setValues)
					require.NoError(t, err)
					assertSecretEnv(t, deployment.Spec.Template.Spec.Containers[0], tc.envName, mySecretName)

					opts := &helm.Options{
						Logger:      logger.Discard,
						ValuesFiles: []string{chart.valuesDir + "/vortex-enabled.yaml"},
						SetValues:   tc.setValues,
					}
					_, err = helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexSecretTemplate})
					require.Error(t, err, noChartManagedSecretMsg)
				})
			}
		})
	}
}

func TestAgentOrchestratorGCSExistingSecret(t *testing.T) {
	setValues := map[string]string{
		orchestratorStorageTypeKey:           "GCS",
		orchestratorStorageBucketKey:         agentJobsContainer,
		orchestratorStorageExistingSecretKey: "my-gcs-secret",
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			container := renderAgentOrchestrator(t, chart, setValues).Spec.Template.Spec.Containers[0]
			assertSecretEnv(t, container, "SONAR_AGENTIC_ORCHESTRATOR_STORAGE_GCS_CREDENTIALS_JSON", "my-gcs-secret")

			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/agent-orchestrator-enabled.yaml"},
				SetValues:   setValues,
			}
			_, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{agentOrchestratorSecretTemplate})
			require.Error(t, err, noChartManagedSecretMsg)
		})
	}
}

func TestAgentOrchestratorGCSStillRequiresBucket(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			_, err := renderAgentOrchestratorDeployment(t, chart, map[string]string{
				orchestratorStorageTypeKey:   "GCS",
				orchestratorStorageBucketKey: "",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "agentOrchestrator.storage.bucket is not set")
		})
	}
}

// S3 keys are only injected for S3, even when an existingSecret is set.
func TestFilesystemAndNFSWithExistingSecretInjectNoS3Keys(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for _, storageType := range []string{"FILESYSTEM", "NFS"} {
				t.Run(storageType, func(t *testing.T) {
					vortex, err := renderVortexDeploymentFromFixture(t, chart, map[string]string{
						vortexStorageTypeKey:                        storageType,
						"vortexAnalysis.storage.filesystem.baseDir": "/data",
						"vortexAnalysis.storage.existingSecret":     mySecretName,
					})
					require.NoError(t, err)
					for _, name := range []string{"SONAR_AGENTIC_STORAGE_ACCESS_KEY", "SONAR_AGENTIC_STORAGE_SECRET_KEY"} {
						assert.Nil(t, findEnvByName(vortex.Spec.Template.Spec.Containers[0], name), name)
					}

					orchestrator, err := renderAgentOrchestratorDeployment(t, chart, map[string]string{
						orchestratorStorageTypeKey:                     storageType,
						"agentOrchestrator.storage.filesystem.baseDir": "/data",
						orchestratorStorageExistingSecretKey:           mySecretName,
					})
					require.NoError(t, err)
					for _, name := range []string{"AGENTIC_STORAGE_ACCESS_KEY", "AGENTIC_STORAGE_SECRET_KEY"} {
						assert.Nil(t, findEnvByName(orchestrator.Spec.Template.Spec.Containers[0], name), name)
					}
				})
			}
		})
	}
}
