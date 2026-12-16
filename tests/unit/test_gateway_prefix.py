"""Exercise the path seen by the API after the shared Gateway rewrites /training."""

import pytest
from fastapi.testclient import TestClient
from tests.unit.test_submission import (
    FakeAuthenticator,
    FakeAuthorizer,
    RecordingSubmitter,
    _sample,
)

from training_service.main import create_app


@pytest.mark.parametrize("root_path", ["", "/training"])
@pytest.mark.parametrize("forward_prefix", [False, True])
def test_public_urls_and_submission_validation(monkeypatch, root_path, forward_prefix):
    monkeypatch.setenv("TRAINING_SERVICE_ROOT_PATH", root_path)
    application = create_app(FakeAuthenticator(), FakeAuthorizer(), RecordingSubmitter())
    client = TestClient(application)
    # The shared Gateway strips the prefix; ASGI servers may also preserve it.
    incoming = root_path if forward_prefix else ""
    path = incoming + "/api/v1/projects/team-alpha/training-jobs"
    response = client.post(
        path,
        json=_sample().model_dump(mode="json", exclude_unset=True),
        headers={"Authorization": "Bearer caller-token"},
    )
    assert response.status_code == 202, response.text
    assert response.headers["location"] == (
        root_path + "/api/v1/projects/team-alpha/training-jobs/pvc-training"
    )
    unsupported = client.post(path, content="{}", headers={"Content-Type": "text/plain"})
    assert unsupported.status_code == 415
    invalid = client.post(path, json={}, headers={"Authorization": "Bearer caller-token"})
    assert invalid.status_code == 422
    assert invalid.json()["message"].startswith("Missing required field:")
    assert client.get(incoming + "/openapi.json").json()["servers"] == [
        {"url": root_path + "/api/v1"}
    ]
    assert f"{root_path}/openapi.json" in client.get(incoming + "/docs").text
    assert client.get(incoming + "/healthz").status_code == 200
    assert client.get(incoming + "/readyz").status_code == 200
