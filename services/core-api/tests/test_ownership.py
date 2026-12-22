"""One user must not see or change the project of another."""

import uuid

import pytest
from conftest import CSRF_TOKEN
from sqlalchemy import func, select

from app.crypto import decrypt_env, encrypt, encrypt_env
from app.models import BuildLog, Deployment, Project, User


@pytest.fixture
async def users_and_project(session):
    alice = User(github_id=1, login="alice", access_token=encrypt("token"))
    bob = User(github_id=2, login="bob", access_token=encrypt("token"))
    session.add_all([alice, bob])
    await session.flush()
    project = Project(
        owner_id=alice.id,
        repo_full_name="alice/app",
        default_branch="main",
        slug="alice-app",
        port=8000,
        dockerfile_path="Dockerfile",
        env=encrypt_env({"TOKEN": "alice-env-value"}),
        webhook_secret="alice-webhook-secret",
    )
    session.add(project)
    await session.commit()
    return alice, bob, project


async def test_project_page_is_only_for_the_owner(client, login, users_and_project):
    alice, bob, project = users_and_project

    login(alice)
    response = await client.get(f"/projects/{project.id}")
    assert response.status_code == 200
    assert "alice-webhook-secret" in response.text

    login(bob)
    for project_id in (project.id, uuid.uuid4(), "not-a-uuid"):
        response = await client.get(f"/projects/{project_id}")
        assert response.status_code == 404
        assert "alice" not in response.text


async def test_settings_can_be_changed_only_by_the_owner(client, session, login, users_and_project):
    alice, bob, project = users_and_project
    url = f"/projects/{project.id}/settings"
    form = {"csrf_token": CSRF_TOKEN, "port": "9000", "dockerfile_path": "app/Dockerfile"}

    login(bob)
    assert (await client.post(url, data=form | {"env": "STOLEN=1"})).status_code == 404
    await session.refresh(project)
    assert project.port == 8000

    login(alice)
    assert (await client.post(url, data=form | {"env": "NEW=1"})).status_code == 303
    await session.refresh(project)
    assert (project.port, project.dockerfile_path) == (9000, "app/Dockerfile")
    assert decrypt_env(project.env) == {"NEW": "1"}


async def test_deploy_only_by_the_owner(client, session, login, users_and_project):
    alice, bob, project = users_and_project

    login(bob)
    response = await client.post(f"/projects/{project.id}/deploy", data={"csrf_token": CSRF_TOKEN})
    assert response.status_code == 404
    assert response.text.count("Проект не найден") == 1
    assert await session.scalar(select(func.count()).select_from(Deployment)) == 0


async def test_deployment_page_is_only_for_the_owner(client, session, login, users_and_project):
    alice, bob, project = users_and_project
    deployment = Deployment(project_id=project.id, commit_sha="a" * 40)
    bobs = Project(
        owner_id=bob.id,
        repo_full_name="bob/app",
        default_branch="main",
        slug="bob-app",
        port=8000,
        dockerfile_path="Dockerfile",
        env=encrypt_env({}),
        webhook_secret="bob-webhook-secret",
    )
    session.add_all([deployment, bobs])
    await session.flush()
    session.add(BuildLog(deployment_id=deployment.id, seq=1, chunk="<script>secret</script>"))
    await session.commit()
    own = f"/projects/{project.id}/deployments/{deployment.id}"

    login(alice)
    for url in (own, f"{own}/status"):
        response = await client.get(url)
        assert response.status_code == 200
        assert "&lt;script&gt;secret" in response.text
        assert "<script>secret" not in response.text

    login(bob)
    # Directly, and through a project that does belong to bob.
    for url in (own, f"/projects/{bobs.id}/deployments/{deployment.id}"):
        for path in (url, f"{url}/status"):
            response = await client.get(path)
            assert response.status_code == 404
            assert "secret" not in response.text


async def test_project_can_be_deleted_only_by_the_owner(
    client, session, login, users_and_project, gateway_calls
):
    alice, bob, project = users_and_project
    url = f"/projects/{project.id}/delete"
    count = select(func.count()).select_from(Project)

    login(bob)
    assert (await client.post(url, data={"csrf_token": CSRF_TOKEN})).status_code == 404
    assert await session.scalar(count) == 1
    assert gateway_calls == []

    login(alice)
    assert (await client.post(url, data={"csrf_token": CSRF_TOKEN})).status_code == 303
    assert await session.scalar(count) == 0
    assert gateway_calls == [("DELETE", "/internal/projects/alice-app")]
