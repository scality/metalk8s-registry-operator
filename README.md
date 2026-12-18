[![Post Merge](https://github.com/scality/metalk8s-registry-operator/actions/workflows/post-merge.yaml/badge.svg)](https://github.com/scality/metalk8s-registry-operator/actions/workflows/post-merge.yaml)
[![GitHub release](https://img.shields.io/github/v/release/scality/metalk8s-registry-operator)](https://github.com/scality/metalk8s-registry-operator/releases/latest)
[![Go version](https://img.shields.io/github/go-mod/go-version/scality/metalk8s-registry-operator)](go.mod)
[![License](https://img.shields.io/github/license/scality/metalk8s-registry-operator)](LICENSE)

# MetalK8s Registry Operator

A Kubernetes operator that manages the registry infrastructure used to distribute Solution Archives (ISO images) across the cluster.

## Overview

The operator reconciles two Custom Resources:

- **Registry** – Deploys and manages the registry stack: a **registry server** (API for listing and serving solutions) and **registry node agents** (StatefulSet that stores and serves ISO files on each node). It handles TLS (via cert-manager), mTLS for agent authentication, and placement (node selector). The validating webhook of the node agents uses one Service for all nodes: the agent that handles a `NodeSolutionArchive` admission request is not always the agent of the target node (see MK8S-582).
- **SolutionArchive** – Represents a Solution Archive (ISO) and tracks its replication and serving status across registry node agents.

## Prerequisites

- Kubernetes cluster
- [cert-manager](https://cert-manager.io/) for TLS certificate issuance

## Quick Start

### Install the operator

```bash
# Install CRDs and deploy the operator (adjust IMG as needed)
make deploy IMG=ghcr.io/scality/metalk8s-registry-operator:latest
```

### Create a Registry

1. Create the required **Issuer** or **ClusterIssuer** and (for agent mTLS) the CA secret. See [CONTRIBUTING.md](CONTRIBUTING.md#generating-clusterissuerissuer-for-tls-certificate-generation) for examples.

2. Apply a sample Registry:

```bash
kubectl apply -f config/samples/metalk8s_v1alpha1_registry.yaml
```

3. Check status:

```bash
kubectl get registry
kubectl describe registry registry-sample
```

### Create a SolutionArchive

1. Apply a sample SolutionArchive (or create your own with `spec.name`, `spec.version`, and optional `spec.validation.checksum`):

```bash
kubectl apply -f config/samples/metalk8s_v1alpha1_solutionarchive.yaml
```

2. Check status:

```bash
kubectl get solutionarchive
kubectl describe solutionarchive metalk8s-1.25.5
```

## Configuration

### `Registry` Custom Resource

The spec includes:

| Field | Description |
|-------|-------------|
| `spec.namespace` | Namespace where registry resources are deployed (default: `metalk8s-registry-system`) |
| `spec.archivesPath` | Host path for storing ISO files (default: `/srv/scality/metalk8s/archives`) |
| `spec.solutionsPath` | Host path for mounting solutions (default: `/srv/scality/metalk8s/solutions`) |
| `spec.logLevel` | Log level |
| `spec.nodeSelector` | Node selector for scheduling registry node agents |
| `spec.tolerations` | Tolerations for the registry node agent and registry server pods |
| `spec.priorityClassName` | PriorityClass for the registry node agent and registry server pods |
| `spec.server` | Registry server image and TLS certificate issuer reference |
| `spec.agent` | Registry node agent image, TLS issuer, and mTLS authentication (CA secret ref) |
| `spec.agent.garbageCollector.disable` | Disable the node agent garbage collector, defaults to `false`. A change restarts all agent pods. When enabled again, it removes the ISO files with no `NodeSolutionArchive` |
| `spec.monitoring` | ServiceMonitors for the registry node agent and registry server metrics, and the registry server metrics listener. A change restarts the registry server pods. Fields: `enabled` (default false), `prometheusLabels` (labels Prometheus selects the ServiceMonitors with). Requires the ServiceMonitor CRD |
| `spec.mirrorPropagation` | Containerd mirror config propagation: mirror ConfigMap generation and its sync DaemonSet. Fields: `enabled` (default true), `image` (file-reflector), `containerdConfigPath` (default `/etc/containerd/certs.d`), `nodeSelector`, `tolerations`, `ignorePaths` |

See [config/samples/metalk8s_v1alpha1_registry.yaml](config/samples/metalk8s_v1alpha1_registry.yaml) for a full example.

**Status**

The Status includes:

| Field | Description (Custom Column) |
| ----- | --------------------------- |
| `status.replicas` | Number of matching nodes (REPLICAS) |
| `status.selectedNodes` | Names of matching nodes (SELECTED NODES) |
| `status.clusterIP` | ClusterIP at which the registry is reachable, load-balanced across Registry-Server replicas (CLUSTERIP) |
| `status.nodeIPs` | Node IPs at which the registry is reachable directly on each selected node |
| `status.available` | All resources (StatefulSets, Certificates, ...) are created (no matter their status) (AVAILABLE) |
| `status.agentAvailable` | True, when all expected Registry-Node-Agent are available (no matter their status)  |
| `status.serverAvailable` | True, when all expected Registry-Server are available (no matter their status) |
| `status.ready` | All resources (StatefulSets, Certificates, ...) are ready (READY) |
| `status.agentReady` | True, when all expected Registry-Node-Agent are ready |
| `status.serverReady` | True, when all expected Registry-Server are ready |
| `status.mirrorSyncAvailable` | True, when the containerd mirror sync DaemonSet is created |
| `status.mirrorSyncReady` | True, when all containerd mirror sync DaemonSet replicas are ready |
| `status.readyAgentReplicas` | Number of ready Registry-Node-Agent (AGENT REPLICAS) |
| `status.readyServerReplicas` | Number of ready Registry-Server (SERVER REPLICAS) |
| `status.statusPerNode` | Same information as below, sorted by `Nodes` |

Example (Conditions omited for clarity)
```yaml
status:
  agentAvailable: true
  agentReady: true
  available: true
  clusterIP: 10.43.0.10
  nodeIPs:
  - 10.0.0.1
  - 10.0.0.2
  ready: true
  readyAgentReplicas: 2
  readyServerReplicas: 2
  replicas: 2
  selectedNodes:
  - k3d-k3d-agent-0
  - k3d-k3d-agent-1
  serverAvailable: true
  serverReady: true
  statusPerNode:
    k3d-k3d-agent-0:
      agent:
        available: true
        ready: true
      server:
        available: true
        ready: true
    k3d-k3d-agent-1:
      agent:
        available: true
        ready: true
      server:
        available: true
        ready: true
```

### `SolutionArchive` Custom Resource

The spec includes:

| Field | Description |
|-------|-------------|
| `spec.name` | Solution name (e.g. `metalk8s`) |
| `spec.version` | Solution version (e.g. `1.25.5`) |
| `spec.validation.checksum` | Optional checksum (type and value) to validate the archive |

See [config/samples/metalk8s_v1alpha1_solutionarchive.yaml](config/samples/metalk8s_v1alpha1_solutionarchive.yaml) for examples.

**Status**

The Status includes:

| Field | Description (Custom Column) |
| ----- | --------------------------- |
| `status.served` | True, when, at least, one NodeSolutionArchive in Served status (SERVED) |
| `status.replicated` | True, when all NodeSolutionArchive in Served status (REPLICATED) |
| `status.targetReplicas` | Expected number of NodeSolutionArchive in Served status (TARGET) |
| `status.servedReplicas` | Number of NodeSolutionArchive in Served status (REPLICAS) |
| `status.nodeSolutionArchives` | Names of `NodeSolutionArchives` (NODE SOLUTION ARCHIVES) |
| `status.statusPerNodeSolutionArchive` | `Served` status sorted by `NodeSolutionArchives` |

Example (Conditions omited for clarity)
```yaml
status:
  nodeSolutionArchives:
  - metalk8s-1.25.4-k3d-k3d-agent-0
  - metalk8s-1.25.4-k3d-k3d-agent-1
  replicated: true
  served: true
  servedReplicas: 2
  statusPerNodeSolutionArchive:
    metalk8s-1.25.4-k3d-k3d-agent-0:
      served: true
    metalk8s-1.25.4-k3d-k3d-agent-1:
      served: true
  targetReplicas: 2
```

### `MirrorConfig` Custom Resource

Namespaced opt-in for in-pod OCI clients (oras-go, go-containerregistry,
containers/image) that pull directly without going through containerd. Creating
a `MirrorConfig` makes the operator render a ConfigMap (named after the CR, in
the same namespace) with:

| Key | Content |
|-----|---------|
| `endpoint` | In-cluster registry endpoint (`metalk8s-registry-server.<ns>.svc:5000`) |
| `registries.conf` | containers/image mirror config (one `[[registry]]` block per `spec.registries[].prefix`) |
| `ca.crt` | CA to trust the internal registry TLS |

It also renders a Secret of the same name, with the single key `ca.crt` (same
CA). Some consumers only read a CA from a Secret, such as Flux (see below). An existing Secret
of that name that the MirrorConfig does not own is never overwritten: `Ready`
turns False with reason `SecretConflict` until it is removed or renamed.

The spec includes:

| Field | Description |
|-------|-------------|
| `spec.registries` | Upstream registries to mirror (list of `{prefix}` objects, unique prefixes) |

The Status includes:

| Field | Description |
|-------|-------------|
| `status.caSecretRef` | Secret the registry CA was read from |
| `status.observedRegistries` | Prefixes rendered into the ConfigMap |
| `status.conditions` | `Ready` is True once the registry is ready and the ConfigMap and Secret are rendered. Nothing is rendered while the registry is not ready; an already rendered ConfigMap and Secret are kept as-is if the registry degrades |

**Consuming the ConfigMap**

`containers/image` tools (skopeo, Podman, ORAS CLI v3) read the mirror config from
`/etc/containers/registries.conf` and look the CA up in
`/etc/containers/certs.d/<endpoint>/ca.crt`. The endpoint only depends on the
registry namespace (`metalk8s-registry-server.<registry-ns>.svc:5000`), so the
mount paths are known at deploy time (template the registry namespace in your
chart; with the default namespace the path is the one below):

```yaml
volumeMounts:
  - name: mirror
    mountPath: /etc/containers/registries.conf
    subPath: registries.conf
  - name: mirror
    mountPath: /etc/containers/certs.d/metalk8s-registry-server.metalk8s-registry.svc:5000/ca.crt
    subPath: ca.crt
volumes:
  - name: mirror
    configMap:
      name: <mirrorconfig-name>
```

Alternatively, mount the whole ConfigMap at a static path (e.g. `/etc/mirror`)
and point the tool at the CA explicitly -- no endpoint-dependent path at all:

- `skopeo --cert-dir=/etc/mirror ...` / `podman --cert-dir=/etc/mirror ...`
- `oras --ca-file /etc/mirror/ca.crt ...`
- Go tools also honor `SSL_CERT_DIR=/etc/ssl/certs:/etc/mirror`

Library clients that ignore `registries.conf` (oras-go v2, go-containerregistry)
build path-based references from the `endpoint` key
(`<endpoint>/<registry>/<repository>`) and load `ca.crt` into their client TLS
configuration (`containers/image`: `SystemContext.DockerCertPath`; others:
`tls.Config.RootCAs`). The endpoint can be read from the mounted file or
injected as an environment variable:

```yaml
env:
  - name: REGISTRY_MIRROR_ENDPOINT
    valueFrom:
      configMapKeyRef:
        name: <mirrorconfig-name>
        key: endpoint
```

**Consuming the Secret from a Flux `OCIRepository`**

Flux does not read `registries.conf`: point `url` at the mirror endpoint with a
path-based reference (`<endpoint>/<registry>/<repository>`), and reference the
Secret in `certSecretRef`. The `OCIRepository` must live in the MirrorConfig's
namespace.

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: my-artifact
  namespace: <mirrorconfig-namespace>
spec:
  interval: 5m
  url: oci://metalk8s-registry-server.metalk8s-registry.svc:5000/ghcr.io/my-org/my-artifact
  ref:
    tag: 1.0.0
  certSecretRef:
    name: <mirrorconfig-name>
```

## Operations

### Rotate the internal node agent CA key

The node agents use an internal CA to talk to each other: the Certificate
`metalk8s-registry-node-agent-ca` (Secret `rna-ca-cert`, valid 1 year). This CA
keeps the same private key when cert-manager renews it, so the internal leaf
certificates `rna-internal-server-<node>` and `rna-internal-client-<node>` stay
valid.

To change this key (for example after a leak), do it by hand. Transfers between
nodes (port 5002) fail until all steps are done. Set `NS` to `spec.namespace`
(default: `metalk8s-registry-system`).

```sh
# 1. Delete the CA Secret: cert-manager issues the CA again with a new key.
kubectl -n "$NS" delete secret rna-ca-cert
kubectl -n "$NS" wait secret rna-ca-cert --for=create --timeout=2m

# 2. Issue all internal leaf certificates again with the new CA.
kubectl -n "$NS" get certificate --no-headers -o custom-columns=:metadata.name \
  | grep '^rna-internal-' | xargs cmctl renew -n "$NS"

# 3. Check: each internal Secret must show "new CA".
CA=$(kubectl -n "$NS" get secret rna-ca-cert -o jsonpath='{.data.tls\.crt}')
for s in $(kubectl -n "$NS" get secret --no-headers -o custom-columns=:metadata.name | grep '^rna-internal-'); do
  [ "$(kubectl -n "$NS" get secret "$s" -o jsonpath='{.data.ca\.crt}')" = "$CA" ] \
    && echo "$s: new CA" || echo "$s: old CA, wait and check again"
done
```

Without `cmctl`, delete the `rna-internal-*` Secrets instead: cert-manager
issues them again.

Notes:

- `cmctl renew` on the CA is not enough: it keeps the same key. A change of
  `spec.privateKey.rotationPolicy` does not work either: the operator sets it
  back to `Never`.
- The `rna-external-*` certificates and the CA of
  `spec.agent.certificateIssuerRef` are not part of this procedure.

## Metrics

The operator exposes business metrics on its metrics endpoint (HTTPS, port
`8443`). The ServiceMonitor in `config/prometheus` lets Prometheus scrape it.
The values are read from the status of the custom resources at scrape time.
All metrics are gauges.

| Metric | Labels | Description |
|--------|--------|-------------|
| `registry_node_process_ready` | `registry`, `node`, `process` | 1 if the process (`server` or `agent`) is ready on the selected node, 0 if not |
| `registry_node_process_available` | `registry`, `node`, `process` | 1 if the process (`server` or `agent`) is available on the selected node, 0 if not |
| `registry_selected_nodes` | `registry` | Number of nodes selected for the Registry (`status.selectedNodes`). This is the number of expected replicas |
| `registry_soa_served_replicas` | `name`, `solution_name`, `solution_version` | Number of NodeSolutionArchives in Served status (`status.servedReplicas`). `name` is the name of the SolutionArchive object; `solution_name` and `solution_version` come from `spec.name` and `spec.version` |
| `registry_mirrorconfig_ready` | `mirrorconfig_namespace`, `name`, `reason` | 1 if the `Ready` condition is True, 0 if not. `reason` is the reason of the condition (`ConfigMapRendered`, `SecretConflict`, `RegistryNotReady` or `MultipleRegistries`), or `Unknown` when the MirrorConfig has no `Ready` condition yet |

Example alert expressions:

```promql
# A registry process is not ready on a selected node.
registry_node_process_ready == 0

# A SolutionArchive is not served on any node.
registry_soa_served_replicas == 0

# A MirrorConfig finds more than one Registry: this is a misconfiguration.
registry_mirrorconfig_ready{reason="MultipleRegistries"}
```

### Registry server metrics

Each registry server ([static-oci-registry](https://github.com/scality/static-oci-registry))
can serve its HTTP metrics on the node's InternalIP, port `5003` (HTTPS, host
network), with the same certificate as the registry port `5000`. It only
answers callers whose token is allowed to `get` the `/metrics` non-resource URL.

Everything the metrics listener needs is deployed only when
`spec.monitoring.enabled` is true, from
[`charts/registry-server.yaml`](charts/registry-server.yaml), next to the
server StatefulSet: the `metalk8s-registry-server` ServiceAccount, bound to the
`metalk8s-registry-server-metrics-auth-role` ClusterRole to check the scrape
tokens (TokenReview and SubjectAccessReview), and the ServiceMonitor. The
server pods then run as this ServiceAccount, with the `METRICS_*` and
`REGISTRY_NAME` variables and the `metrics` port set. Otherwise the operator
deletes these resources, and the pods run as the `default` ServiceAccount
without a token nor any metrics setting: the metrics listener stays off.
Toggling monitoring therefore restarts the registry server pods.

When `spec.monitoring.enabled` is true, the operator deploys the
`metalk8s-registry-server-metrics-monitor` ServiceMonitor, labelled with
`spec.monitoring.prometheusLabels`. Prometheus scrapes every server pod with
its ServiceAccount token, and checks the server certificate against the
`ca.crt` of a per-node `rs-external-server-<node>` Secret and the
`metalk8s-registry-server.<namespace>.svc` name. The ServiceMonitor is only
deployed once that CA is issued.

| Metric | Labels | Description |
|--------|--------|-------------|
| `registry_http_requests_total` | `method`, `code`, `endpoint`, `solution_name`, `solution_version`, `registry` | Counter of the OCI requests served. `registry` is the node name |
| `registry_http_request_duration_seconds` | same as above | Histogram of the request durations |

```promql
# Error rate of the pulls, per node.
sum by (registry) (rate(registry_http_requests_total{code=~"5.."}[5m]))
  / sum by (registry) (rate(registry_http_requests_total[5m]))
```

## Building

```bash
make build
make docker-build IMG=ghcr.io/scality/metalk8s-registry-operator:latest
```

## Development and testing

```bash
make test
make test-e2e
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup, certificate generation, and guidelines.

## License

See [LICENSE](LICENSE) for details.
