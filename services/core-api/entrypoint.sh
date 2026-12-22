#!/bin/sh
set -e
alembic upgrade head
# One worker: the job publisher runs inside the application process.
exec uvicorn app.main:app --host 0.0.0.0 --port 8000
