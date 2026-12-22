"""CSRF protection: student apps live on neighbouring subdomains, so SameSite is not enough."""

import hmac
import secrets

from fastapi import Request

from app.web.errors import PageError

FIELD = "csrf_token"


def new_token() -> str:
    return secrets.token_urlsafe(32)


async def require_csrf(request: Request) -> None:
    """Dependency for every POST form."""
    expected = request.session.get(FIELD, "")
    received = (await request.form()).get(FIELD, "")
    if not (
        expected
        and isinstance(received, str)
        and hmac.compare_digest(received.encode(), expected.encode())
    ):
        raise PageError(403, "Форма устарела. Обновите страницу и попробуйте снова.")
