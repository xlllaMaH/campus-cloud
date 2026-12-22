"""Test data for manual checks of the internal API and the job queue.

Run inside the container:
    docker compose exec core-api python -m scripts.seed --repo owner/name --sha <40 hex>
    docker compose exec core-api python -m scripts.seed --delete

Every run adds a queued deployment to the seed project; --delete removes everything it created.
"""

import argparse
import asyncio
import re
import secrets

from sqlalchemy import delete, select

from app.crypto import encrypt, encrypt_env
from app.db import SessionFactory, engine
from app.models import Deployment, Project, User

# Real GitHub ids start at 1, so this user can never log in or clash with a real one.
SEED_GITHUB_ID = 0


async def create(args: argparse.Namespace) -> None:
    async with SessionFactory() as session:
        user = await session.scalar(select(User).where(User.github_id == SEED_GITHUB_ID))
        if user is None:
            user = User(github_id=SEED_GITHUB_ID, login="seed", access_token=encrypt("seed"))
            session.add(user)
            await session.flush()

        project = await session.scalar(select(Project).where(Project.slug == args.slug))
        if project is None:
            project = Project(
                owner_id=user.id,
                repo_full_name=args.repo,
                default_branch="main",
                slug=args.slug,
                port=args.port,
                dockerfile_path=args.dockerfile,
                env=encrypt_env({"GREETING": "hi"}),
                webhook_secret=secrets.token_hex(20),
            )
            session.add(project)
            await session.flush()
        elif project.owner_id != user.id:
            raise SystemExit(f"slug {args.slug!r} belongs to a real project")

        deployment = Deployment(project_id=project.id, commit_sha=args.sha)
        session.add(deployment)
        await session.commit()
        print(f"project_id={project.id}\ndeployment_id={deployment.id}\nslug={project.slug}")


async def remove() -> None:
    async with SessionFactory() as session:
        # Projects, deployments and logs go away through ON DELETE CASCADE.
        result = await session.execute(delete(User).where(User.github_id == SEED_GITHUB_ID))
        await session.commit()
        print(f"removed seed users: {result.rowcount}")


def commit_sha(value: str) -> str:
    if not re.fullmatch(r"[0-9a-f]{40}", value):
        raise argparse.ArgumentTypeError("expected 40 hex characters")
    return value


async def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--delete", action="store_true")
    parser.add_argument("--repo", help="owner/name")
    parser.add_argument("--sha", type=commit_sha)
    parser.add_argument("--slug", default="hello")
    parser.add_argument("--port", type=int, default=8000)
    parser.add_argument("--dockerfile", default="examples/hello-app/Dockerfile")
    args = parser.parse_args()
    if not args.delete and not (args.repo and args.sha):
        parser.error("--repo and --sha are required")
    await (remove() if args.delete else create(args))
    await engine.dispose()


if __name__ == "__main__":
    asyncio.run(main())
