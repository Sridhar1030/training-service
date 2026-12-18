# Training API module operator

The operator manages the Training API installation in OpenShift AI. It renders
`../charts/training-service` with the Helm SDK, applies the resources through
Kubernetes server-side apply, and reports availability through the singleton
`TrainingService/default-trainingservice`. It does not create Helm releases or
need a Helm executable at runtime.

See [installed operator E2E tests](test/README.md) for prerequisites, individual cases,
disposable-cluster lifecycle tests and upgrade checks.

Both packaging layers use Helm:

- `charts/training-service-operator`: CRD, operator Deployment, RBAC, configuration,
  metrics Service and operator NetworkPolicy. The platform can render this chart
  to install the module.
- `../charts/training-service`: the canonical operand chart, packaged at
  `/opt/charts/training-service` in the operator image. It includes the algorithm
  catalog init container, API Deployment, Service, delegated authentication RBAC,
  log trust/discovery, HTTPRoute and operand NetworkPolicy.

The module CR configures an installation; it is not a training job. The API
submits workloads on behalf of authenticated users to the backend operators.

## Install and configure

Requirements: the latest Go 1.26 patch, Helm 3.19+, Podman, and an existing
applications namespace.
Run commands from `operator/`. For OpenShift development:

```bash
make deploy NAMESPACE=opendatahub IMG=quay.io/example/training-service-operator:dev
oc apply -f config/samples/components_v1beta1_trainingservice.yaml
oc get trainingservices.components.platform.opendatahub.io default-trainingservice -o yaml
```

The bootstrap chart is rendered by `make deploy`; it does not install a Helm
release. To customize it directly:

```bash
helm template training-service-operator charts/training-service-operator \
  --namespace opendatahub \
  --set applicationsNamespace=redhat-ods-applications \
  --set-string image=quay.io/example/training-service-operator:dev | oc apply -f -
```

The application namespace resolves from `spec.appNamespace`, then the platform's
`APPLICATIONS_NAMESPACE`, then `opendatahub`. When `APPLICATIONS_NAMESPACE` is set,
`spec.appNamespace` must match it. The operator does not create namespaces.

`components.platform.opendatahub.io/v1beta1` is the storage API. `v1alpha1` remains
served and deprecated with the same wire schema and Kubernetes `None` conversion.
The unmerged development PR's `exposure: Route` is replaced by `Gateway` (default)
and `Cluster`. Remove old development installations before installing this
revision; it does not migrate legacy Route/proxy resources from that PR.

The bootstrap ConfigMap `training-service-operator-config` is watched for changes.
It holds platform configuration separately from user configuration:

| ConfigMap key | Default / meaning |
| --- | --- |
| `distribution.name`, `distribution.version` | `Standalone`, `0.1.0`; platform supplies release identity |
| `gateway.name`, `gateway.namespace` | `data-science-gateway`, `openshift-ingress` |
| `gateway.pathPrefix` | `/training` |
| `gateway.domain` | Discovered from `GatewayConfig/default-gateway.status.domain` when empty |
| `service.image`, `trainingRuntime.image` | Chart-compatible development defaults; platform supplies released images |
| `networkPolicy.ingressFrom` | JSON list of approved pod peers, default `[]` |

`RELATED_IMAGE_ODH_TRAINING_SERVICE_IMAGE` and
`RELATED_IMAGE_ODH_TRAINING_RUNTIME_IMAGE` override the corresponding image keys;
full digest references are supported. Bootstrap values expose these as
`relatedImages.service` and `relatedImages.trainingRuntime`. The runtime image is
used for both catalog discovery and job execution. Keep it aligned with the
supported Ray/Training Hub versions. The `spec.service` entry named
`training-service` overrides API CPU/memory requests or limits; unspecified
values retain defaults. `featureGates` is reserved and has no enabled behavior.

## Gateway, authentication and isolation

`spec.exposure: Gateway` publishes `https://<gateway-domain>/training`. The shared
Gateway owns public TLS and its cluster TLS profile. The HTTPRoute strips
`/training` before forwarding to the API on 8080. API documentation, OpenAPI server
URLs and submission Location headers retain the public prefix. Streaming requests
use the API's existing timeout rather than a shorter Gateway request timeout.

No oauth-proxy is deployed. The API validates bearer tokens with TokenReview and
uses SubjectAccessReview for project permissions. Requests run under the caller's
identity; the API service account is not granted training-job permissions.

The operand NetworkPolicy permits the canonical shared Gateway pods in the
configured Gateway namespace. Additional callers need explicit pod selectors in
`networkPolicy.ingressFrom`, for example:

```yaml
networkPolicy.ingressFrom: >-
  [{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"my-platform"}},
    "podSelector":{"matchLabels":{"app.kubernetes.io/name":"training-client"}}}]
```

`spec.exposure: Cluster` removes the owned HTTPRoute before reporting readiness.
Its endpoint is `http://training-service.<namespace>.svc:8080`. It denies inbound
pod traffic until approved caller peers are configured. Both policies explicitly
allow outbound traffic for Kubernetes, backend gateways and configured storage.
Network policies complement bearer authentication and project RBAC.

OpenShift's service CA supplies the operator's metrics certificate. For a local
Kubernetes-only environment, render the bootstrap chart with `metrics.enabled=false`
or provision the configured certificate Secret. The operator needs
`get/list/watch` on `apiservers.config.openshift.io` for TLS profile resolution and
rotation; this is included in generated RBAC.

## Status and removal

Ready requires the current Deployment generation to finish rolling out and, in
Gateway mode, current HTTPRoute `Accepted` and `ResolvedRefs` conditions. Errors
clear stale readiness and endpoint status. Owned resource events and periodic
reconciliation restore deleted installation resources.

The operator persists an inventory before applying resources. Its finalizer prunes
only installation objects still controlled by this module, checks live object
UIDs before deletion, and waits for deletion to complete. It preserves customer
training jobs, model outputs, PVCs and resources replaced by another owner.

Delete the module CR and wait for finalization before removing the controller:

```bash
oc delete trainingservices.components.platform.opendatahub.io default-trainingservice --wait=true
make undeploy NAMESPACE=opendatahub
```

`make undeploy` retains the CRD. `make uninstall` explicitly removes it after all
module CRs are gone. DSC enablement/disablement still needs the platform handler
in `opendatahub-io/opendatahub-operator` (RHAI-136156); this PR supplies the module
side of that integration.

## Build and verify

```bash
make manifests generate  # generated CRDs, RBAC and deepcopy methods
make test                # unit tests and envtest lifecycle/RBAC checks
make lint
make helm-lint           # both charts
make build
make docker-build        # uses Podman; existing build definition retained
```

The existing build definition is `operator/Dockerfile`, with the **repository
root** as its build context. The image includes the shared root chart. Both the
repository's `.tekton` files and the matching templates in `odh-konflux-central`
must use `dockerfile: operator/Dockerfile`, `path-context: .`.

Tracking: [RHAI-19131](https://redhat.atlassian.net/browse/RHAI-19131),
[Training API TP](https://redhat.atlassian.net/browse/RHAISTRAT-3069).
