# SonarQube Chart Changelog
All changes to this chart will be documented in this file.

## [2026.6.1000]
* Upgrade SonarQube Server to 2026.6.0
* Update Agent Orchestrator, Hunter Agent, Remediation Agent and Vortex to 2026.6.0
* Update MCP image to `sonarsource/sonarqube-mcp:2026.6.0`
* With a web context, route the MCP OAuth discovery path `/.well-known/oauth-authorization-server/<web context>` in every Ingress host whose path is not `/` or `/*`, and in the default HTTPRoute rule
* Add `applicationNodes.terminationGracePeriodSeconds` and `searchNodes.terminationGracePeriodSeconds` (unset by default, minimum 0). Remove the deprecated and unused top-level `terminationGracePeriodSeconds`
* Support private CA imports in the Agent Orchestrator while keeping its default read-only root filesystem
* Install gVisor releases from 20260721 on from their `gvisor.tar.bz2` archive, with `gvisor-bin/` next to `runsc`. Upgrade the default gVisor release to 20261116 and the gVisor installer image to `alpine:3.24.4` (pinned digest), which unpacks the archive. `gvisor.installer.runscVersion` must now be a gVisor release such as `20261116` or `20261116.0`
* Reinstall `runsc` and `containerd-shim-runsc-v1` when they are missing from a node where the gVisor installer registered the handler, so the gVisor upgrade steps work on nodes with `crictl`. Never label a node `gvisor.enabled=true` without both binaries
* Use `/opt/sonarqube` for all installation paths when `sonarqubeFolder` is empty or null. Preserve nonempty custom paths
* Add `applicationNodes.waitForSearch.enabled` (default `false`) so application pods can wait until the search Service has a ready endpoint. Skipped when `istio.enabled` is `true`. Rejected at install time when `searchNodes.replicaCount` is `0`
* Add `AZURE` and `GCS` storage settings for the Agent Orchestrator and Vortex: `storage.azure.container`, `storage.azure.connectionString`, `storage.gcs.projectId` and `storage.gcs.credentialsJson`. `vortexAnalysis.storage.region` is now required only for `S3`, and `vortexAnalysis.storage.bucket` is not required for `AZURE`. `AZURE` requires `storage.azure.container` and either `storage.azure.connectionString` or `storage.existingSecret`
* Upgrade the Agent Egress Proxy to Squid 7.7 with a pinned multi-arch image digest. Preserve Squid 6.x image overrides
* Improve the gVisor installer's cleanup of its temporary files on the node
* Upgrade Chart's version to 2026.6.1000
* Add `applicationNodes.prometheusExporter.netrcCreds` to authenticate the JMX exporter download with a `.netrc` Secret
* When `applicationNodes.prometheusExporter.netrcCreds` is set, download the JMX exporter with `curl -S` instead of `-v`, so a failed download is visible without writing the Authorization header to the init container logs
* Fix rendering when the deprecated `logging.jsonOutput` (or the whole `logging` block) is removed from the values, so `SONAR_LOG_JSONOUTPUT`/`sonar.log.jsonOutput` work on their own
* Apply `initContainers.resources` to the MCP and Agent Orchestrator `wait-for-sonarqube` init containers. Those pods now request at least the `initContainers.resources` requests, so check that value before upgrading if you sized it for heavy init work such as plugin installs
* Document `hunterAgent.image` and `remediationAgent.image`, and the gVisor files and node labels that `helm uninstall` leaves behind when the installer created them
* Warn at install time when `applicationNodes.prometheusExporter` is at version 1.6.0 with no `downloadURL`: scrape `/metrics`, and built-in JVM metrics use OpenMetrics names (`jvm_info` is now `jvm_runtime_info`; the `*_created` series are no longer exported). Set `applicationNodes.prometheusExporter.prometheusAcknowledged` to hide the note
* Restart the gVisor installer pods on chart upgrades and gVisor value changes, so they always run the current scripts
* Admit the Agent Egress Proxy to SonarQube when `networkPolicy.enabled` and `remediationAgent.enabled` are set, so the Remediation runtime's rule and analysis requests are no longer blocked. The Hunter Agent stays unable to reach SonarQube
* Admit the Ingress controller or Gateway API data plane to SonarQube when `networkPolicy.enabled` is set, so the UI no longer needs a user-written policy. Set `networkPolicy.ingressController` (`namespaceSelector`, optional `podSelector`) for an Ingress, or `httproute.gatewayNamespace` (another namespace than the release one) for an HTTPRoute. Without them no rule is rendered, as before, and NOTES prints a warning; set `networkPolicy.ingressController` with a `podSelector` for a Gateway data plane in the release namespace
* Fix the `app.kubernetes.io/version` label when the image tag is pinned with a digest (`<tag>@sha256:<digest>`) or is longer than 63 characters, so Kubernetes no longer rejects the workload

## [2026.5.1000]
* Upgrade Chart's version to 2026.5.1000
* Decouple the chart's `version` from `appVersion`: it now follows `<SonarQube major>.<minor>.<patch counter>`, with the counter starting at `1000` per minor line
* Upgrade SonarQube Server to 2026.5.0
* Fail DCE upgrades across an Elasticsearch major while search pods are still running; scale `searchNodes.replicaCount` to 0 first
* **Breaking**: The chart now manages Application node liveness/readiness probe handlers; legacy `exec`/`httpGet`/`tcpSocket`/`grpc` values are ignored, use `overrideCommand` instead
* Set a default MCP pod `securityContext` (`fsGroup: 0`), `HOME=/data` and an optional `mcp.initContainers` hook so the non-root MCP server can write to `/data`
* **Breaking**: Remove the deprecated `ingress-nginx.enabled`/`nginx.enabled` bundled ingress-nginx controller subchart dependency. `ingress.enabled` remains supported for use with a self-managed ingress controller; `httproute.enabled` (Gateway API) is also available
* Add `gateway-api-migration-scripts/nginx-to-istio-migration.sh` to help migrate from the bundled ingress-nginx controller to Gateway API
* Update MCP image to `sonarsource/sonarqube-mcp:2026.5.0`
* Add the Agent Orchestrator image `sonarsource/sonarqube-agent-orchestrator:2026.5.0`
* Add the Hunter Agent image `sonarsource/sonarqube-hunter-agent:2026.5.0`
* Add the Remediation Agent image `sonarsource/sonarqube-remediation-agent:2026.5.0`
* Add the Vortex image `sonarsource/sonar-vortex:2026.5.0`
* Add optional gVisor (runsc) sandboxing for the agent runtimes
* Add the SonarQube Agent Orchestrator, Hunter Agent and Remediation Agent via `agentOrchestrator.enabled`, `hunterAgent.enabled` and `remediationAgent.enabled`; the agent runtimes get their own ServiceAccount by default (`<hunterAgent|remediationAgent>.serviceAccount.create`), not the top-level one
* Set the Hunter Agent's `SCRIPT_PATH` (detection mode) from `hunterAgent.scriptPath`
* Default the Hunter Agent's `PLAYBOOK_KEY`/`PLAYBOOK_VERSION` to `appsec`/`stable` via `hunterAgent.playbookKey`/`playbookVersion`
* Add `agentOrchestrator.env`/`extraVolumes`/`extraVolumeMounts` and a FILESYSTEM/NFS backend for the shared agentic job storage (`agentOrchestrator.storage.type`)
* Mount the `sonarSecretKey` secret into the Agent Orchestrator and expose its path as `AGENTIC_SECRET_KEY_PATH`
* Add autoscaling for the Agent Orchestrator (CPU/memory HPA) and the Hunter/Remediation Agent runtimes (KEDA `ScaledObject`) via `<component>.autoscaling`
* Add an optional KEDA operator subchart dependency (`keda.enabled`) to install KEDA together with the release
* Ship default resource requests and limits for the Hunter Agent and Vortex so neither runs in the BestEffort QoS class
* Point the Agent Orchestrator and agent runtime probes at `/readyz`/`/livez` instead of `/health`, and add `agentOrchestrator.terminationGracePeriodSeconds`
* Add `<hunterAgent|remediationAgent>.storage` to scope each agent runtime to its own subtree of a shared FILESYSTEM/NFS job storage
* Upgrade the bundled JMX Prometheus Exporter to 1.6.0; versions 1.1.0 and later download from GitHub Releases, earlier ones from Maven Central
* Add `applicationNodes.prometheusExporter.metricsPath` (default `/metrics`) and optional `applicationNodes.prometheusExporter.sha256` download verification
* Default exporter downloads from GitHub require access to `github.com` and `release-assets.githubusercontent.com`
* **Breaking**: Built-in JVM metrics use OpenMetrics names (e.g. `jvm_memory_bytes_used` is now `jvm_memory_used_bytes`); `config.rules` metrics are unaffected
* **Breaking**: The default exporter scrape path is now `/metrics` instead of `/`; set `applicationNodes.prometheusExporter.metricsPath: /` to keep the old path
* Sandbox the agent runtimes with Kata Containers instead of gVisor on OpenShift via `OpenShift.agentRuntimeClassName` (default `kata`); the RuntimeClass must exist
* Target `openshift-dns` on port 5353 (UDP/TCP) in the NetworkPolicy DNS egress rules when `OpenShift.enabled` is `true`; the `kube-dns` rule never matched there
* Add KEDA-based autoscaling for Vortex (`vortexAnalysis.autoscaling`) on its concurrent-request metric; requires KEDA `>= 2.20.0`
* Allow a fractional `vortexAnalysis.autoscaling.targetConcurrentRequests` (e.g. `1.5`), as KEDA parses it as a float
* Stop emitting the Vortex `ScaledObject`'s `spec.fallback` with `aggregateAcrossReplicas: false`, where KEDA < 2.17 scaled the fleet down on scrape failure
* Fix `caCerts.configMap` mounting a single certificate; omitting `configMap.key`/`path` now imports every key, and `path` without `key` fails fast
* Add `istio.enabled` to run every chart-owned workload under STRICT mTLS, and `istio.meshSidecar.enabled` to give sandboxed agent runtimes a mesh identity
* Add `mcp.nodeSelector`/`affinity`/`tolerations` (falling back to the chart-wide values) and `mcp.topologySpreadConstraints`; `priorityClassName` now also applies to MCP
* Add `topologySpreadConstraints` for Vortex, the Agent Orchestrator and the agent runtimes, and apply the chart-wide `priorityClassName` to them
* Fix `applicationNodes.jvmOpts`/`jvmCeOpts` being dropped instead of merged when `sonar.web.javaOpts`/`sonar.ce.javaOpts` is set in `sonarProperties`
* Raise the default probe `timeoutSeconds` to `5` on search and application nodes, and `applicationNodes.livenessProbe.failureThreshold` to `8`
* Agent runtimes reach the Agent Egress Proxy by ClusterIP instead of DNS, dropping their kube-dns egress; recreating the proxy Service requires restarting them
* Add `istio.istiodClusterIP` (default `auto`) to pin istiod's address in agent runtime pods and drop their kube-dns egress; `helm template` needs it set
* Add `istio.revision` to target a revisioned (canary) Istio control plane's `istiod-<revision>` Service
* `vortexAnalysis.enabled` now defaults to `true` when `remediationAgent.enabled` is `true`
* Raise the Remediation Agent's default `runAsUser`/`runAsGroup` from `1000` to `10001`, fixing incomplete generated PR content
* Support Oracle and Microsoft SQL Server for the Agent Orchestrator: it now gets the full JDBC URL (`CORE_DB_JDBC_URL`, overridable with `agentOrchestrator.coreDb.jdbcUrl`), and the Oracle driver from `jdbcOverwrite.oracleJdbcDriver.url` is installed in its pod
* Fix the `install-oracle-jdbc-driver` init container keeping `runAsUser`/`runAsGroup` on OpenShift, which kept the restricted-v2 SCC from admitting the application pods
* Raise the default `applicationNodes.resources` memory request and limit to `8192M` to fit the higher SonarQube Server 2026.5 Web/CE heap defaults
* Supported Kubernetes versions are now 1.34 to 1.37 and OpenShift 4.19 to 4.22

## [2026.4.0]
* Upgrade Chart's version to 2026.4.0
* Upgrade SonarQube Server to 2026.4.0
* Upgrade SonarQube Community build to 26.6.0.123539
* Add `searchNodes.extraInitContainers` and `applicationNodes.extraInitContainers` to allow per-node-type extra init containers
* Deprecate root-level `extraInitContainers` in favour of the node-specific values
* Add CA certificate support with multi-cert bundling to `install-plugins` init container for plugin downloads from servers using self-signed or private CA certificates
* Fix multi-cert CA bundle handling in `install-oracle-jdbc-driver` init container
* Fix `ca-certs` init container failing with "keytool: Permission denied" on base images whose JVM keystore is read-only, by making the keystore working copy writable
* Add IPv6 support: resolve the DCE cluster node address from the pod IP (IPv4 or IPv6)
* Fix DCE health probes for IPv6
* Fix NetworkPolicy blocking IPv6 egress by allowing `::/0`

## [2026.3.1]
* Upgrade Chart's version to 2026.3.1
* Upgrade SonarQube Server to 2026.3.1

## [2026.3.0]
* Upgrade Chart's version to 2026.3.0
* Upgrade SonarQube Server to 2026.3.0
* Add `applicationNodes.topologySpreadConstraints` and `searchNodes.topologySpreadConstraints` to support spreading pods across topology domains
* Add MCP (Model Context Protocol) server support via `mcp.enabled`
* Fix MCP init container and SONARQUBE_URL to respect `sonarWebContext` when non-root
* Update MCP image to `sonarsource/sonarqube-mcp:1.22.0.3040`

## [2026.2.0]
* Upgrade Chart's version to 2026.2.0
* Upgrade SonarQube Server to 2026.2.0
* Update ingress-nginx subchart to 4.14.3
* Replace wget with curl in health probes
* Use -fS flag in curl to show errors in liveness and startup probes

## [2026.1.0]
* Upgrade SonarQube Server to 2026.1.0
* Upgrade Chart's version to 2026.1.0
* Support Kubernetes v1.35
* Remove the PostgreSQL embedded chart dependency and related settings
* Deprecate `jdbcOverwrite.enabled` as it is now required to connect to an external database
* Support Openshift v4.20
* Update ingress-nginx subchart to v4.14.1
* Deprecate the ingress-nginx dependency

## [2025.6.0]
* Upgrade SonarQube Server to to 2025.6.0
* Update Chart's version to 2025.6.0
* Disable Postgresql when the JDBC overwrite is used

## [2025.5.0]
* Upgrade SonarQube Server to to 2025.5.0
* Update Chart's version to 2025.5.0
* Update the image and readinessProbe used by postgresql after they migrated to a legacy repository
* Support Kubernetes v1.34.0
* Disable Postgresql when the JDBC overwrite is used

## [2025.4.0]
* Update Chart's version to 2025.4.0
* Upgrade SonarQube Server to to 2025.4.0
* Upgrade nginx subchart to 4.12.3
* Support Kubernetes v1.33
* Added validation to ensure that either the `applicationNodes.jwtSecret` or `applicationNodes.jwtExistingSecret` value is set
* Support the deployment with Istio

## [2025.3.1]
* Update Chart's version to 2025.3.1
* Upgrade SonarQube Server to 2025.3.1

## [2025.3.0]
* Update Chart's version to 2025.3.0
* Normalizes the extension for all templates
* Remove example about non-system sonar.properties
* Fix change-admin-password hook when using special characters
* Upgrade SonarQube Server to 2025.3.0

## [2025.2.0]
* Update Chart's version to 2025.2.0
* Update ingress-nginx subchart to 4.12.1
* Upgrade SonarQube Server to 2025.2.0

## [2025.1.0]
* Update Chart's version to 2025.1.0
* Upgrade SonarQube Server to 2025.1.0
* Update ingress-nginx subchart to 4.11.3
* Support Kubernetes v1.32
* Remove the default passcode provided with `monitoringPasscode`
* Support Openshift v4.17

## [10.8.1]
* Update Chart's version to 10.8.1
* Upgrade SonarQube Server to 10.8.1

## [10.8.0]
* Update Chart's version to 10.8.0
* Upgrade SonarQube Server to 10.8.0
* Support the installation of the Oracle JDBC Driver
* Support Kubernetes v1.31
* Update the Chart's icon with the SonarQube Server logo
* Fix ENV variables not fetched when using extraConfig.configmaps
* Support Gateway on different namespace in HTTPRoute
* Change `ingress.ingressClassName` default, set it to `nginx` if `nginx.enabled` or `ingress-nginx.enabled`
* Ensure that ConfigMap resources are not created for `initFS` and `initSysctl` if not needed
* Ensure the Pod will stop at `init` stage if init_sysctl.sh failed to modify kernel parameters
* Replace the example images in initContainers, initSysctl and initFs from `busybox:1.36` to `ubuntu:24.04`, which are commented out by default
* Make the `automountServiceAccountToken` configurable with `serviceAccount.automountToken` in PodSpec
* Deprecate `ApplicationNodes` in favor of `applicationNodes`, fixing naming convention typo
* Replace helm top level '$' by '.' when not necessary
* Deprecate `elasticsearch.bootstrapchecks`, `sonarqubeFolder`, `jdbcOverwrite.jdbcPassword` and `terminationGracePeriodSeconds`
* Deprecate `account`, `curlContainerImage`, `adminJobAnnotations`
* Deprecate `logging.jsonOutput` in favor of the ENV var SONAR_LOG_JSONOUTPUT or the sonar.properties's sonar.log.jsonOutput

## [10.7.0]
* Update Chart's version to 10.7.0
* Upgrade SonarQube to 10.7.0
* Support Kubernetes v1.30
* Upgrade ingress-nginx dependency to 4.10.1
* Deprecate `jdbcOverwrite.enable` in favor of `jdbcOverwrite.enabled`
* Enable the setup of ReadOnlyRootFilesystem in the security contexts
* Support basic chart installation on Openshift
* Support Openshift Route
* Fix networkPolicy.additionalPolicys typo
* Support install-plugin and prometheusExporter proxy variables in secret
* Support GatewayAPI HttpRoute
* Support Openshift SCCv2 by default when Openshift.enabled=true
* Deprecate Openshift.createSCC
* Support the TLS communication between App and Search nodes
* Support additional CA Certificate as ConfigMap instead of Secret only
* Changed default value for caCerts.image
* Document the upgrade process when autoscaling is enabled
* Fix openshift change-admin-password-hook Job SecurityContext failure
* Support SONAR_OPENSHIFT telemetry env_var
* Update helm chart repo path in sources
* Support IS_HELM_AUTOSCALING_ENABLED telemetry env_var and rename SONAR_OPENSHIFT to IS_HELM_OPENSHIFT_ENABLED
* Remove socketTimeout from jdbcOverwrite.jdbcUrl's default value
* Refactor Route to be subparameter of OpenShift
* Make OpenShift.createSCC false by default
* Support ApplicationNodes.extraVolumes and ApplicationNodes.extraVolumeMounts
* Ensure kubernetes.io/version label is smaller than 63 chars

## [10.6.0]
* Upgrade SonarQube to 10.6.0
* Update Chart's version to 10.6.0
* Fix the env-var templating when sourcing from secrets
* Fix the postgresql chart's repository link
* Calibrate probes' initialDelaySeconds
* Define HorizontalPodAutoscaler for the app deployment
* Add support for overriding liveness/readiness probe logic in the app nodes
* Add ApplicationNodes.affinity, ApplicationNodes.tolerations, searchNodes.affinity, searchNode.tolerations, ApplicationNodes.nodeSelector, searchNodes.nodeSelector
* Define affinity, tolerations, and nodeSelector parameters for App and Search nodes

## [10.5.0]
* Upgrade SonarQube to 10.5.0
* Update Chart's version to 10.5.0
* Update nginx-ingress-controller dependency to version 4.9.1
* Fix the ingress.ingressClassName not being evaluated
* Fix searchNodes.securityContext and ApplicationNodes.securityContext not being evaluated
* Fix duplicated `ApplicationNodes.resources` parameters in the README
* Add `gcp_marketplace` value, implementing compatibility with google cloud marketplace app
* Set `automountServiceAccountToken` to false in pod's specifications
* Update default `ApplicationNodes.resources` and `searchNodes.resources` to values matching better default Xmx and Xms of the SonarQube processes.
* Make `ephemeral-storage` resource's limits and requests configurable for the SonarQube App and Search containers
* Set memory and cpu limits for the test container
* Fix `searchAuthentication` probes failure by enforcing basic auth on wget
* Remove outdated doc about persistency
* Deprecate nginx.enabled in favor of ingress-nginx.enabled, to match with subchart config block
* Deprecate `ApplicationNodes.prometheusMonitoring.podMonitor.namespace`
* Instantiate `monitoring-web` and `monitoring-ce` endpoints when the `ApplicationNodes.prometheusExporter` is enabled
* Take `sonarWebContext` into account for the `PodMonitor` path
* Fix duplicated env_var in Pods causing deployment issue (`SONAR_WEB_CONTEXT`,`SONAR_WEB_JAVAOPTS`,`SONAR_CE_JAVAOPTS`)

## [10.4.0]
* Upgrade SonarQube to 10.4.0
* Update Chart's version to 10.4.0
* Improve the description of deprecated `ApplicationNodes.jvmOpts` and `ApplicationNodes.jvmCeOpts` values
* Run the initSysctl init-container as root to prevent 'permission denied' issues
* Add revisionHistoryLimit configuration for SonarQube application Deployment ReplicaSets
* Introduce `ApplicationNodes.podDisruptionBudget` and `searchNodes.podDisruptionBudget` and deprecate `ApplicationNodes.podDistributionBudget` and `searchNodes.podDistributionBudget`.
* Update the security contexts to use root as group ID
* Fix empty ingress annotations in values

## [10.3.0]
* Upgrade SonarQube to 10.3.0
* Update Chart's version to 10.3.0
* Update default images to the latest versions
* Remove the nginx-proxy-body annotation when nginx is disabled
* Enable post-upgrade in the change-admin-password hook
* Separate annotations and labels for app and search pods
* Update default ContainerSecurityContext, InitContainerSecurityContext and postgresql.securityContext to match restricted podSecurityStandard
* Update initFs default securityContext to match baseline podSecurityStandard
* Add securityContext feature to change admin password Job
* Remove unneeded if condition for Sysctl initContainer
* Update default image of initContainers to sonarqube image, allowing for faster loading time and less external images needed
* Support Kubernetes v1.28
* Avoid duplicate SONAR_WEB_SYSTEMPASSCODE secrets
* Deprecate embedded PostgreSQL
* Update nginx-ingress-controller dependency to version 4.8.3, please carefully read the changelog of this new major version.
* Remove duplicated 'proxy-body-size' from ingress annotation.

## [10.2.0]
* Update SonarQube to 10.2.0
* Update Chart's version to 10.2.0
* Update curl image to 8.2.0
* `ApplicationNodes.readinessProbe.sonarWebContext`, `ApplicationNodes.startupProbe.sonarWebContext`, `ApplicationNodes.livenessProbe.sonarWebContext` and `account.sonarWebContext` are deprecated, please use `sonarWebContext` at the value top level.
* Set the minimum values for PodDisruptionBudget
* Updates ingress-nginx dependency to 4.7.1

## [10.1.0]
* Update SonarQube to 10.1.0
* Support Kubernetes v1.27 while dropping v1.23
* Changed default test process to wget, using sonarqube image as default
* Fix wrong condition between initFs and concat-properties
* Update Chart's version to 10.1.0
* Fix liveness probe for SonarQube Application to detect when a failure occurs.

## [10.0.0]
* Update SonarQube to 10.0.0
* Helm chart versioning will now follow the SonarQube product versioning

## [8.3.1]
* Make `jvmOpts` and `jvmCeOpts` not override env vars and sonar properties

## [8.3.0]
* Add helm-chart-sonarqube as chart sources

## [8.2.3]
* Fixed unsupported wget parameter `--proxy off` with `--no-proxy`

## [8.2.2]
* Fix install_plugins.sh not deleting previously installed plugins

## [8.2.1]
* Clarify doc for custom cacert secret

## [8.2.0]
* Add a configurable Prometheus PodMonitor resource
* Refactor Prometheus exporter's documentation and bump to version 0.17.2

## [8.1.0]
* Allow setting priorityClassName for StatefulSets

## [8.0.2]
* Fix the volume mounts for the init-fs container

## [8.0.1]
* Adds timeoutSeconds parameter to probes

## [8.0.0]
* Update SonarQube logo
* Bootstrap chart version 8.x.x dedicated to the future SonarQube 10.0

## [7.0.0]
* Update SonarQube to 9.9.0
* Bootstrap chart version 7.x.x dedicated to SonarQube 9.9 LTS

## [6.0.2]
* Update the list of supported kubernetes versions

## [6.0.1]
* Set a new default (maximum) allowed size of the client request body on the ingress

## [6.0.0]
* Update SonarQube to 9.8.0

## [5.2.1]
* Update the postgresql chart's repository

## [5.2.0]
* Refactor Pdb and Ingress to be compatible with static compatibitly test and 1.19 minimum requirement
* Fix indent in Service.yaml annotations

## [5.1.2]
* Updated SonarQube to 9.7.1

## [5.1.1]
* Refactor templating of ConfigMap for sonar.properties
* Fix the bug where sonarSecretKey was not applied without sonar.properties set

## [5.1.0]
* Fix the installation of plugins using the standard folder `extensions/plugins` instead of `extensions/downloads` and `lib/common`
* Remove `ApplicationNodes.plugins.lib` and other small edits in the documentation

## [5.0.0]
* Updated SonarQube to 9.7.0

## [4.3.1]
* Fix the right-dash curly brace issue with the additional network policy parameter

## [4.3.0]
* Allow `tests.image` to be configured and update README accordingly.
* Allow `tests.initContainers.image` to be configured and update README accordingly.

## [4.2.1]
* Fix wrong image's tag in application nodes

## [4.2.0]
* Add support for monitoringPasscode passed as a secret and removal of livenessprobe httpheader defined in clear text

## [4.1.0]
* Add the possibility of using a secret for customizing the admin password
* Remove unreachable condition and fix the right values for sonarProperties and sonarSecretProperties
* Bump apiVersion to v2
* Add documentation for ApplicationNodes.jwtSecret
* Add documentation for ingress tls

## [4.0.6]
* Updated SonarQube to 9.6.1

## [4.0.0]
* Updated SonarQube to 9.6.0

## [3.0.1]
* Add documentation for ingress annotations

## [3.0.0]
* updated SonarQube to 9.5.0

## [2.0.4]
* Fix issue with additional network policy

## [2.0.3]
* Add automount service account token flag

## [2.0.2]
* Add documentation to setup web context via environment variable

## [2.0.1]
* Fix for issue (#215)[https://github.com/SonarSource/helm-chart-sonarqube/issues/215], adding tolerations and affinity to change password hooks

## [2.0.0]
* updated SonarQube to 9.4.0

## [1.0.7]
* Specify location of .netrc file when downloading plugins that require auth

## [1.0.6]
* Fixed properties scope for app deployment and search sts

## [1.0.5]
* Specify service account name in change admin password hook

## [1.0.4]
* secure admin password in k8s secret

## [1.0.3]
* changed description of dependency postgresql chart

## [1.0.2]
* changed links to get a better overview of sources

## [1.0.1]
* Updated all instances of the caCerts enabled check

## [1.0.0]
* updated SonarQube to 9.3.0
* officially support SonarQube DCE

## [0.6.5]
* name of elasticsearch keystore password secret is now aligned with the rest of the chart

## [0.6.4]
* properties are now correctly set

## [0.6.3]
* `livenessProbe.failureThreshold` was never rendered

## [0.6.2]
* added missing logic for `caCerts.enabled`

## [0.6.1]
* reverted liveness prove change
## [0.5.0]
* added support for additional sidecar container

## [0.4.0]
* added possibility to define the ingress pathType
* added network policies
* added possibility to define ressources for the change admin password hook
* default permissions for prometheus injector now align with pod fs permissions
* updated dependencies
* admin hook now honors web context
* added pod distribution budget

## [0.3.0]
* added support for multiple image pull secrets
  * added `searchNodes.image.pullSecrets`
  * added `ApplicationNodes.image.pullSecrets`
* deprecated support for singular image pull secret
  * deprecated `searchNodes.image.pullSecret`
  * deprecated `ApplicationNodes.image.pullSecret`
* fixed missing image pull secret in admin hook job

## [0.2.5]
* updated SonarQube to 9.2.4

## [0.2.4]
* updated SonarQube to 9.2.3

## [0.2.3]
* updated SonarQube to 9.2.2

## [0.2.2]
* replaced hardcoded port's values

## [0.2.1]
* updated SonarQube to 9.2.1

## [0.2.0]
* updated SonarQube to 9.2.0

## [0.1.7]
* added possibility to secure connection in between search nodes
* added link to community support forum

## [0.1.6]
* fixed wrong scc user reference if name was explicitly set

## [0.1.5]
* fixed serviceaccount logic

## [0.1.4]
* fixed wrong limits reference in sonarqube-application deployment

## [0.1.3]
* Homoginized Description of the Helm Chart
* fixed wrong link in README.md

## [0.1.2]
* changed external database connection logic

## [0.1.1]
* added option to use external secret as jwtSecret
* removed initSysctl from application pods

## [0.1.0]
* fixed pvc template for search nodes
* added flag to handle hazelcast on k8s
* adapted probes for search nodes
* made search nodes start up in parallel
* search nodes no longer wait for the database connection
* added new headless services for search and app

## [0.0.1]
* separated search and app configuration
* added new search service
