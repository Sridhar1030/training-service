# training-service-operator

Module operator for the **Training API** (Training as a Service) in
Red Hat OpenShift AI. Owning team: AIP Fine Tuning (Jira: RHAI / Fine Tuning).

Parent STRAT: [RHAISTRAT-3069](https://redhat.atlassian.net/browse/RHAISTRAT-3069) —
Training API Technology Preview (RHOAI 3.7 GA). Approved RFE:
[RHAIRFE-3686](https://redhat.atlassian.net/browse/RHAIRFE-3686).

## What this operator does

The Training API is promoted from Developer Preview (standalone Helm
deployment, [opendatahub-io/training-service](https://github.com/opendatahub-io/training-service))
to Technology Preview in RHOAI 3.7, which requires it to ship as a module
operator managed through the RHOAI DataScienceCluster.

This operator owns the lifecycle of the Training API operand (REST service
deployment, service, route, RBAC) in the applications namespace.

**Design note:** the `TrainingService` CR is an *operational configuration
singleton* following the modular operator pattern used by
`odh-trainer-operator` — it does **not** represent a training job. Users
submit training jobs through the Training API REST surface; the service fans
out to the configured backends (RayJob today, TrainJob in the future), which
remain owned by their respective operators.

The CRD is `TrainingService` in `components.platform.opendatahub.io/v1alpha1`,
cluster-scoped, singleton name `default-trainingservice` (enforced by CRD
validation), with `spec.appNamespace`, `spec.featureGates` and
`spec.service` resource configuration.

## Status: scaffold

This repository is scaffolded but the operand deployment is not implemented
yet — see `deployOperand` in
`internal/controller/trainingservice_controller.go`. Until it lands, the
reconciler reports `Ready=False` with reason `OperandDeploymentNotImplemented`.

## Development

Requirements: Go 1.26, podman or docker, make. Run from the `operator/` directory.

```bash
make build        # build the manager binary (runs generate + vet)
make test-unit    # same cluster-free unit tests as PR CI
make lint         # golangci-lint
make manifests    # regenerate CRDs and RBAC after API changes
make docker-build # build the operator image
```

Use `make test-unit` for the unit CI gate. It includes the manager command
package and uses Go's race detector, which requires a C compiler; it does not
download envtest assets. The broader local `make test` target regenerates
manifests and code, prepares envtest assets, and writes a coverage report.

Reference implementation for the module operator pattern:
[trainer/rhoai/operator](https://github.com/opendatahub-io/trainer/tree/main/rhoai/operator).
Platform framework:
[odh-platform-utilities](https://github.com/opendatahub-io/odh-platform-utilities).

Konflux build pipelines live in the repository root under
`.tekton/odh-training-service-operator-*.yaml` and build with `operator/` as
the context.

## Layout

```
api/v1alpha1/          TrainingService CRD types
cmd/main.go            operator entrypoint
internal/controller/   TrainingService reconciler (operand deployment seam)
internal/tls/          cluster TLS profile integration (metrics/webhook)
config/                kustomize deployment manifests
manifests/             operand manifests (to be populated)
```
