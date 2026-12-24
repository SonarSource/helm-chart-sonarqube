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
	nodev1 "k8s.io/api/node/v1"
	rbacv1 "k8s.io/api/rbac/v1"
)

const gvisorInstallerSuffix = "-gvisor-installer"

const (
	gvisorTemplate             = "templates/gvisor.yaml"
	gvisorInstallerFixture     = "gvisor-installer.yaml"
	gvisorInstallerFixturePath = "/" + gvisorInstallerFixture

	kindConfigMap      = "kind: ConfigMap"
	kindRuntimeClass   = "kind: RuntimeClass"
	kindDaemonSet      = "kind: DaemonSet"
	kindServiceAccount = "kind: ServiceAccount"
	kindClusterRole    = "kind: ClusterRole"

	hostRootVolumeName = "host-root"

	installGvisorScriptKey = "install-gvisor.sh"
	runScriptKey           = "run.sh"

	gvisorInstallerRunscVersionKey = "gvisor.installer.runscVersion"
)

// renderGvisor renders only the gVisor template. Helm still executes validation.yaml during the
// render, so a validation `fail` surfaces here even though the gVisor template is the show-only
// target (used by the negative cases below).
func renderGvisor(t *testing.T, chart agentChart, fixture string) (string, error) {
	t.Helper()
	opts := &helm.Options{Logger: logger.Discard, ValuesFiles: []string{chart.valuesDir + "/" + fixture}}
	return helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{gvisorTemplate})
}

func splitGvisorDocs(manifest string) []string {
	var docs []string
	for _, doc := range strings.Split(manifest, "\n---") {
		if strings.TrimSpace(doc) != "" {
			docs = append(docs, doc)
		}
	}
	return docs
}

// gvisorInstallerScript renders the installer fixture and returns the named script from its ConfigMap.
func gvisorInstallerScript(t *testing.T, chart agentChart, key string) string {
	t.Helper()
	output, err := renderGvisor(t, chart, gvisorInstallerFixture)
	require.NoError(t, err)

	var configMap corev1.ConfigMap
	for _, doc := range splitGvisorDocs(output) {
		if strings.Contains(doc, kindConfigMap) {
			helm.UnmarshalK8SYaml(t, doc, &configMap)
		}
	}
	require.NotEmpty(t, configMap.Name)

	script, ok := configMap.Data[key]
	require.True(t, ok, "expected a %s key in the installer ConfigMap", key)
	return script
}

func gvisorDocKind(doc string) string {
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "kind:") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "kind:"))
		}
	}
	return ""
}

// The gvisor.enabled path always produces the RuntimeClass, wired to the values defaults.
func TestGvisorRuntimeClass(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, gvisorInstallerFixture)
			require.NoError(t, err)

			var runtimeClass nodev1.RuntimeClass
			for _, doc := range splitGvisorDocs(output) {
				if strings.Contains(doc, kindRuntimeClass) {
					helm.UnmarshalK8SYaml(t, doc, &runtimeClass)
				}
			}
			require.NotEmpty(t, runtimeClass.Name)
			assert.Equal(t, "gvisor", runtimeClass.Name)
			assert.Equal(t, "runsc", runtimeClass.Handler)
			require.NotNil(t, runtimeClass.Scheduling)
			assert.Equal(t, map[string]string{"gvisor.enabled": "true"}, runtimeClass.Scheduling.NodeSelector)
		})
	}
}

// gvisor.enabled/installer.enabled default to true but only take effect when at least one of
// hunterAgent.enabled / remediationAgent.enabled is also true (SONAR-31689) — an install with
// neither agent enabled must render nothing.
func TestGvisorDefaultRequiresAnAgent(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-default.yaml")
			require.Error(t, err, "gvisor.yaml must render nothing without hunterAgent/remediationAgent enabled")
			assert.Empty(t, strings.TrimSpace(output))
		})
	}
}

// With hunterAgent enabled, gVisor and its installer follow their own true defaults.
func TestGvisorFollowsHunterAgentByDefault(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-hunter-only.yaml")
			require.NoError(t, err)

			var runtimeClass nodev1.RuntimeClass
			for _, doc := range splitGvisorDocs(output) {
				if strings.Contains(doc, kindRuntimeClass) {
					helm.UnmarshalK8SYaml(t, doc, &runtimeClass)
				}
			}
			assert.Equal(t, "gvisor", runtimeClass.Name)
			assert.Equal(t, "runsc", runtimeClass.Handler)
			assert.Contains(t, output, kindDaemonSet)
			assert.Contains(t, output, kindServiceAccount)
			assert.Contains(t, output, kindClusterRole)
			assert.Contains(t, output, kindConfigMap)
		})
	}
}

// remediationAgent alone (no hunterAgent) must also bring gVisor up by default — the render
// condition is an OR across both agents, not hunter-specific (SONAR-31689).
func TestGvisorFollowsRemediationAgentByDefault(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-remediation-only.yaml")
			require.NoError(t, err)

			var runtimeClass nodev1.RuntimeClass
			for _, doc := range splitGvisorDocs(output) {
				if strings.Contains(doc, kindRuntimeClass) {
					helm.UnmarshalK8SYaml(t, doc, &runtimeClass)
				}
			}
			assert.Equal(t, "gvisor", runtimeClass.Name)
			assert.Equal(t, "runsc", runtimeClass.Handler)
			assert.Contains(t, output, kindDaemonSet)
			assert.Contains(t, output, kindServiceAccount)
			assert.Contains(t, output, kindClusterRole)
			assert.Contains(t, output, kindConfigMap)
		})
	}
}

// gvisor and installer both explicitly false, no agent enabled either: must render nothing.
func TestGvisorAllOffExplicit(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-all-off-explicit.yaml")
			require.Error(t, err)
			assert.Empty(t, strings.TrimSpace(output))
		})
	}
}

// hunterAgent being enabled has no bearing on gVisor's own toggle — an explicit
// gvisor.enabled=false still renders nothing at all.
func TestGvisorExplicitDisableOverridesAgent(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-disabled-hunter-enabled.yaml")
			require.Error(t, err)
			assert.Empty(t, strings.TrimSpace(output))
		})
	}
}

// The opt-out: explicitly setting enabled=false must render nothing at all, not just skip the
// installer.
func TestGvisorDisabledRendersNothing(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-disabled.yaml")
			require.Error(t, err, "gvisor.yaml must render nothing when gvisor.enabled is false")
			assert.Empty(t, strings.TrimSpace(output))
		})
	}
}

// gvisor.enabled WITHOUT installer.enabled must render only the RuntimeClass — the privileged,
// host-mutating installer resources are a deliberately separate trust tier gated on installer.enabled.
func TestGvisorRuntimeClassOnlyWithoutInstaller(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-enabled-no-installer.yaml")
			require.NoError(t, err)

			assert.Contains(t, output, kindRuntimeClass)
			assert.NotContains(t, output, kindServiceAccount)
			assert.NotContains(t, output, kindClusterRole)
			assert.NotContains(t, output, "kind: ClusterRoleBinding")
			assert.NotContains(t, output, kindConfigMap)
			assert.NotContains(t, output, kindDaemonSet)
		})
	}
}

// The installer only ever needs to get/patch its own Node to apply the readiness label — no broader
// cluster-scoped access — and every installer resource shares one fully-qualified name.
func TestGvisorInstallerRBAC(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, gvisorInstallerFixture)
			require.NoError(t, err)

			var serviceAccount corev1.ServiceAccount
			var clusterRole rbacv1.ClusterRole
			var clusterRoleBinding rbacv1.ClusterRoleBinding
			for _, doc := range splitGvisorDocs(output) {
				switch gvisorDocKind(doc) {
				case "ServiceAccount":
					helm.UnmarshalK8SYaml(t, doc, &serviceAccount)
				case "ClusterRole":
					helm.UnmarshalK8SYaml(t, doc, &clusterRole)
				case "ClusterRoleBinding":
					helm.UnmarshalK8SYaml(t, doc, &clusterRoleBinding)
				}
			}

			require.NotEmpty(t, serviceAccount.Name)
			assert.True(t, strings.HasSuffix(serviceAccount.Name, gvisorInstallerSuffix),
				"service account %q should end with %q", serviceAccount.Name, gvisorInstallerSuffix)

			require.NotEmpty(t, clusterRole.Name)
			assert.Equal(t, serviceAccount.Name, clusterRole.Name)
			require.Len(t, clusterRole.Rules, 1)
			assert.Equal(t, []string{""}, clusterRole.Rules[0].APIGroups)
			assert.Equal(t, []string{"nodes"}, clusterRole.Rules[0].Resources)
			assert.ElementsMatch(t, []string{"get", "patch"}, clusterRole.Rules[0].Verbs)

			require.NotEmpty(t, clusterRoleBinding.Name)
			assert.Equal(t, serviceAccount.Name, clusterRoleBinding.RoleRef.Name)
			assert.Equal(t, "ClusterRole", clusterRoleBinding.RoleRef.Kind)
			require.Len(t, clusterRoleBinding.Subjects, 1)
			assert.Equal(t, "ServiceAccount", clusterRoleBinding.Subjects[0].Kind)
			assert.Equal(t, serviceAccount.Name, clusterRoleBinding.Subjects[0].Name)
		})
	}
}

// The installer DaemonSet needs hostPID (so nsenter -t 1 reaches the host systemd bus), a privileged
// root container, the host root mount, and its scripts ConfigMap.
func TestGvisorInstallerDaemonSet(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, gvisorInstallerFixture)
			require.NoError(t, err)

			var daemonSet appsv1.DaemonSet
			for _, doc := range splitGvisorDocs(output) {
				if strings.Contains(doc, kindDaemonSet) {
					helm.UnmarshalK8SYaml(t, doc, &daemonSet)
				}
			}
			require.NotEmpty(t, daemonSet.Name)

			podSpec := daemonSet.Spec.Template.Spec
			assert.True(t, podSpec.HostPID)
			assert.True(t, strings.HasSuffix(podSpec.ServiceAccountName, gvisorInstallerSuffix))
			require.Len(t, podSpec.Tolerations, 1)
			assert.Equal(t, corev1.TolerationOpExists, podSpec.Tolerations[0].Operator)

			require.Len(t, podSpec.Containers, 1)
			container := podSpec.Containers[0]
			assert.Equal(t, "alpine@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf", container.Image)
			// alpine has no bash: run.sh is POSIX sh, the host scripts use the node's bash through chroot.
			assert.Equal(t, []string{"/bin/sh", "/scripts/run.sh"}, container.Command)
			require.NotNil(t, container.SecurityContext)
			require.NotNil(t, container.SecurityContext.Privileged)
			assert.True(t, *container.SecurityContext.Privileged)
			require.NotNil(t, container.SecurityContext.RunAsUser)
			assert.Equal(t, int64(0), *container.SecurityContext.RunAsUser)
			assert.Equal(t, "100m", container.Resources.Requests.Cpu().String())
			assert.Equal(t, "500m", container.Resources.Limits.Cpu().String())

			volumes := map[string]corev1.Volume{}
			for _, v := range podSpec.Volumes {
				volumes[v.Name] = v
			}
			require.Contains(t, volumes, hostRootVolumeName)
			require.NotNil(t, volumes[hostRootVolumeName].HostPath)
			assert.Equal(t, "/", volumes[hostRootVolumeName].HostPath.Path)
			require.Contains(t, volumes, "scripts")
			require.NotNil(t, volumes["scripts"].ConfigMap)
			assert.True(t, strings.HasSuffix(volumes["scripts"].ConfigMap.Name, gvisorInstallerSuffix))
		})
	}
}

// Clearing installer.image.digest falls back to repository:tag (SONAR-31656).
func TestGvisorInstallerImageDigestFallback(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			output, err := renderGvisor(t, chart, "gvisor-installer-tag-fallback.yaml")
			require.NoError(t, err)

			var daemonSet appsv1.DaemonSet
			for _, doc := range splitGvisorDocs(output) {
				if strings.Contains(doc, kindDaemonSet) {
					helm.UnmarshalK8SYaml(t, doc, &daemonSet)
				}
			}
			require.Len(t, daemonSet.Spec.Template.Spec.Containers, 1)
			assert.Equal(t, "alpine:3.24.4", daemonSet.Spec.Template.Spec.Containers[0].Image)
		})
	}
}

// The install-gvisor.sh the installer runs must keep its safety nets: config is syntax-checked before
// any restart, a bounded health poll gates the readiness label, and every failure path rolls back and
// fails closed.
func TestGvisorInstallerSafetyNets(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			script := gvisorInstallerScript(t, chart, installGvisorScriptKey)

			assert.Contains(t, script, "containerd --config \"${CONTAINERD_CONFIG}\" config dump")
			assert.Contains(t, script, "wait_for_containerd_healthy")
			assert.Contains(t, script, "systemctl is-active --quiet containerd")
			assert.Contains(t, script, "CONTAINERD_BACKUP")
			assert.Contains(t, script, "rollback_config")
			assert.Contains(t, script, "rollback_and_recover")
			assert.Contains(t, script, "CRITICAL")
		})
	}
}

// A pre-flight check must skip the whole install, before touching anything on disk, when containerd
// already exposes the target handler (e.g. GKE Sandbox's own runsc) (SONAR-31721).
func TestGvisorInstallerPreflightSkipsExistingRuntime(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			script := gvisorInstallerScript(t, chart, installGvisorScriptKey)

			preflightIdx := strings.Index(script, "skipping installation")
			downloadIdx := strings.Index(script, "already present, skipping download")
			require.NotEqual(t, -1, preflightIdx, "expected a pre-flight skip check in install-gvisor.sh")
			require.NotEqual(t, -1, downloadIdx)
			assert.Less(t, preflightIdx, downloadIdx, "pre-flight check must run before the download step")
			assert.Contains(t, script, "crictl info")
			assert.Contains(t, script, `"${RUNSC_HANDLER}"`)
		})
	}
}

// The installer DaemonSet must roll when its scripts can change (chart version or gvisor.* values),
// so an upgrade replaces the running pods with ones that run the new scripts. User-supplied pod
// annotations must still be rendered next to the checksum (SONAR-33343).
func TestGvisorInstallerRollsOnScriptChange(t *testing.T) {
	scriptsChecksum := func(t *testing.T, chart agentChart, setValues map[string]string) string {
		t.Helper()
		opts := &helm.Options{
			Logger:      logger.Discard,
			ValuesFiles: []string{chart.valuesDir + gvisorInstallerFixturePath},
			SetValues:   setValues,
		}
		output, err := helm.RenderTemplateE(t, opts, chart.path, chart.release, []string{gvisorTemplate})
		require.NoError(t, err)

		var daemonSet appsv1.DaemonSet
		for _, doc := range splitGvisorDocs(output) {
			if strings.Contains(doc, kindDaemonSet) {
				helm.UnmarshalK8SYaml(t, doc, &daemonSet)
			}
		}
		require.NotEmpty(t, daemonSet.Name)
		checksum := daemonSet.Spec.Template.Annotations["checksum/scripts"]
		require.NotEmpty(t, checksum, "expected a checksum/scripts annotation on the installer pod template")
		return checksum
	}

	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			base := scriptsChecksum(t, chart, nil)
			assert.Equal(t, base, scriptsChecksum(t, chart, nil), "checksum must be stable across renders")
			assert.NotEqual(t, base, scriptsChecksum(t, chart, map[string]string{gvisorInstallerRunscVersionKey: "20990101"}),
				"checksum must change when the gvisor values change")

			output, err := helm.RenderTemplateE(t, &helm.Options{
				Logger:      logger.Discard,
				ValuesFiles: []string{chart.valuesDir + gvisorInstallerFixturePath},
				SetValues:   map[string]string{"gvisor.installer.annotations.example\\.com/owner": "platform"},
			}, chart.path, chart.release, []string{gvisorTemplate})
			require.NoError(t, err)
			var daemonSet appsv1.DaemonSet
			for _, doc := range splitGvisorDocs(output) {
				if strings.Contains(doc, kindDaemonSet) {
					helm.UnmarshalK8SYaml(t, doc, &daemonSet)
				}
			}
			assert.Equal(t, "platform", daemonSet.Spec.Template.Annotations["example.com/owner"])
			assert.NotEmpty(t, daemonSet.Spec.Template.Annotations["checksum/scripts"])
		})
	}
}

// run.sh must clean up /host/tmp/gvisor-sa on every exit path: an EXIT trap registered before the
// install step, plus an explicit removal after labelling and before it execs into the idle loop
// (SONAR-33336).
func TestGvisorInstallerCleansUpAfterLabelling(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			script := gvisorInstallerScript(t, chart, runScriptKey)

			trapIdx := strings.Index(script, "trap 'rm -rf /host/tmp/gvisor-sa \"${DOWNLOAD_DIR}\"' EXIT")
			installIdx := strings.Index(script, "chroot /host /bin/bash /opt/gvisor/install-gvisor.sh")
			require.NotEqual(t, -1, trapIdx, "expected run.sh to register a cleanup EXIT trap")
			require.NotEqual(t, -1, installIdx)
			assert.Less(t, trapIdx, installIdx, "cleanup EXIT trap must be registered before the install step")

			labelIdx := strings.Index(script, "chroot /host /bin/bash /opt/gvisor/label-node.sh")
			execIdx := strings.Index(script, "exec tail -f /dev/null")
			require.NotEqual(t, -1, labelIdx, "expected run.sh to label the node")
			require.NotEqual(t, -1, execIdx)
			cleanupIdx := strings.Index(script[labelIdx:execIdx], "\nrm -rf /host/tmp/gvisor-sa\n")
			assert.NotEqual(t, -1, cleanupIdx, "run.sh must remove /host/tmp/gvisor-sa after labelling and before exec")
		})
	}
}

// The three invalid toggle combinations must each fail closed at template time with a specific
// message. (installer.enabled without gvisor.enabled is intentionally NOT here: gvisor.enabled=false
// renders nothing, so the leftover installer flag is inert and must not fail — see validation.yaml.)
func TestGvisorValidationToggles(t *testing.T) {
	cases := []struct {
		name          string
		fixture       string
		expectedError string
	}{
		{
			name:          "empty runtimeClassName",
			fixture:       "gvisor-empty-runtimeclassname.yaml",
			expectedError: "gvisor.enabled=true requires a non-empty gvisor.runtimeClassName",
		},
		{
			name:          "empty handler",
			fixture:       "gvisor-empty-handler.yaml",
			expectedError: "gvisor.enabled=true requires a non-empty gvisor.handler",
		},
		{
			name:          "installer with empty image repository",
			fixture:       "gvisor-installer-empty-image-repo.yaml",
			expectedError: "gvisor.installer.enabled=true requires a non-empty gvisor.installer.image.repository",
		},
		{
			name:          "runtime nodeSelector conflicts with gvisor.nodeSelector",
			fixture:       "gvisor-nodeselector-conflict.yaml",
			expectedError: `hunterAgent's effective nodeSelector conflicts with gvisor.nodeSelector on key "gvisor.enabled" ("false" vs "true")`,
		},
	}
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					_, err := renderGvisor(t, chart, tc.fixture)
					require.Error(t, err)
					assert.Contains(t, err.Error(), tc.expectedError)
				})
			}
		})
	}
}

// renderGvisorScripts renders the installer fixture with extra values and returns its ConfigMap scripts.
func renderGvisorScripts(t *testing.T, chart agentChart, setValues, setStrValues map[string]string) (map[string]string, error) {
	t.Helper()
	output, err := helm.RenderTemplateE(t, &helm.Options{
		Logger:       logger.Discard,
		ValuesFiles:  []string{chart.valuesDir + gvisorInstallerFixturePath},
		SetValues:    setValues,
		SetStrValues: setStrValues,
	}, chart.path, chart.release, []string{gvisorTemplate})
	if err != nil {
		return nil, err
	}
	var configMap corev1.ConfigMap
	for _, doc := range splitGvisorDocs(output) {
		if strings.Contains(doc, kindConfigMap) {
			helm.UnmarshalK8SYaml(t, doc, &configMap)
		}
	}
	require.NotEmpty(t, configMap.Name)
	return configMap.Data, nil
}

// From release 20260721, gVisor ships gvisor.tar.bz2 (with gvisor-bin/, which runsc needs next to it);
// from 20260831 it no longer ships the separate files (SONAR-33332). The host downloads and verifies
// the archive, the pod unpacks it, then the host configures containerd.
func TestGvisorInstallerArchiveLayout(t *testing.T) {
	for _, chart := range agentCharts {
		for _, release := range []string{"", "20260721", "20261116.0"} {
			t.Run(chart.name+"/"+release, func(t *testing.T) {
				setStr := map[string]string{}
				if release != "" {
					setStr[gvisorInstallerRunscVersionKey] = release
				}
				scripts, err := renderGvisorScripts(t, chart, nil, setStr)
				require.NoError(t, err)

				install := scripts[installGvisorScriptKey]
				assert.Contains(t, install, `for f in gvisor.tar.bz2 gvisor.tar.bz2.sha512; do`)
				assert.Contains(t, install, "sha512sum -c gvisor.tar.bz2.sha512")
				assert.NotContains(t, install, "containerd-shim-runsc-v1.sha512")
				assert.Contains(t, install, `if [[ "${PHASE}" == fetch ]]; then`)
				if release != "" {
					assert.Contains(t, install, `GVISOR_RELEASE="`+release+`"`)
				}

				run := scripts[runScriptKey]
				assert.True(t, strings.HasPrefix(run, "#!/bin/sh\n"), "run.sh runs on the installer image's sh")
				assert.NotContains(t, run, "pipefail", "dash (Debian bookworm, Ubuntu 24.04 /bin/sh) rejects set -o pipefail")
				fetchIdx := strings.Index(run, "install-gvisor.sh fetch")
				unpackIdx := strings.Index(run, `tar -xjf "${DOWNLOAD_DIR}/gvisor.tar.bz2"`)
				binIdx := strings.Index(run, `mv "${unpacked}/gvisor-bin" /host/usr/local/bin/gvisor-bin`)
				runscIdx := strings.Index(run, `mv "${unpacked}/runsc" /host/usr/local/bin/runsc`)
				configureIdx := strings.Index(run, "install-gvisor.sh configure")
				for name, idx := range map[string]int{"fetch": fetchIdx, "unpack": unpackIdx, "gvisor-bin": binIdx, "runsc": runscIdx, "configure": configureIdx} {
					require.NotEqual(t, -1, idx, "expected the %s step in run.sh", name)
				}
				assert.Less(t, fetchIdx, unpackIdx)
				assert.Less(t, binIdx, runscIdx, "runsc is moved last: its presence marks a complete install")
				assert.Less(t, runscIdx, configureIdx)
				assert.Contains(t, run, "gvisor.installer.image needs tar with bzip2 support")
			})
		}
	}
}

// Releases before 20260721 keep the separate-file download, in one host call.
func TestGvisorInstallerLegacyLayout(t *testing.T) {
	for _, chart := range agentCharts {
		for _, release := range []string{"20260706", "20260714"} {
			t.Run(chart.name+"/"+release, func(t *testing.T) {
				scripts, err := renderGvisorScripts(t, chart, nil, map[string]string{gvisorInstallerRunscVersionKey: release})
				require.NoError(t, err)

				install := scripts[installGvisorScriptKey]
				assert.Contains(t, install, "for f in runsc runsc.sha512 containerd-shim-runsc-v1 containerd-shim-runsc-v1.sha512; do")
				assert.Contains(t, install, "mv runsc containerd-shim-runsc-v1 /usr/local/bin")
				assert.NotContains(t, install, "gvisor.tar.bz2.sha512")
				assert.NotContains(t, install, "PHASE}\" == fetch")

				run := scripts[runScriptKey]
				assert.Contains(t, run, "chroot /host /bin/bash /opt/gvisor/install-gvisor.sh\n")
				assert.NotContains(t, run, "tar -xjf")
			})
		}
	}
}

// An unquoted release (a YAML number) renders as the release name, not in float notation.
func TestGvisorInstallerNumericRelease(t *testing.T) {
	for _, chart := range agentCharts {
		t.Run(chart.name, func(t *testing.T) {
			scripts, err := renderGvisorScripts(t, chart, map[string]string{gvisorInstallerRunscVersionKey: "20261116"}, nil)
			require.NoError(t, err)
			assert.Contains(t, scripts[installGvisorScriptKey], `GVISOR_RELEASE="20261116"`)
		})
	}
}

// Anything but a gVisor release name fails at render time instead of on every node.
func TestGvisorInstallerRejectsInvalidRelease(t *testing.T) {
	for _, chart := range agentCharts {
		for _, release := range []string{"latest", "2026-11-16", "20261116-rc1"} {
			t.Run(chart.name+"/"+release, func(t *testing.T) {
				_, err := renderGvisorScripts(t, chart, nil, map[string]string{gvisorInstallerRunscVersionKey: release})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "runscVersion")
			})
		}
	}
}
