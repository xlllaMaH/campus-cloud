"""Calls to the internal API of runtime-gateway (contracts/internal-api.md, section 3)."""

import logging

import httpx

from app.config import settings

TIMEOUT_SECONDS = 5
LOG_LINES = 200
# Lines have no length limit, so the page needs its own.
LOG_TAIL_CHARS = 200 * 1024

logger = logging.getLogger(__name__)


class GatewayUnavailable(Exception):
    pass


async def _request(method: str, path: str) -> str:
    try:
        async with httpx.AsyncClient(
            base_url=settings.gateway_internal_url,
            headers={"X-Internal-Token": settings.internal_token.get_secret_value()},
            timeout=TIMEOUT_SECONDS,
            # A proxy from the environment must not see the internal token.
            trust_env=False,
        ) as client:
            response = await client.request(method, path)
            response.raise_for_status()
            return response.text
    except httpx.HTTPError as error:
        logger.warning("gateway %s %s failed: %s", method, path, type(error).__name__)
        raise GatewayUnavailable from None


async def app_logs(slug: str) -> str:
    """Recent output of the application; empty while there is no container."""
    text = await _request("GET", f"/internal/projects/{slug}/logs?tail={LOG_LINES}")
    return text[-LOG_TAIL_CHARS:]


async def delete_project(slug: str) -> None:
    """Stop and remove the containers of a project."""
    await _request("DELETE", f"/internal/projects/{slug}")
