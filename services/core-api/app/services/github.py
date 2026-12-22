"""GitHub OAuth and REST API calls."""

from dataclasses import dataclass
from urllib.parse import urlencode

import httpx

from app.config import settings

AUTHORIZE_URL = "https://github.com/login/oauth/authorize"
TOKEN_URL = "https://github.com/login/oauth/access_token"
API_URL = "https://api.github.com"


@dataclass
class GitHubUser:
    id: int
    login: str


def redirect_uri() -> str:
    return f"{settings.public_url.rstrip('/')}/auth/callback"


def authorize_url(state: str) -> str:
    # No scope: read-only access to public data is all the service needs.
    query = {
        "client_id": settings.github_client_id,
        "redirect_uri": redirect_uri(),
        "state": state,
    }
    return f"{AUTHORIZE_URL}?{urlencode(query)}"


class GitHubError(Exception):
    """GitHub rejected the request or did not answer. The message never contains secrets."""


def _client() -> httpx.AsyncClient:
    return httpx.AsyncClient(timeout=10, headers={"Accept": "application/json"})


async def exchange_code(code: str) -> str:
    """Exchange the code from the callback for an access token."""
    data = {
        "client_id": settings.github_client_id,
        "client_secret": settings.github_client_secret.get_secret_value(),
        "code": code,
        "redirect_uri": redirect_uri(),
    }
    try:
        async with _client() as client:
            response = await client.post(TOKEN_URL, data=data)
            response.raise_for_status()
            body = response.json()
    except (httpx.HTTPError, ValueError) as error:
        raise GitHubError(f"token request failed: {type(error).__name__}") from None
    # A wrong or expired code is reported with status 200 and an "error" field.
    if "access_token" not in body:
        raise GitHubError(f"token request rejected: {body.get('error')}")
    return body["access_token"]


async def get_user(token: str) -> GitHubUser:
    try:
        async with _client() as client:
            response = await client.get(
                f"{API_URL}/user", headers={"Authorization": f"Bearer {token}"}
            )
            response.raise_for_status()
            body = response.json()
    except (httpx.HTTPError, ValueError) as error:
        raise GitHubError(f"user request failed: {type(error).__name__}") from None
    return GitHubUser(id=body["id"], login=body["login"])
