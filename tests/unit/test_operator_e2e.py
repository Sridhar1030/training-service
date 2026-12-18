"""Offline checks for the installed-module pytest entry point."""

from types import SimpleNamespace
from unittest.mock import Mock

import httpx
import pytest
from kubernetes import client
from tests.e2e.algorithms import ALGORITHMS
from tests.e2e.conftest import LiveAPI
from tests.e2e.support import service_url
from tests.e2e.test_submissions import check_rayjob, pending_claim, submission
from tests.unit.test_submission import FakeCoreApi, _catalog_with_embedding_sft

from training_service import jobs, kueue_preflight
from training_service.auth import CallerIdentity
from training_service_api.models.create_job_request import CreateJobRequest


@pytest.mark.parametrize("prefix", ["", "/training", "/custom/api/"])
def test_gateway_path(prefix):
    origin = service_url("https://gateway.example" + prefix)
    with httpx.Client(
        base_url=origin, transport=httpx.MockTransport(lambda req: httpx.Response(200))
    ) as http:
        api = LiveAPI(http, "team")
        expected = prefix.rstrip("/") + "/api/v1/projects/team/training-jobs"
        assert api.request("GET", api.jobs).request.url.path == expected
        assert api.public_path(api.jobs + "/job") == expected + "/job"
        with pytest.raises(pytest.fail.Exception):
            api.request("GET", "https://other.example/api/v1")


@pytest.mark.parametrize(
    "url",
    [
        "http://gateway/training",
        "https://user@gateway/training",
        "https://gateway/training?x=y",
        "https://gateway/training#x",
        "https://gateway/training/api/v1",
        "https://gateway/../training",
    ],
)
def test_invalid_url(url):
    with pytest.raises(ValueError):
        service_url(url)


@pytest.mark.parametrize("algorithm", ALGORITHMS)
def test_submission_matches_actual_sdk_manifest(algorithm, monkeypatch, tmp_path):
    from codeflare_sdk.vendored.python_client.kuberay_cluster_api import RayClusterApi
    from codeflare_sdk.vendored.python_client.kuberay_job_api import RayjobApi

    _catalog_with_embedding_sft(monkeypatch, tmp_path)
    for cls in (RayjobApi, RayClusterApi):
        monkeypatch.setattr(cls, "__init__", lambda self: setattr(self, "kube_config", None))
    monkeypatch.setattr(kueue_preflight, "default_queue", lambda *_: None)
    monkeypatch.setattr(client, "CoreV1Api", lambda *args: FakeCoreApi())
    caller = jobs._CallerApiClient(client.Configuration())
    monkeypatch.setattr(jobs, "_caller_api_client", lambda _: caller)
    created = []

    def capture(self, **kwargs):
        created.append(caller.sanitize_for_serialization(kwargs["body"]))
        return kwargs["body"]

    monkeypatch.setattr(client.CustomObjectsApi, "create_namespaced_custom_object", capture)
    payload = submission("e2e-submit-example", algorithm)
    jobs.CodeFlareJobBackend("quay.io/example/ray:2.58.0")._submit_sync(
        "team", CreateJobRequest.model_validate(payload), CallerIdentity("test", None, ()), "test"
    )
    assert len(created) == 1
    check_rayjob(created[0], "team", payload)


def test_unbound_fixture_cleanup_after_failure():
    core = Mock()
    core.read_namespaced_persistent_volume_claim.side_effect = client.ApiException(status=404)
    core.create_namespaced_persistent_volume_claim.return_value = SimpleNamespace(
        metadata=SimpleNamespace(uid="owned"),
        status=None,
        spec=SimpleNamespace(volume_name="e2e-test", storage_class_name=""),
    )
    with pytest.raises(RuntimeError, match="interrupted"):
        with pending_claim(core, "team", "e2e-test", 1):
            raise RuntimeError("interrupted")
    spec = core.create_namespaced_persistent_volume_claim.call_args.args[1]["spec"]
    assert spec["storageClassName"] == "" and spec["volumeName"] == "e2e-test"
    assert (
        core.delete_namespaced_persistent_volume_claim.call_args.kwargs["body"].preconditions.uid
        == "owned"
    )


def test_cleanup_retries_mlflow_finalization(monkeypatch):
    monkeypatch.setattr("tests.e2e.conftest.POLL_SECONDS", 0)
    payload = {"name": "owned"}
    detail = httpx.Response(200, json={"submission": payload})
    api = LiveAPI(None, "team")
    api.request = Mock(
        side_effect=[
            detail,
            httpx.Response(503, json={"code": "metrics_unavailable"}),
            detail,
            httpx.Response(204),
            httpx.Response(404),
        ]
    )
    assert api.cleanup("owned", 5, payload) == 204
    assert [c.args[0] for c in api.request.call_args_list] == [
        "GET",
        "DELETE",
        "GET",
        "DELETE",
        "GET",
    ]


def test_cleanup_does_not_retry_unrelated_503():
    api = LiveAPI(None, "team")
    api.request = Mock(
        side_effect=[
            httpx.Response(200, json={"submission": {"name": "owned"}}),
            httpx.Response(503, json={"code": "authorization_unavailable"}),
        ]
    )
    with pytest.raises(pytest.fail.Exception, match="non-retryable"):
        api.cleanup("owned", 5, {"name": "owned"})
