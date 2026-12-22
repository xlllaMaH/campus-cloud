import asyncio
import contextlib
import logging
from contextlib import asynccontextmanager

from fastapi import FastAPI, Request
from fastapi.responses import HTMLResponse, JSONResponse, RedirectResponse
from sqlalchemy import text
from starlette.middleware.sessions import SessionMiddleware

from app.config import settings
from app.db import engine
from app.internal import routes as internal
from app.publisher import run_publisher
from app.web import auth, pages
from app.web.errors import PageError
from app.web.templating import templates

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)


@asynccontextmanager
async def lifespan(app: FastAPI):
    publisher = asyncio.create_task(run_publisher())
    yield
    publisher.cancel()
    with contextlib.suppress(asyncio.CancelledError):
        await publisher


app = FastAPI(lifespan=lifespan, title="core-api", docs_url=None, redoc_url=None, openapi_url=None)
# A signed (not encrypted) cookie: it holds only the user id and tokens for forms.
app.add_middleware(
    SessionMiddleware,
    secret_key=settings.session_secret.get_secret_value(),
    session_cookie="paas_session",
    same_site="lax",
    https_only=settings.public_url.startswith("https://"),
)
app.include_router(internal.router)
app.include_router(auth.router)
app.include_router(pages.router)


@app.exception_handler(internal.ApiError)
async def api_error(request: Request, error: internal.ApiError) -> JSONResponse:
    return JSONResponse({"error": error.code}, status_code=error.status_code)


@app.exception_handler(PageError)
async def page_error(request: Request, error: PageError) -> HTMLResponse:
    return templates.TemplateResponse(
        request, "error.html", {"message": error.message}, status_code=error.status_code
    )


@app.exception_handler(auth.LoginRequired)
async def login_required(request: Request, error: auth.LoginRequired) -> RedirectResponse:
    return RedirectResponse("/", status_code=303)


@app.get("/health")
async def health() -> JSONResponse:
    try:
        async with engine.connect() as connection:
            await connection.execute(text("SELECT 1"))
    except Exception:
        # Driver errors are not all wrapped by SQLAlchemy (refused connection, bad password).
        logger.exception("database health check failed")
        return JSONResponse({"error": "database_unavailable"}, status_code=503)
    return JSONResponse({"status": "ok"})
