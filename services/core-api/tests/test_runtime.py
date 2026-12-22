from datetime import UTC, datetime, timedelta

from app.crypto import encrypt, encrypt_env
from app.models import Deployment, Project, Status, User


async def test_runtime_returns_newest_ready_not_failed(client, session):
    user = User(github_id=1, login="student", access_token=encrypt("token"))
    session.add(user)
    await session.flush()
    project = Project(
        owner_id=user.id,
        repo_full_name="student/app",
        default_branch="main",
        slug="hello",
        port=8000,
        dockerfile_path="Dockerfile",
        env=encrypt_env({"GREETING": "hi"}),
        webhook_secret="secret",
    )
    session.add(project)
    await session.flush()

    start = datetime.now(UTC)
    history = [("old", Status.READY), ("new", Status.READY), ("broken", Status.FAILED)]
    for minute, (tag, status) in enumerate(history):
        session.add(
            Deployment(
                project_id=project.id,
                commit_sha="0" * 40,
                status=status,
                image=f"localhost:5001/hello:{tag}" if status == Status.READY else None,
                created_at=start + timedelta(minutes=minute),
            )
        )
    await session.commit()

    response = await client.get(
        "/internal/runtime/hello", headers={"X-Internal-Token": "test-token"}
    )

    assert response.status_code == 200
    assert response.json()["image"] == "localhost:5001/hello:new"
    assert response.json()["env"] == {"GREETING": "hi"}
