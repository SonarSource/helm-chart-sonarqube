package tests

import (
	"strings"
	"testing"

	"github.com/gruntwork-io/terratest/modules/helm"
	"github.com/gruntwork-io/terratest/modules/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
)

// Vortex has no shared queue like the agent runtimes' orchestrator - each replica only knows its
// own peak concurrency, so the ScaledObject aggregates across replicas itself (SONAR-32198). These
// tests reuse the scaledObject struct and vortexDeployment/renderVortex helpers from
// agent_autoscaling_test.go and vortex_test.go.

const (
	vortexAutoscalingEnabledKey       = "vortexAnalysis.autoscaling.enabled"
	vortexStrategyTypeKey             = "vortexAnalysis.strategy.type"
	agentKedaAssumeInstalledKey       = "agentKeda.assumeInstalled"
	vortexMinReplicasKey              = "vortexAnalysis.autoscaling.minReplicas"
	vortexPollingIntervalKey          = "vortexAnalysis.autoscaling.pollingInterval"
	vortexTargetConcurrentRequestsKey = "vortexAnalysis.autoscaling.targetConcurrentRequests"
	vortexAggregateAcrossReplicasKey  = "vortexAnalysis.autoscaling.aggregateAcrossReplicas"
	vortexWindowSecondsKey            = "vortexAnalysis.autoscaling.windowSeconds"

	vortexEnabledFixture      = "vortex-enabled.yaml"
	vortexAutoscalingFixture  = "vortex-autoscaling.yaml"
	vortexScaledObjectFixture = "vortex-scaledobject.yaml"
	vortexTemplatePath        = "templates/vortex.yaml"
)

func renderVortexScaledObject(t *testing.T, chart agentChart, setValues map[string]string) (scaledObject, error) {
	t.Helper()
	base := map[string]string{
		vortexAutoscalingEnabledKey: "true",
		vortexStrategyTypeKey:       "RollingUpdate",
		agentKedaAssumeInstalledKey: "true",
	}
	for k, v := range setValues {
		base[k] = v
	}
	opts := &helm.Options{
		Logger:      logger.Discard,
		ValuesFiles: []string{chart.valuesDir + "/" + vortexEnabledFixture},
		SetValues:   base,
	}
	output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{"templates/vortex-scaledobject.yaml"})
	if err != nil {
		return scaledObject{}, err
	}
	var so scaledObject
	helm.UnmarshalK8SYaml(t, output, &so)
	return so, nil
}

func renderVortexDeploymentWithValues(t *testing.T, chart agentChart, setValues map[string]string, extraArgs ...string) (appsv1.Deployment, error) {
	return renderDeployment(t, chart, vortexAutoscalingFixture, vortexTemplatePath, setValues, extraArgs...)
}

func TestVortexScaledObjectNotRenderedByDefault(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			assertTemplateNotRendered(t, chart, vortexEnabledFixture, nil, vortexScaledObjectFixture)
		})
	}
}

func TestVortexScaledObjectNotRenderedWhenVortexDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			assertTemplateNotRendered(t, chart, "vortex-disabled.yaml", map[string]string{
				vortexAutoscalingEnabledKey: "true",
				agentKedaAssumeInstalledKey: "true",
			}, vortexScaledObjectFixture)
		})
	}
}

func TestVortexScaledObjectNotRenderedWhenAutoscalingDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			assertTemplateNotRendered(t, chart, vortexAutoscalingFixture,
				map[string]string{vortexAutoscalingEnabledKey: "false"}, vortexScaledObjectFixture)
		})
	}
}

func TestVortexScaledObjectRendersWhenEnabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, chart, map[string]string{
				vortexMinReplicasKey:                                       "3",
				"vortexAnalysis.autoscaling.maxReplicas":                   "7",
				vortexPollingIntervalKey:                                   "20",
				"vortexAnalysis.autoscaling.scaleDownStabilizationSeconds": "1200",
				vortexTargetConcurrentRequestsKey:                          "12",
			})
			require.NoError(t, err)

			expectedName := chart.fullnamePrefix() + vortexFullnameSuffix
			assert.Equal(t, expectedName, so.Metadata.Name)
			assert.Equal(t, expectedName, so.Spec.ScaleTargetRef.Name)
			assert.Equal(t, expectedName, so.Spec.Advanced.HorizontalPodAutoscalerConfig.Name)
			assert.EqualValues(t, 3, so.Spec.MinReplicaCount)
			assert.EqualValues(t, 7, so.Spec.MaxReplicaCount)
			assert.EqualValues(t, 20, so.Spec.PollingInterval)
			assert.EqualValues(t, 1200, so.Spec.Advanced.HorizontalPodAutoscalerConfig.Behavior.ScaleDown.StabilizationWindowSeconds)

			// A total scrape failure must hold the current count (floored at minReplicaCount),
			// not jump to the ceiling - currentReplicasIfHigher never scales down because of it.
			require.NotNil(t, so.Spec.Fallback)
			assert.EqualValues(t, 3, so.Spec.Fallback.FailureThreshold)
			assert.Equal(t, "currentReplicasIfHigher", so.Spec.Fallback.Behavior)
			assert.Equal(t, so.Spec.MinReplicaCount, so.Spec.Fallback.Replicas)

			require.Len(t, so.Spec.Triggers, 1)
			trigger := so.Spec.Triggers[0]
			assert.Equal(t, "metrics-api", trigger.Type)
			// Pinned explicitly rather than left to the metrics-api scaler's own default - the
			// sum-vs-target arithmetic in TestVortexScaledObjectAggregatesAcrossReplicasByDefault
			// rests entirely on it.
			assert.Equal(t, "AverageValue", trigger.MetricType)
			assert.Equal(t, "value", trigger.Metadata["valueLocation"])
			assert.Equal(t, "12", trigger.Metadata["targetValue"])
			// Unauthenticated by design, matching the agent runtimes' own orchestrator trigger.
			assert.Nil(t, trigger.AuthenticationRef)
		})
	}
}

// targetConcurrentRequests accepts a fraction (e.g. 1.5) to fine-tune the scale-out threshold in
// smaller steps than a whole request - KEDA's metrics-api scaler itself parses targetValue as a
// float. SetValues renders through helm --set, which keeps a value like "1.5" as a string (its
// own type inference only recognises integers); the schema must accept that string form too, or
// this is the one input path that actually matters to a customer that stays broken.
func TestVortexScaledObjectAcceptsFractionalTargetConcurrentRequests(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, chart, map[string]string{
				vortexTargetConcurrentRequestsKey: "1.5",
			})
			require.NoError(t, err)

			require.Len(t, so.Spec.Triggers, 1)
			assert.Equal(t, "1.5", so.Spec.Triggers[0].Metadata["targetValue"])
		})
	}
}

// The string branch has to be pattern-constrained, not just typed: Go's strconv.ParseFloat (what
// sprig's float64 uses under the hood) happily parses "NaN"/"Inf" into real non-numeric floats,
// and lt NaN 1.0 / lt +Inf 1.0 are both false - so validation.yaml's >= 1 guard would silently let
// them through, and the chart would render a nonsense targetValue on the KEDA trigger. Catching
// this at the schema, before validation.yaml ever runs, is what actually prevents that.
func TestVortexScaledObjectRejectsNonNumericTargetConcurrentRequests(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			// "1,5" (a plausible European decimal typo) is deliberately not exercised here:
			// helm --set treats a bare comma as a key=value separator and fails to parse the
			// flag itself before the value ever reaches this chart's schema.
			for _, bad := range []string{"NaN", "Inf", "abc"} {
				t.Run(bad, func(t *testing.T) {
					_, err := renderVortexScaledObject(t, chart, map[string]string{
						vortexTargetConcurrentRequestsKey: bad,
					})
					require.Error(t, err)
					assert.Contains(t, err.Error(), "don't meet the specifications")
				})
			}
		})
	}
}

// KEDA defaults the underlying HPA's name to "keda-hpa-<scaledobject name>" - that 9-char prefix
// can push the *HPA's* name past the 63-char Kubernetes name limit even when the ScaledObject's
// own (already-truncated-to-63) name fits, and KEDA's admission webhook rejects the ScaledObject
// outright when that happens. horizontalPodAutoscalerConfig.name must be pinned to the
// ScaledObject's own name so no extra prefix is ever added - mirrors
// TestAgentRuntimeScaledObjectHPANameStaysWithinLimit.
func TestVortexScaledObjectHPANameStaysWithinLimit(t *testing.T) {
	const longRelease = "a-very-long-release-name-for-hpa-boundary-test"
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, agentChart{
				name:      chart.name,
				path:      chart.path,
				release:   longRelease,
				valuesDir: chart.valuesDir,
			}, nil)
			require.NoError(t, err)

			assert.LessOrEqual(t, len(so.Spec.Advanced.HorizontalPodAutoscalerConfig.Name), 63)
			assert.Equal(t, so.Metadata.Name, so.Spec.Advanced.HorizontalPodAutoscalerConfig.Name)
		})
	}
}

// The URL must be a Kubernetes-DNS FQDN, not the short Service name sonarqube.vortex.url builds
// elsewhere: KEDA parses the host as <service>.<namespace> to list the Service's EndpointSlices,
// and rejects a bare short name outright.
func TestVortexScaledObjectTriggerURLIsFQDN(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, chart, nil)
			require.NoError(t, err)

			require.Len(t, so.Spec.Triggers, 1)
			url := so.Spec.Triggers[0].Metadata["url"]
			expectedHost := chart.fullnamePrefix() + vortexFullnameSuffix + ".default.svc.cluster.local"
			// The chart deliberately wires KEDA's scrape over plain HTTP: the target is an
			// in-cluster Service FQDN, never reachable from outside the cluster network.
			assert.Equal(t, "http://"+expectedHost+":8080/metrics/max-concurrent-requests", url) // NOSONAR
		})
	}
}

// The port in the URL is matched against the pod's target port, not just any port on the Service -
// a mismatch makes KEDA silently fall back to inferring the port from the scheme (80 for http)
// instead of erroring. vortexAnalysis.port drives both the Service port and the containerPort, so a custom
// value must still produce a URL KEDA can resolve to the right pod port.
func TestVortexScaledObjectTriggerURLTracksCustomPort(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, chart, map[string]string{"vortexAnalysis.port": "9090"})
			require.NoError(t, err)

			require.Len(t, so.Spec.Triggers, 1)
			url := so.Spec.Triggers[0].Metadata["url"]
			expectedHost := chart.fullnamePrefix() + vortexFullnameSuffix + ".default.svc.cluster.local"
			// Same in-cluster-only target as TestVortexScaledObjectTriggerURLIsFQDN above.
			assert.Equal(t, "http://"+expectedHost+":9090/metrics/max-concurrent-requests", url) // NOSONAR
		})
	}
}

// A custom metricPath must be reflected verbatim - the endpoint's final path isn't settled yet
// upstream (SONAR-32198 plan Q6), so this has to stay a values knob.
func TestVortexScaledObjectTriggerURLTracksCustomMetricPath(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, chart, map[string]string{"vortexAnalysis.autoscaling.metricPath": "/metrics-api"})
			require.NoError(t, err)

			require.Len(t, so.Spec.Triggers, 1)
			assert.True(t, strings.HasSuffix(so.Spec.Triggers[0].Metadata["url"], "/metrics-api"))
		})
	}
}

// aggregationType must be "sum", not the metrics-api scaler's own "average" default: KEDA's
// metricType defaults to AverageValue, so the HPA computes ceil(metric/targetValue) - an averaged
// metric would cap the whole fleet at ceil(mean/target) regardless of replica count.
func TestVortexScaledObjectAggregatesAcrossReplicasByDefault(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			so, err := renderVortexScaledObject(t, chart, nil)
			require.NoError(t, err)

			require.Len(t, so.Spec.Triggers, 1)
			trigger := so.Spec.Triggers[0]
			assert.Equal(t, "true", trigger.Metadata["aggregateFromKubeServiceEndpoints"])
			assert.Equal(t, "sum", trigger.Metadata["aggregationType"])
		})
	}
}

// aggregateAcrossReplicas=false is the escape hatch for a pre-existing cluster-wide KEDA older
// than 2.20.0 (a version this chart has no way to detect) - both keys must then be omitted rather
// than sent with a value the scaler might reject or ignore. spec.fallback must be omitted too:
// KEDA versions predating 2.20 may also predate 2.17, where fallback.behavior is silently pruned
// by the CRD and the fallback degrades to a static replicas: 1 - actively forcing the fleet down
// on a scrape failure instead of freezing it, which is the opposite of what fallback is for.
func TestVortexScaledObjectAggregationOptOut(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			// minReplicas must be pinned to 1 alongside the opt-out: validation now requires
			// exactly 1 (not just the default minReplicas: 3) whenever aggregation is disabled.
			so, err := renderVortexScaledObject(t, chart, map[string]string{
				vortexAggregateAcrossReplicasKey: "false",
				vortexMinReplicasKey:             "1",
			})
			require.NoError(t, err)

			require.Len(t, so.Spec.Triggers, 1)
			trigger := so.Spec.Triggers[0]
			_, hasAggregate := trigger.Metadata["aggregateFromKubeServiceEndpoints"]
			_, hasType := trigger.Metadata["aggregationType"]
			assert.False(t, hasAggregate, "aggregateFromKubeServiceEndpoints must be omitted, not sent as \"false\"")
			assert.False(t, hasType)

			assert.Nil(t, so.Spec.Fallback, "fallback must be omitted on the opt-out path, not rendered with a behavior a pre-2.17 KEDA would silently prune")
		})
	}
}

// Once the ScaledObject owns replicas, a fresh install still gets a sane initial count
// (Release.IsInstall is true by default under `helm template`), but a later `helm upgrade` must
// not fight it - same pattern as the agent runtimes and orchestrator.
func TestVortexReplicasOmittedOnUpgradeWhenAutoscalingEnabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			assertReplicasOmittedOnUpgrade(t, func(extraArgs ...string) (appsv1.Deployment, error) {
				return renderVortexDeploymentWithValues(t, chart, nil, extraArgs...)
			})
		})
	}
}

// manageReplicas=false is the GitOps escape hatch: Release.IsInstall is always true under `helm
// template` (Argo CD, Flux, --dry-run=client), so without it those consumers would always hit the
// "fresh install" branch above and keep resetting replicas on every sync.
func TestVortexReplicasSuppressedByManageReplicasFalse(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			assertReplicasOmittedWhenManageReplicasFalse(t, func() (appsv1.Deployment, error) {
				return renderVortexDeploymentWithValues(t, chart, map[string]string{
					"vortexAnalysis.autoscaling.manageReplicas": "false",
				})
			})
		})
	}
}

// manageReplicas must only gate the autoscaling-enabled branch, not suppress replicas whenever a
// shared values layer sets it false regardless of autoscaling.enabled.
func TestVortexReplicasRenderedWhenAutoscalingDisabledEvenIfManageReplicasFalse(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			assertReplicasRenderedWhenAutoscalingDisabled(t, func() (appsv1.Deployment, error) {
				return renderVortexDeploymentWithValues(t, chart, map[string]string{
					vortexAutoscalingEnabledKey:                 "false",
					"vortexAnalysis.autoscaling.manageReplicas": "false",
				})
			})
		})
	}
}

// The sliding window Vortex reports its peak concurrency over is wired only when autoscaling is
// enabled (windowSeconds defaults to a non-empty 30, so gating on it alone would pin every Vortex
// pod to this env var); a blank windowSeconds leaves the image's own default, and a user-supplied
// vortexAnalysis.env entry of the same name still wins - matching every other auto-generated env var here.
func TestVortexMetricsWindowEnvVar(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			t.Run("present when autoscaling enabled", func(t *testing.T) {
				deployment := vortexDeployment(t, chart, vortexAutoscalingFixture)
				env := vortexContainerEnv(deployment.Spec.Template.Spec.Containers[0])
				window, ok := env["METRICS_CONCURRENT_REQUESTS_WINDOW_SECONDS"]
				require.True(t, ok, "windowSeconds defaults to 30, so the env var must be set once autoscaling is on")
				assert.Equal(t, "30", window.Value)
			})

			// The var is gated on autoscaling.enabled, not just windowSeconds: the latter
			// defaults to a non-empty 30, so gating on it alone would pin every Vortex pod to
			// this env var even on an install that never opts into autoscaling.
			t.Run("absent when autoscaling disabled", func(t *testing.T) {
				deployment := vortexDeployment(t, chart, vortexEnabledFixture)
				_, ok := vortexContainerEnv(deployment.Spec.Template.Spec.Containers[0])["METRICS_CONCURRENT_REQUESTS_WINDOW_SECONDS"]
				assert.False(t, ok, "vortex-enabled.yaml has autoscaling disabled by default")
			})

			t.Run("absent when blank", func(t *testing.T) {
				opts := &helm.Options{
					Logger:      logger.Discard,
					ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
					SetValues:   map[string]string{vortexWindowSecondsKey: ""},
				}
				output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
				require.NoError(t, err)
				var d appsv1.Deployment
				helm.UnmarshalK8SYaml(t, output, &d)
				_, ok := vortexContainerEnv(d.Spec.Template.Spec.Containers[0])["METRICS_CONCURRENT_REQUESTS_WINDOW_SECONDS"]
				assert.False(t, ok)
			})

			t.Run("overridable via vortexAnalysis.env", func(t *testing.T) {
				opts := &helm.Options{
					Logger:      logger.Discard,
					ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
					SetValues: map[string]string{
						"vortexAnalysis.env[0].name": "METRICS_CONCURRENT_REQUESTS_WINDOW_SECONDS",
					},
					// SetStrValues, not SetValues: an unquoted 45 renders as a YAML number, which
					// EnvVar.Value (a string) fails to unmarshal.
					SetStrValues: map[string]string{
						"vortexAnalysis.env[0].value": "45",
					},
				}
				output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
				require.NoError(t, err)
				var d appsv1.Deployment
				helm.UnmarshalK8SYaml(t, output, &d)
				container := d.Spec.Template.Spec.Containers[0]
				window, ok := vortexContainerEnv(container)["METRICS_CONCURRENT_REQUESTS_WINDOW_SECONDS"]
				require.True(t, ok)
				assert.Equal(t, "45", window.Value)
				assert.Equal(t, "METRICS_CONCURRENT_REQUESTS_WINDOW_SECONDS", container.Env[len(container.Env)-1].Name,
					"user-supplied env must come last so it overrides the auto-wired var")
			})
		})
	}
}

// terminationGracePeriodSeconds is unconditional hardening (protects any scale-down, not just an
// autoscaler-driven one), mirroring the agent runtimes' own rule.
func TestVortexTerminationGraceUnconditional(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			deployment := vortexDeployment(t, chart, vortexEnabledFixture)
			podSpec := deployment.Spec.Template.Spec
			require.NotNil(t, podSpec.TerminationGracePeriodSeconds)
			assert.EqualValues(t, 180, *podSpec.TerminationGracePeriodSeconds)

			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexEnabledFixture},
				SetValues:   map[string]string{"vortexAnalysis.terminationGracePeriodSeconds": "120"},
			}
			output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
			require.NoError(t, err)
			var overridden appsv1.Deployment
			helm.UnmarshalK8SYaml(t, output, &overridden)
			require.NotNil(t, overridden.Spec.Template.Spec.TerminationGracePeriodSeconds)
			assert.EqualValues(t, 120, *overridden.Spec.Template.Spec.TerminationGracePeriodSeconds)
		})
	}
}

// assertVortexAutoscalingRejected renders templates/vortex.yaml (which always renders when
// vortexAnalysis.enabled=true, regardless of whether these specific checks pass) with the given SetValues
// layered onto vortex-autoscaling.yaml, and asserts the render fails containing errSubstring.
func assertVortexAutoscalingRejected(t *testing.T, setValues map[string]string, errSubstring string) {
	t.Helper()
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
				SetValues:   setValues,
			}
			_, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
			require.Error(t, err)
			assert.Contains(t, err.Error(), errSubstring)
		})
	}
}

func TestVortexAutoscalingMinReplicasFloor(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexMinReplicasKey: "1"},
		"vortexAnalysis.autoscaling.minReplicas must be >= 2")
}

func TestVortexAutoscalingMaxReplicasBelowMinReplicas(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexMinReplicasKey: "4", "vortexAnalysis.autoscaling.maxReplicas": "3"},
		"vortexAnalysis.autoscaling.maxReplicas must be >= minReplicas")
}

// Without cross-replica aggregation, KEDA samples a single random pod through the Service, so
// the sum-vs-target arithmetic is only valid for exactly one replica - the normal >= 2 floor would
// otherwise make that documented fallback impossible to configure at all.
func TestVortexAutoscalingMinReplicasFloorRelaxedWhenAggregationDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
				SetValues: map[string]string{
					vortexAggregateAcrossReplicasKey: "false",
					vortexMinReplicasKey:             "1",
				},
			}
			_, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
			require.NoError(t, err)
		})
	}

	// The default (aggregateAcrossReplicas: true) still enforces the >= 2 floor.
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexMinReplicasKey: "1"},
		"vortexAnalysis.autoscaling.minReplicas must be >= 2")
}

// Unlike the >= 2 floor above, aggregateAcrossReplicas=false must be an equality, not just a
// relaxed floor: KEDA's single-random-replica probe is only an accurate fleet-wide estimate when
// there is exactly one replica - a minReplicas above 1 would silently scale off that one sample.
func TestVortexAutoscalingMinReplicasMustBeExactlyOneWhenAggregationDisabled(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexAggregateAcrossReplicasKey: "false", vortexMinReplicasKey: "3"},
		"vortexAnalysis.autoscaling.aggregateAcrossReplicas is false, which requires vortexAnalysis.autoscaling.minReplicas to be exactly 1")
}

// The KEDA CRD guard: enabling autoscaling without the KEDA CRDs present (and no explicit
// agentKeda.assumeInstalled override) fails; --api-versions simulates the CRD being registered on
// a real cluster (Capabilities.APIVersions is otherwise empty under `helm template`). The fixture
// itself sets assumeInstalled: true, so it's reset to null here (not false, which the chart reads
// as a real "assume absent" override that --api-versions can never outweigh) to exercise the
// actual auto-detection path.
func TestVortexAutoscalingRequiresKedaCRDOrOverride(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
				SetValues:   map[string]string{agentKedaAssumeInstalledKey: "null"},
			}
			assertAutoscalingRequiresKedaCRDOrOverride(t, opts, chart, vortexTemplatePath,
				"vortexAnalysis.autoscaling.enabled is true but the KEDA CRDs")
		})
	}
}

// A sub-1 value must still be rejected once it's a string (helm --set's own type inference, or
// the schema's own ["number", "string"] union above), not just once it's a number - the >= 1
// floor is enforced by validation.yaml's float64 cast, not the schema's numeric "minimum" keyword,
// which JSON Schema does not apply to a string-typed instance.
func TestVortexAutoscalingTargetConcurrentRequestsBelowOneRejected(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexTargetConcurrentRequestsKey: "0.5"},
		"vortexAnalysis.autoscaling.targetConcurrentRequests must be >= 1")
}

func TestVortexAutoscalingPollingIntervalMustNotExceedWindow(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexPollingIntervalKey: "60", vortexWindowSecondsKey: "30"},
		"vortexAnalysis.autoscaling.pollingInterval must be <= vortexAnalysis.autoscaling.windowSeconds")
}

// windowSeconds blank means "leave the image's own default", which this chart can't compare
// against - so the check must not fire when it's unset, however large pollingInterval is.
func TestVortexAutoscalingPollingIntervalCheckSkippedWhenWindowBlank(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
				SetValues: map[string]string{
					vortexPollingIntervalKey: "9999",
					vortexWindowSecondsKey:   "",
				},
			}
			_, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
			require.NoError(t, err)
		})
	}
}

func TestVortexAutoscalingMetricPathMustBeAbsolute(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{"vortexAnalysis.autoscaling.metricPath": "relative-path"},
		`vortexAnalysis.autoscaling.metricPath must start with "/"`)
}

// Recreate with N replicas takes the whole Vortex fleet down on every rollout, which is actively
// at odds with autoscaling - fail rather than silently switching the operator's strategy for them.
func TestVortexAutoscalingRejectsRecreateStrategy(t *testing.T) {
	assertVortexAutoscalingRejected(t,
		map[string]string{vortexStrategyTypeKey: "Recreate"},
		`vortexAnalysis.strategy.type is "Recreate"`)
}

// Recreate is no longer the shipped default, but it must still render fine as an explicit
// override whenever autoscaling itself is off - the rejection above must only fire when both
// conditions hold together.
func TestVortexRecreateStrategyAllowedWhenAutoscalingDisabled(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexEnabledFixture},
				SetValues:   map[string]string{vortexStrategyTypeKey: "Recreate"},
			}
			output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
			require.NoError(t, err)

			var deployment appsv1.Deployment
			helm.UnmarshalK8SYaml(t, output, &deployment)
			assert.Equal(t, appsv1.RecreateDeploymentStrategyType, deployment.Spec.Strategy.Type)
		})
	}
}

// vortex.yaml itself tolerates an absent strategy ({{- with $vortex.strategy }}, falling back to
// Kubernetes' own RollingUpdate default), so vortexAnalysis.strategy: null is a supported input. The
// Recreate check must read strategy.type nil-safely rather than panicking on that nil.
func TestVortexAutoscalingAllowsNilStrategy(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			opts := &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
				SetValues:   map[string]string{"vortexAnalysis.strategy": "null"},
			}
			_, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{vortexTemplatePath})
			require.NoError(t, err)
		})
	}
}

// Both charts share byte-identical vortex.yaml/vortex-scaledobject.yaml templates, so identical
// values must render an identical ScaledObject - a parity guard against the two charts drifting.
func TestVortexScaledObjectIdenticalAcrossCharts(t *testing.T) {
	var rendered []scaledObject
	for _, chart := range agentCharts {
		opts := &helm.Options{
			Logger:      logger.Discard,
			ValuesFiles: []string{chart.valuesDir + "/" + vortexAutoscalingFixture},
			SetValues:   map[string]string{vortexMinReplicasKey: "2"},
		}
		output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{"templates/vortex-scaledobject.yaml"})
		require.NoError(t, err)
		var so scaledObject
		helm.UnmarshalK8SYaml(t, output, &so)
		rendered = append(rendered, so)
	}

	require.Len(t, rendered, 2)
	assert.Equal(t, rendered[0].Spec.MinReplicaCount, rendered[1].Spec.MinReplicaCount)
	assert.Equal(t, rendered[0].Spec.MaxReplicaCount, rendered[1].Spec.MaxReplicaCount)
	assert.Equal(t, rendered[0].Spec.PollingInterval, rendered[1].Spec.PollingInterval)
	require.Len(t, rendered[0].Spec.Triggers, 1)
	require.Len(t, rendered[1].Spec.Triggers, 1)
	assert.Equal(t, rendered[0].Spec.Triggers[0].Metadata["valueLocation"], rendered[1].Spec.Triggers[0].Metadata["valueLocation"])
	assert.Equal(t, rendered[0].Spec.Triggers[0].Metadata["targetValue"], rendered[1].Spec.Triggers[0].Metadata["targetValue"])
}
