"""Sends build jobs to RabbitMQ (message format: build-service README).

A deployment is saved with an empty `published_at`; this background task sends such deployments
and fills the column once the broker has confirmed the message. Nothing is lost while RabbitMQ is
down. A crash between the confirmation and the commit sends a job twice, which the contract allows.
"""

import asyncio
import json
import logging

import aio_pika
from aio_pika.abc import AbstractExchange
from sqlalchemy import func, select, update

from app.config import settings
from app.db import SessionFactory
from app.models import FINAL_STATUSES, Deployment, Project

QUEUE = "build.jobs"
POLL_SECONDS = 2
RETRY_SECONDS = 3

logger = logging.getLogger(__name__)


def build_job(deployment: Deployment, project: Project) -> dict[str, str | int]:
    return {
        "version": 1,
        "deployment_id": str(deployment.id),
        "project_id": str(project.id),
        "slug": project.slug,
        "repository_url": f"https://github.com/{project.repo_full_name}",
        "commit_sha": deployment.commit_sha,
        "dockerfile": project.dockerfile_path,
    }


async def publish_pending(exchange: AbstractExchange) -> None:
    async with SessionFactory() as session:
        pending = (
            await session.execute(
                select(Deployment, Project)
                .join(Project, Project.id == Deployment.project_id)
                # A deployment that timed out while the broker was down is not sent any more.
                .where(Deployment.published_at.is_(None), Deployment.status.not_in(FINAL_STATUSES))
                .order_by(Deployment.created_at)
            )
        ).all()
        for deployment, project in pending:
            message = aio_pika.Message(
                json.dumps(build_job(deployment, project)).encode(),
                content_type="application/json",
                delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
            )
            # Returns only after the broker's confirmation, raises otherwise.
            await exchange.publish(message, routing_key=QUEUE, timeout=5)
            await session.execute(
                update(Deployment)
                .where(Deployment.id == deployment.id)
                .values(published_at=func.now())
            )
            await session.commit()
            logger.info("published build job for deployment %s", deployment.id)


async def run_publisher() -> None:
    """Runs for the lifetime of the application, reconnecting after any failure.

    A plain connection with our own retry loop: `connect_robust` also fails on the first attempt
    if the broker is not there yet, so the loop would be needed anyway.
    """
    while True:
        try:
            connection = await aio_pika.connect(settings.rabbitmq_url.get_secret_value(), timeout=5)
            async with connection:
                channel = await connection.channel(publisher_confirms=True, on_return_raises=True)
                await channel.declare_queue(QUEUE, durable=True)
                while True:
                    await publish_pending(channel.default_exchange)
                    await asyncio.sleep(POLL_SECONDS)
        except Exception:
            logger.exception("publisher failed, retrying in %s s", RETRY_SECONDS)
            await asyncio.sleep(RETRY_SECONDS)
