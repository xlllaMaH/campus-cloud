import asyncio
import contextlib
import logging
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import FastAPI, Request
from fastapi.responses import HTMLResponse, JSONResponse, RedirectResponse, Response
from fastapi.staticfiles import StaticFiles
from sqlalchemy import text
from starlette.middleware.sessions import SessionMiddleware

from app.config import settings
from app.db import engine
from app.internal import routes as internal
from app.publisher import run_publisher
from app.services import github
from app.watchdog import run_watchdog
from app.web import auth, pages
from app.web.errors import PageError
from app.web.templating import templates

logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s: %(message)s")
logger = logging.getLogger(__name__)

# Only our own files may be loaded, and other sites cannot put the dashboard in a frame.
CONTENT_SECURITY_POLICY = "default-src 'self'; frame-ancestors 'none'"


@asynccontextmanager
async def lifespan(app: FastAPI):
    tasks = [asyncio.create_task(run_publisher()), asyncio.create_task(run_watchdog())]
    yield
    for task in tasks:
        task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await task


app = FastAPI(lifespan=lifespan, title="core-api", docs_url=None, redoc_url=None, openapi_url=None)
# A signed (not encrypted) cookie: it holds only the user id and tokens for forms.
app.add_middleware(
    SessionMiddleware,
    secret_key=settings.session_secret.get_secret_value(),
    session_cookie="paas_session",
    same_site="lax",
    https_only=settings.public_url.startswith("https://"),
)


@app.middleware("http")
async def security_headers(request: Request, call_next):
    response = await call_next(request)
    response.headers["Content-Security-Policy"] = CONTENT_SECURITY_POLICY
    return response


app.mount("/static", StaticFiles(directory=Path(__file__).parent / "static"), name="static")
app.include_router(internal.router)
app.include_router(auth.router)
app.include_router(pages.router)


@app.exception_handler(internal.ApiError)
async def api_error(request: Request, error: internal.ApiError) -> JSONResponse:
    return JSONResponse({"error": error.code}, status_code=error.status_code)


@app.exception_handler(PageError)
async def page_error(request: Request, error: PageError) -> HTMLResponse:
    context = {"message": error.message, "relogin": error.relogin}
    return templates.TemplateResponse(request, "error.html", context, status_code=error.status_code)


@app.exception_handler(github.TokenRevoked)
async def token_revoked(request: Request, error: github.TokenRevoked) -> HTMLResponse:
    message = "GitHub больше не принимает доступ. Войдите заново."
    return await page_error(request, PageError(403, message, relogin=True))


@app.exception_handler(github.GitHubError)
async def github_error(request: Request, error: github.GitHubError) -> HTMLResponse:
    logger.warning("GitHub request failed: %s", error)
    return await page_error(request, PageError(502, "GitHub не отвечает. Попробуйте ещё раз."))


@app.exception_handler(auth.LoginRequired)
async def login_required(request: Request, error: auth.LoginRequired) -> Response:
    # HTMX would put a followed redirect inside the page fragment, so ask for a full load.
    if "HX-Request" in request.headers:
        return Response(status_code=204, headers={"HX-Redirect": "/"})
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
