"""Fails the deployments that got stuck: a lost job or a dead builder would leave them forever."""

import asyncio
import logging

from app.db import SessionFactory
from app.services import deployments

CHECK_SECONDS = 30

logger = logging.getLogger(__name__)


async def run_watchdog() -> None:
    """Runs for the lifetime of the application."""
    while True:
        try:
            async with SessionFactory() as session:
                for deployment_id in await deployments.fail_stale(session):
                    logger.warning("deployment %s timed out", deployment_id)
        except Exception:
            logger.exception("watchdog failed, will try again")
        await asyncio.sleep(CHECK_SECONDS)
