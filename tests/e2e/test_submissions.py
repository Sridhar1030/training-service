"""Prove the API creates the requested RayJob, without scheduling training."""

import json
import os
import time
import uuid
from contextlib import contextmanager

import pytest
from kubernetes import client
from kubernetes.client.exceptions import ApiException

from tests.e2e.algorithms import ALGORITHMS, DATASETS, PARAMETERS
from tests.e2e.registry import kubeconfig_client

TIMEOUT = 15


def submission(name, algorithm, queue=None):
    # The API requires positive GPU counts even for a submission-only check.
    # The referenced claim never binds, so neither head nor workers can run.
    root = f"pvc://{name}"
    payload = {
        "name": name,
        "model": {"uri": f"{root}/model/"},
        "dataset": {"uri": f"{root}/{DATASETS[algorithm]}"},
        "output": {"destination_uri": f"{root}/output/"},
        "algorithm": {"name": algorithm},
        "resources": {"num_nodes": 2 if algorithm == "lora_grpo" else 1, "gpus_per_node": 1},
    }
    if algorithm == "osft":
        payload["algorithm"]["parameters"] = PARAMETERS[algorithm].copy()
    if queue:
        payload["queue_name"] = queue
    return payload


def read_rayjob(custom, project, name):
    try:
        return custom.get_namespaced_custom_object(
            "ray.io", "v1", project, "rayjobs", name, _request_timeout=TIMEOUT
        )
    except ApiException as error:
        if error.status == 404:
            return None
        raise


def check_rayjob(job, project, payload):
    name = payload["name"]
    assert job is not None, f"Missing RayJob {project}/{name} after HTTP 202"
    meta = job["metadata"]
    assert meta["namespace"] == project and meta["name"] == name
    recorded = meta["annotations"]["training.rhoai.io/submission"]
    if json.loads(recorded) != payload:
        pytest.fail("RayJob submission annotation differs from the request", pytrace=False)
    if "queue_name" in payload:
        assert meta["labels"]["kueue.x-k8s.io/queue-name"] == payload["queue_name"]
    spec = job["spec"]
    assert bool(spec.get("entrypoint"))
    cluster = spec["rayClusterSpec"]
    workers = cluster.get("workerGroupSpecs", [])
    assert sum(group["replicas"] for group in workers) == payload["resources"]["num_nodes"] - 1
    for group in [cluster["headGroupSpec"], *workers]:
        pod = group["template"]["spec"]
        assert any(
            v.get("persistentVolumeClaim", {}).get("claimName") == name for v in pod["volumes"]
        )
    training_group = (
        workers[0] if payload["algorithm"]["name"] == "lora_grpo" else cluster["headGroupSpec"]
    )
    resources = training_group["template"]["spec"]["containers"][0]["resources"]
    assert str(resources["requests"]["nvidia.com/gpu"]) == "1"


@contextmanager
def pending_claim(core, project, name, timeout):
    # Neither dynamic provisioning nor matching a real PV is wanted. Pre-bind
    # to a unique nonexistent volume instead of changing shared queue policy.
    body = {
        "metadata": {"name": name},
        "spec": {
            "accessModes": ["ReadWriteMany"],
            "resources": {"requests": {"storage": "1Mi"}},
            "storageClassName": "",
            "volumeName": name,
        },
    }
    pvc = core.create_namespaced_persistent_volume_claim(project, body, _request_timeout=TIMEOUT)
    uid = pvc.metadata.uid
    if not uid:
        pytest.fail("Cannot clean up claim without UID", pytrace=False)
    try:
        assert pvc.spec.volume_name == name and pvc.spec.storage_class_name == ""
        assert not pvc.status or pvc.status.phase != "Bound"
        yield
    finally:
        core.delete_namespaced_persistent_volume_claim(
            name,
            project,
            body=client.V1DeleteOptions(preconditions=client.V1Preconditions(uid=uid)),
            _request_timeout=TIMEOUT,
        )

        deadline = time.monotonic() + timeout
        while True:
            try:
                current = core.read_namespaced_persistent_volume_claim(
                    name, project, _request_timeout=TIMEOUT
                )
            except ApiException as error:
                if error.status == 404:
                    break
                raise
            if current.metadata.uid != uid:
                break
            if time.monotonic() >= deadline:
                pytest.fail(f"PVC {project}/{name} still present after cleanup")
            time.sleep(1)


def exercise(api, custom, payload, timeout):
    name = payload["name"]
    path = f"{api.jobs}/{name}"
    api.request("GET", path, expected=404)
    if read_rayjob(custom, api.project, name) is not None:
        pytest.fail("Refusing to adopt an existing RayJob")
    print(f"Checking {payload['algorithm']['name']} RayJob {api.project}/{name}")
    try:
        response = api.request("POST", api.jobs, expected=202, json=payload)
        receipt = api.object(response)
        assert receipt["id"] == name and receipt["status"] == "SUBMITTED"
        assert receipt["selected_backend"] == "ray"
        assert response.headers.get("location") == api.public_path(path)
        check_rayjob(read_rayjob(custom, api.project, name), api.project, payload)
        detail = api.object(api.request("GET", path))
        assert detail["id"] == name
        if detail.get("submission") != payload:
            pytest.fail("GET did not preserve the submitted configuration", pytrace=False)
        api.find_job(name)
    except (Exception, pytest.fail.Exception):
        # Never log the job spec, annotation, exception body or free-form messages.
        try:
            job = read_rayjob(custom, api.project, name)
            status = (job or {}).get("status") or {}
            suspended = bool((job or {}).get("spec", {}).get("suspend"))
            print(
                f"RayJob present={job is not None}, suspended={suspended}, "
                f"started={bool(status.get('startTime'))}, finished={bool(status.get('endTime'))}"
            )
        except ApiException as error:
            print(f"RayJob diagnostics unavailable: Kubernetes HTTP {error.status}")
        raise
    finally:
        # Includes lost POST responses. Refuse to delete a different submission.
        deleted = api.cleanup(name, timeout, payload)
    assert deleted == 204, "Expected DELETE to accept the test-owned job"
    api.request("GET", path, expected=404)
    deadline = time.monotonic() + timeout
    while read_rayjob(custom, api.project, name) is not None:
        if time.monotonic() >= deadline:
            pytest.fail(f"RayJob {api.project}/{name} still present after DELETE")
        time.sleep(1)


@pytest.mark.parametrize("algorithm", ALGORITHMS)
def test_submission(api, pytestconfig, algorithm):
    if not pytestconfig.getoption("operator_api"):
        pytest.skip("Pass --operator-api for submission checks in a dedicated test project")
    name = "e2e-submit-" + uuid.uuid4().hex[:16]
    payload = submission(name, algorithm, os.getenv("TRAINING_SERVICE_E2E_QUEUE"))
    try:
        with kubeconfig_client() as observer:
            core = client.CoreV1Api(observer)
            custom = client.CustomObjectsApi(observer)
            timeout = pytestconfig.getoption("cleanup_timeout")
            with pending_claim(core, api.project, name, timeout):
                exercise(api, custom, payload, timeout)
    except ApiException as error:
        pytest.fail(
            f"Kubernetes HTTP {error.status} checking {api.project}/{name}; check RBAC",
            pytrace=False,
        )
