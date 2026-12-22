"""HTML pages of the dashboard."""

from typing import Annotated

from fastapi import APIRouter, Depends, Request
from fastapi.responses import HTMLResponse

from app.models import User
from app.web.auth import optional_user
from app.web.templating import templates

router = APIRouter()


@router.get("/")
async def home(
    request: Request, user: Annotated[User | None, Depends(optional_user)]
) -> HTMLResponse:
    return templates.TemplateResponse(request, "home.html", {"user": user})
