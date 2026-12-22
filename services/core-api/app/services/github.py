"""GitHub OAuth and REST API calls."""

from dataclasses import dataclass
from typing import Any
from urllib.parse import quote, urlencode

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


class TokenRevoked(GitHubError):
    """The user has to log in again."""


class NotFound(GitHubError):
    pass


@dataclass
class Repository:
    full_name: str
    default_branch: str
    private: bool
    owner_id: int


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


async def _get(token: str, path: str) -> Any:
    """GET a REST API resource on behalf of the user."""
    try:
        async with _client() as client:
            response = await client.get(
                f"{API_URL}{path}", headers={"Authorization": f"Bearer {token}"}
            )
            if response.status_code == 401:
                raise TokenRevoked("token rejected")
            if response.status_code == 404:
                raise NotFound(f"not found: {path}")
            response.raise_for_status()
            return response.json()
    except (httpx.HTTPError, ValueError) as error:
        raise GitHubError(f"request {path} failed: {type(error).__name__}") from None


def _repository(body: dict[str, Any]) -> Repository:
    return Repository(
        full_name=body["full_name"],
        default_branch=body["default_branch"],
        private=body["private"],
        owner_id=body["owner"]["id"],
    )


async def get_user(token: str) -> GitHubUser:
    body = await _get(token, "/user")
    return GitHubUser(id=body["id"], login=body["login"])


async def list_repositories(token: str) -> list[Repository]:
    """The user's own public repositories, recently updated first. One page is enough for MVP."""
    query = "visibility=public&affiliation=owner&sort=updated&per_page=100"
    return [_repository(item) for item in await _get(token, f"/user/repos?{query}")]


async def get_repository(token: str, full_name: str) -> Repository:
    return _repository(await _get(token, f"/repos/{quote(full_name)}"))


async def latest_commit(token: str, full_name: str, branch: str) -> str:
    """SHA of the head of a branch."""
    body = await _get(token, f"/repos/{quote(full_name)}/commits/{quote(branch)}")
    return body["sha"]
