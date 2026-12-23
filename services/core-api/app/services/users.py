"""Who may use the service."""

import uuid

from sqlalchemy.dialects.postgresql import insert
from sqlalchemy.ext.asyncio import AsyncSession

from app.config import settings
from app.crypto import encrypt
from app.models import User
from app.services.github import GitHubUser


class LoginNotAllowed(Exception):
    pass


def is_allowed(login: str) -> bool:
    # GitHub logins are case-insensitive.
    allowed = {name.strip().lower() for name in settings.allowed_github_logins.split(",")}
    return login.lower() in allowed - {""}


async def save_login(session: AsyncSession, github_user: GitHubUser, token: str) -> uuid.UUID:
    """Create or update the user. The id is the key: a login can be renamed on GitHub."""
    if not is_allowed(github_user.login):
        raise LoginNotAllowed
    values = {"login": github_user.login, "access_token": encrypt(token)}
    user_id = await session.scalar(
        insert(User)
        .values(github_id=github_user.id, **values)
        .on_conflict_do_update(index_elements=[User.github_id], set_=values)
        .returning(User.id)
    )
    await session.commit()
    return user_id
