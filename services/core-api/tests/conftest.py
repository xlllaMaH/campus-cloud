"""Tests run against a real PostgreSQL: they rely on ON CONFLICT and row locks.

The database is `paas_test` on localhost:5433, with the password from the repository `.env`.
TEST_DATABASE_URL overrides it.
"""

import json
import os
from base64 import b64encode
from pathlib import Path

import asyncpg
import pytest
from cryptography.fernet import Fernet
from itsdangerous import TimestampSigner
from sqlalchemy import make_url, text

ENV_FILE = Path(__file__).parents[3] / ".env"


def _test_database_url() -> str:
    if url := os.environ.get("TEST_DATABASE_URL"):
        return url
    for line in ENV_FILE.read_text(encoding="utf-8").splitlines():
        name, _, value = line.partition("=")
        if name == "POSTGRES_PASSWORD":
            return f"postgresql+asyncpg://paas:{value}@localhost:5433/paas_test"
    raise RuntimeError(f"POSTGRES_PASSWORD is not set in {ENV_FILE}")


DATABASE_URL = make_url(_test_database_url())
# The tests drop all tables, so they must never touch a working database.
if not DATABASE_URL.database.endswith("_test"):
    raise RuntimeError(f"test database name must end with _test, got {DATABASE_URL.database!r}")

# Set before the application is imported: it reads the settings at import time.
os.environ.update(
    DATABASE_URL=DATABASE_URL.render_as_string(hide_password=False),
    RABBITMQ_URL="amqp://unused/",
    INTERNAL_TOKEN="test-token",
    SESSION_SECRET="test-session-secret",
    ENCRYPTION_KEY=Fernet.generate_key().decode(),
    ALLOWED_GITHUB_LOGINS="alice,bob",
    PUBLIC_URL="http://localhost:8000",
)


async def _create_database() -> None:
    connection = await asyncpg.connect(
        host=DATABASE_URL.host,
        port=DATABASE_URL.port,
        user=DATABASE_URL.username,
        password=DATABASE_URL.password,
        database="postgres",
    )
    try:
        name = DATABASE_URL.database
        if not await connection.fetchval("SELECT 1 FROM pg_database WHERE datname = $1", name):
            await connection.execute(f'CREATE DATABASE "{name}"')
    finally:
        await connection.close()


@pytest.fixture(scope="session")
async def database():
    from app.db import engine
    from app.models import Base

    await _create_database()
    async with engine.begin() as connection:
        await connection.run_sync(Base.metadata.drop_all)
        await connection.run_sync(Base.metadata.create_all)
    yield engine
    await engine.dispose()


@pytest.fixture
async def session(database):
    from app.db import SessionFactory

    async with database.begin() as connection:
        await connection.execute(text("TRUNCATE users CASCADE"))
    async with SessionFactory() as session:
        yield session


@pytest.fixture
async def client(database):
    from httpx import ASGITransport, AsyncClient

    from app.main import app

    async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as client:
        yield client


CSRF_TOKEN = "test-csrf-token"


@pytest.fixture
def login(client):
    """Sign the session cookie the way SessionMiddleware does, without going to GitHub."""

    def log_in(user) -> None:
        data = b64encode(json.dumps({"user_id": str(user.id), "csrf_token": CSRF_TOKEN}).encode())
        cookie = TimestampSigner("test-session-secret").sign(data).decode()
        client.cookies.clear()
        client.cookies.set("paas_session", cookie)

    return log_in


@pytest.fixture(autouse=True)
def gateway_calls(monkeypatch):
    """The gateway is not running in tests; the calls made to it are recorded."""
    from app.services import gateway

    calls = []

    async def request(method: str, path: str) -> str:
        calls.append((method, path))
        return ""

    monkeypatch.setattr(gateway, "_request", request)
    return calls
