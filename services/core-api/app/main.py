import logging

from fastapi import FastAPI
from fastapi.responses import JSONResponse
from sqlalchemy import text

from app.db import engine

logger = logging.getLogger(__name__)

app = FastAPI(title="core-api", docs_url=None, redoc_url=None, openapi_url=None)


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
