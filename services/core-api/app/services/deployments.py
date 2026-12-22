"""Deployment rules: status transitions and build logs."""

import uuid

from sqlalchemy import delete, func, select
from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.ext.asyncio import AsyncSession

from app.models import FINAL_STATUSES, BuildLog, Deployment, Project, Status


class DeploymentNotFound(Exception):
    pass


class DeploymentFinished(Exception):
    pass


class ProjectNotFound(Exception):
    pass


class NoReadyDeployment(Exception):
    pass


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
