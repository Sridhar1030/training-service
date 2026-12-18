# Training Service operator E2E

Run from the repository root against an **existing RHOAI installation**. These targets
do not install Helm, the operator or a CI pipeline. The normal target never changes the
platform-managed TrainingService.

## Prerequisites

- Go as specified in `operator/go.mod`, uv, and a current kubeconfig for the target
  cluster. The v1beta1 TrainingService, operator, Training API, Gateway API and KubeRay
  (including admission webhooks) must work. The API image must implement queue discovery and all five
  submission profiles, including embedding_sft. Runtime discovery alone does not
  guarantee the API can submit an algorithm.
- The kubeconfig identity needs read access to the CR, operator Deployment and ConfigMap,
  operand inventory (including cluster RBAC), HTTPRoute, pods, logs and events. Namespace
  discovery lists Deployments across namespaces; set `TRAINING_SERVICE_E2E_OPERATOR_NAMESPACE`
  to avoid that list. The applications namespace comes from the CR, manager or inventory;
  override it with `TRAINING_SERVICE_E2E_APPLICATIONS_NAMESPACE`.
- Use a dedicated project. The kubeconfig identity must be able to get RayJobs and
  create/get/delete PVCs there. Separately, inject `TRAINING_SERVICE_TOKEN` from a secret
  for a scoped API caller. The caller needs `get` on the test namespace itself (job
  listing checks that it exists), read access to PVCs and RayClusters, queue discovery,
  and `create/get/list/delete` on RayJobs. The operator API target does not fall back
  to the current login token.
- If the API discovers an active MLflow server, expose the test project as an MLflow
  workspace. Grant the caller and the project's service-account group experiment access
  **in that project only**. The caller also needs `get/create/patch/delete` on ConfigMaps
  for tracking reservations and `patch` on RayJobs for finalizer cleanup. These checks
  apply even though training never starts. See [MLflow setup](../../docs/metrics.md#platform-setup).
- Use a reachable, trusted Gateway. Discovery reads `default-trainingservice.status.endpoint`,
  preserving the path (normally `/training`). Set `TRAINING_SERVICE_CA_BUNDLE` for a private
  CA or `TRAINING_SERVICE_URL` to override the endpoint on the same cluster, without
  `/api/v1`. For Cluster exposure, forward the Service with
  `oc -n <applications-namespace> port-forward svc/training-service 8080:8080` and set
  `TRAINING_SERVICE_URL=http://127.0.0.1:8080`. Authenticated HTTP is loopback-only.

## Installed module

```sh
export TRAINING_SERVICE_PROJECT=my-test-project
# Set TRAINING_SERVICE_E2E_QUEUE if an explicit LocalQueue is required.
make -C operator test-e2e

# Run either suite or select a single case:
make -C operator test-e2e-operator
make -C operator test-e2e-api
make -C operator test-e2e-operator GO_E2E_ARGS='-run TestFoundation/ConfiguredImages'
make -C operator test-e2e-api E2E_ARGS='tests/e2e/test_submissions.py::test_submission[lora_sft]'
```

The five read-only Go cases check operator/CR/operand readiness, images, ownership and
RBAC, resource projection and exposure (Gateway HTTPRoute or Cluster). Image expectations
use manager related images and operator config. To pin expected builds, set
`TRAINING_SERVICE_E2E_OPERATOR_IMAGE`, `TRAINING_SERVICE_E2E_SERVICE_IMAGE` and/or
`TRAINING_SERVICE_RUNTIME_IMAGE`.

The 13 pytest cases cover authentication, job listing, discovery, queues and five
submissions: sft, osft, lora_sft, lora_grpo and embedding_sft. Each submission checks
HTTP 202, the RayJob and configuration, GET/list, DELETE and disappearance. This is
**not a training run**. The API requires positive GPU requests. Each case references
a unique PVC pre-bound to a nonexistent volume with dynamic provisioning disabled,
so training pods cannot start. No GPU, model, dataset or real storage is needed.
Use a test queue without GPU capacity where possible: a pending job can temporarily
reserve quota. Cleanup verifies the submission and PVC UID before deleting resources.
If interrupted, inspect only the reported project and `e2e-submit-*` name.

For existing full HTTP or opt-in training checks, use the [API guide](../../tests/e2e/README.md)
with the published URL, not the deploy target. Those checks have separate prerequisites.

## Disposable cluster only

**Never run this target on a platform-managed installation.** Use a standalone operator
with its dependencies, an existing empty applications namespace and no TrainingService.
The caller must be allowed to manage the singleton and delete the test-owned Service.
Verify the current context and supply the expected API server URL independently.

```sh
TRAINING_SERVICE_E2E_ALLOW_MUTATION=1 \
TRAINING_SERVICE_E2E_CLUSTER=https://api.disposable.example:6443 \
make -C operator test-e2e-disposable
```

Each case creates its own singleton and refuses to adopt an existing one. Cases change
exposure, reconcile resources, trigger and recover from a render failure, repair a
deleted Service and check operand cleanup/recreation. Use `GO_E2E_ARGS='-run TestDisposableExposure'`
to select one. Failure diagnostics are bounded and omit free-form log messages.

## Read-only upgrade checks

Use the same cluster and a new absolute state file. The upgrade itself is external.

```sh
export TRAINING_SERVICE_E2E_UPGRADE_FILE="$(mktemp -d)/before.json"
make -C operator test-e2e-upgrade-pre
# Upgrade to a different manager image, then:
make -C operator test-e2e-upgrade-post
```

Both phases require readiness. Post-upgrade checks the manager image changed and
the CR UID and spec digest stayed the same.
