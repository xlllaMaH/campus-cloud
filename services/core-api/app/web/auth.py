"""Login with GitHub, the current user, logout."""

import hmac
import logging
import secrets
import uuid
from typing import Annotated

from fastapi import APIRouter, Depends, Request
from fastapi.responses import RedirectResponse
from sqlalchemy.ext.asyncio import AsyncSession

from app.db import get_session
from app.models import User
from app.services import github, users
from app.web import csrf
from app.web.errors import PageError

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/auth")

Session = Annotated[AsyncSession, Depends(get_session)]


class LoginRequired(Exception):
    pass


def _not_allowed(request: Request) -> PageError:
    request.session.clear()
    return PageError(403, "Этому аккаунту GitHub доступ не открыт.")


async def optional_user(request: Request, session: Session) -> User | None:
    user_id = request.session.get("user_id")
    if user_id is None:
        return None
    user = await session.get(User, uuid.UUID(user_id))
    if user is None:
        request.session.clear()
        return None
    # Checked on every request: a login removed from the list loses access at once.
    if not users.is_allowed(user.login):
        raise _not_allowed(request)
    return user


async def require_user(user: Annotated[User | None, Depends(optional_user)]) -> User:
    if user is None:
        raise LoginRequired
    return user


@router.get("/login")
async def login(request: Request) -> RedirectResponse:
    state = secrets.token_urlsafe(32)
    request.session["oauth_state"] = state
    return RedirectResponse(github.authorize_url(state), status_code=303)


@router.get("/callback")
async def callback(
    request: Request, session: Session, code: str = "", state: str = ""
) -> RedirectResponse:
    # One-time value: it proves that this browser started the login.
    expected = request.session.pop("oauth_state", "")
    if not (expected and hmac.compare_digest(state.encode(), expected.encode())):
        raise PageError(400, "Вход не удался: неверный параметр state. Начните вход заново.")
    if not code:  # the user pressed "Cancel" on GitHub
        raise PageError(400, "Вход отменён.")
    try:
        token = await github.exchange_code(code)
        user_id = await users.save_login(session, await github.get_user(token), token)
    except github.GitHubError as error:
        logger.warning("login failed: %s", error)
        raise PageError(502, "GitHub не подтвердил вход. Попробуйте ещё раз.") from None
    except users.LoginNotAllowed:
        raise _not_allowed(request) from None
    # A fresh session, nothing from before the login survives.
    request.session.clear()
    request.session["user_id"] = str(user_id)
    request.session[csrf.FIELD] = csrf.new_token()
    return RedirectResponse("/", status_code=303)


@router.post("/logout", dependencies=[Depends(csrf.require_csrf)])
async def logout(request: Request) -> RedirectResponse:
    request.session.clear()
    return RedirectResponse("/", status_code=303)
