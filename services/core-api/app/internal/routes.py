"""Internal API used by build-service and runtime-gateway, see contracts/internal-api.md."""

import hmac
import uuid
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Request, Response
from pydantic import BaseModel, ValidationError
from sqlalchemy.ext.asyncio import AsyncSession

from app.config import settings
from app.crypto import decrypt_env
from app.db import get_session
from app.internal.schemas import LogChunk, RuntimeTarget, StatusUpdate
from app.services import deployments


class ApiError(Exception):
    def __init__(self, status_code: int, code: str) -> None:
        self.status_code = status_code
        self.code = code


def require_token(x_internal_token: Annotated[str, Header()] = "") -> None:
    expected = settings.internal_token.get_secret_value()
    # Bytes: compare_digest rejects non-ASCII strings with an exception.
    if not hmac.compare_digest(x_internal_token.encode(), expected.encode()):
        raise ApiError(401, "unauthorized")


def deployment_id_from_path(deployment_id: str) -> uuid.UUID:
    try:
        return uuid.UUID(deployment_id)
    except ValueError:
        raise ApiError(404, "deployment_not_found") from None


def json_body[Model: BaseModel](model: type[Model]):
    """Parse the body in a dependency.

    A body declared as a parameter is decoded by FastAPI before any dependency runs, so a request
    without a token could get 422 instead of 401.
    """

    async def parse(request: Request) -> Model:
        try:
            return model.model_validate_json(await request.body())
        except ValidationError:
            raise ApiError(422, "invalid_request") from None

    return Depends(parse)


DeploymentId = Annotated[uuid.UUID, Depends(deployment_id_from_path)]
Session = Annotated[AsyncSession, Depends(get_session)]

router = APIRouter(prefix="/internal", dependencies=[Depends(require_token)])


@router.post("/deployments/{deployment_id}/status")
async def post_status(
    deployment_id: DeploymentId,
    session: Session,
    body: Annotated[StatusUpdate, json_body(StatusUpdate)],
) -> dict[str, str]:
    try:
        await deployments.set_status(session, deployment_id, body.status, body.image, body.error)
    except deployments.DeploymentNotFound:
        raise ApiError(404, "deployment_not_found") from None
    except deployments.DeploymentFinished:
        raise ApiError(409, "deployment_finished") from None
    return {"status": body.status}


@router.post("/deployments/{deployment_id}/logs", status_code=204)
async def post_log(
    deployment_id: DeploymentId,
    session: Session,
    body: Annotated[LogChunk, json_body(LogChunk)],
) -> Response:
    try:
        await deployments.add_log(session, deployment_id, body.seq, body.chunk)
    except deployments.DeploymentNotFound:
        raise ApiError(404, "deployment_not_found") from None
    return Response(status_code=204)


@router.get("/runtime/{slug}")
async def get_runtime(slug: str, session: Session) -> RuntimeTarget:
    try:
        project, deployment = await deployments.runtime_target(session, slug)
    except deployments.ProjectNotFound:
        raise ApiError(404, "project_not_found") from None
    except deployments.NoReadyDeployment:
        raise ApiError(409, "no_ready_deployment") from None
    return RuntimeTarget(
        project_id=project.id,
        slug=project.slug,
        deployment_id=deployment.id,
        image=deployment.image,
        port=project.port,
        env=decrypt_env(project.env),
    )
