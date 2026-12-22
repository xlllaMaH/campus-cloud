import asyncio
import contextlib
import logging
from contextlib import asynccontextmanager

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse
from sqlalchemy import text

from app.db import engine
from app.internal import routes as internal
from app.publisher import run_publisher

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
app.include_router(internal.router)


@app.exception_handler(internal.ApiError)
async def api_error(request: Request, error: internal.ApiError) -> JSONResponse:
    return JSONResponse({"error": error.code}, status_code=error.status_code)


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
