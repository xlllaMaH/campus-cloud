"""Deployment rules: status transitions and build logs."""

import uuid
from collections.abc import Sequence
from datetime import timedelta

from sqlalchemy import delete, func, select, update
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.ext.asyncio import AsyncSession

from app.crypto import decrypt
from app.models import FINAL_STATUSES, BuildLog, Deployment, Project, Status, User
from app.services import github
from app.services.projects import ProjectNotFound

LOG_TAIL_BYTES = 200 * 1024
# Longer than BUILD_TIMEOUT of build-service, with room for waiting in the queue.
STALE_AFTER = timedelta(minutes=20)
STALE_ERROR = "Сборка не ответила за 20 минут. Запустите Deploy ещё раз."


class DeploymentNotFound(Exception):
    pass


class DeploymentFinished(Exception):
    pass


class NoReadyDeployment(Exception):
    pass


class DeployInProgress(Exception):
    pass


class NothingToDeploy(Exception):
    """The repository or its default branch cannot be read."""


async def deploy_latest(session: AsyncSession, user: User, project: Project) -> Deployment:
    """Queue the last commit of the default branch; the publisher sends the job."""
    token = decrypt(user.access_token)
    try:
        repository = await github.get_repository(token, project.repo_full_name)
        sha = await github.latest_commit(token, repository.full_name, repository.default_branch)
    except github.TokenRevoked:
        raise
    except github.GitHubError as error:
        raise NothingToDeploy from error
    if repository.private:
        raise NothingToDeploy
    # The branch may have been renamed; webhooks and the next deploy need the current one.
    project.default_branch = repository.default_branch
    # The lock on the project makes a double click wait here, so only one of the two passes.
    await session.execute(select(Project.id).where(Project.id == project.id).with_for_update())
    unfinished = await session.scalar(
        select(Deployment.id)
        .where(Deployment.project_id == project.id, Deployment.status.not_in(FINAL_STATUSES))
        .limit(1)
    )
    if unfinished is not None:
        await session.commit()
        raise DeployInProgress
    deployment = Deployment(project_id=project.id, commit_sha=sha)
    session.add(deployment)
    await session.commit()
    return deployment


async def history(session: AsyncSession, project: Project) -> Sequence[Deployment]:
    return (
        await session.scalars(
            select(Deployment)
            .where(Deployment.project_id == project.id)
            .order_by(Deployment.created_at.desc())
            .limit(20)
        )
    ).all()


async def get_deployment(session: AsyncSession, project: Project, deployment_id: str) -> Deployment:
    """A deployment is looked up only inside a project the caller has already been checked for."""
    try:
        key = uuid.UUID(deployment_id)
    except ValueError:
        raise DeploymentNotFound from None
    deployment = await session.scalar(
        select(Deployment).where(Deployment.id == key, Deployment.project_id == project.id)
    )
    if deployment is None:
        raise DeploymentNotFound
    return deployment


async def log_tail(session: AsyncSession, deployment: Deployment) -> str:
    """The last LOG_TAIL_BYTES of the build log."""
    # Bytes in this chunk and all newer ones; older chunks are not even read.
    newer = func.sum(func.octet_length(BuildLog.chunk)).over(order_by=BuildLog.seq.desc())
    size = func.octet_length(BuildLog.chunk)
    chunks = (
        select(BuildLog.seq, BuildLog.chunk, (newer - size).label("after"))
        .where(BuildLog.deployment_id == deployment.id)
        .subquery()
    )
    query = select(chunks.c.chunk).where(chunks.c.after < LOG_TAIL_BYTES).order_by(chunks.c.seq)
    text = "".join(await session.scalars(query))
    # The cut may split a character; the broken half is dropped.
    return text.encode()[-LOG_TAIL_BYTES:].decode(errors="ignore")


async def fail_stale(session: AsyncSession) -> Sequence[uuid.UUID]:
    """Give up on deployments that no builder is going to finish.

    Time counts from the start of the build, or from creation while still queued. A status that
    arrives later gets 409, and the sender drops the job.
    """
    since = func.coalesce(Deployment.started_at, Deployment.created_at)
    ids = (
        await session.scalars(
            update(Deployment)
            .where(Deployment.status.not_in(FINAL_STATUSES), since < func.now() - STALE_AFTER)
            .values(status=Status.FAILED, error=STALE_ERROR, finished_at=func.now())
            .returning(Deployment.id)
        )
    ).all()
    await session.commit()
    return ids


def _clean(text: str) -> str:
    # PostgreSQL does not accept NUL characters in text columns.
    return text.replace("\x00", "")


async def set_status(
    session: AsyncSession,
    deployment_id: uuid.UUID,
    status: Status,
    image: str | None = None,
    error: str | None = None,
) -> None:
    # The row lock makes concurrent requests wait, so both cannot pass the final status check.
    deployment = await session.get(Deployment, deployment_id, with_for_update=True)
    if deployment is None:
        raise DeploymentNotFound
    if deployment.status in FINAL_STATUSES:
        raise DeploymentFinished

    deployment.status = status
    if status == Status.BUILDING:
        # A redelivered job starts over, its log numbering starts from 1 again.
        deployment.started_at = func.now()
        await session.execute(delete(BuildLog).where(BuildLog.deployment_id == deployment_id))
    else:
        deployment.finished_at = func.now()
        if status == Status.READY:
            deployment.image = image
        else:
            deployment.error = _clean(error)
    await session.commit()


async def add_log(session: AsyncSession, deployment_id: uuid.UUID, seq: int, chunk: str) -> None:
    # A shared lock: log chunks do not block each other, but the status cannot change meanwhile.
    deployment = await session.get(Deployment, deployment_id, with_for_update={"read": True})
    if deployment is None:
        raise DeploymentNotFound
    if deployment.status not in FINAL_STATUSES:
        await session.execute(
            insert(BuildLog)
            .values(deployment_id=deployment_id, seq=seq, chunk=_clean(chunk))
            .on_conflict_do_nothing()
        )
    await session.commit()


async def runtime_target(session: AsyncSession, slug: str) -> tuple[Project, Deployment]:
    """What the gateway should run: the most recently created deployment that is ready."""
    project = await session.scalar(select(Project).where(Project.slug == slug))
    if project is None:
        raise ProjectNotFound
    deployment = await session.scalar(
        select(Deployment)
        .where(Deployment.project_id == project.id, Deployment.status == Status.READY)
        .order_by(Deployment.created_at.desc())
        .limit(1)
    )
    if deployment is None:
        raise NoReadyDeployment
    return project, deployment
