"""Project rules. Everything here is limited to the projects of one user."""

import re
import secrets
import uuid
from collections.abc import Sequence
from dataclasses import dataclass

from sqlalchemy import select
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession

from app.config import settings
from app.crypto import decrypt, decrypt_env, encrypt_env
from app.models import Project, User
from app.services import gateway, github

SLUG = re.compile(r"[a-z][a-z0-9-]{1,30}")
RESERVED_SLUGS = {"www", "api", "admin"}
# Also keeps the value safe to put into an API path.
REPOSITORY = re.compile(r"[A-Za-z0-9-]+/(?!\.\.?$)[A-Za-z0-9._-]+")
ENV_NAME = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")


class ProjectNotFound(Exception):
    pass


class FormError(Exception):
    """What is wrong in a submitted form, as messages for the user."""

    def __init__(self, *messages: str) -> None:
        self.messages = list(messages)


@dataclass
class SettingsForm:
    """Values as typed by the user."""

    port: str = "8000"
    dockerfile_path: str = "Dockerfile"
    env: str = ""


@dataclass
class ProjectForm(SettingsForm):
    repo: str = ""
    slug: str = ""


def parse_env(text: str) -> dict[str, str]:
    """`KEY=value` per line; empty lines and `#` comments are skipped."""
    env = {}
    for number, line in enumerate(text.replace("\r\n", "\n").split("\n"), start=1):
        if not line.strip() or line.strip().startswith("#"):
            continue
        name, separator, value = line.partition("=")
        name = name.strip()
        if not separator or not ENV_NAME.fullmatch(name) or "\x00" in value:
            # The line itself is not quoted: it may hold a secret.
            raise FormError(f"Переменные, строка {number}: нужен вид KEY=value.")
        env[name] = value
    return env


def _settings_values(form: SettingsForm) -> dict[str, str | int]:
    """Check the editable settings and turn them into column values."""
    errors = []
    port = form.port.strip()
    if not (port.isascii() and port.isdigit() and len(port) <= 5 and 1 <= int(port) <= 65535):
        errors.append("Порт: число от 1 до 65535.")
    # The same rules as in build-service.
    path = form.dockerfile_path.strip()
    if (
        not path
        or path.startswith("/")
        or "\\" in path
        or "\x00" in path
        or ".." in path.split("/")
    ):
        errors.append("Путь к Dockerfile: относительный, без «..» и обратных слешей.")
    try:
        env = parse_env(form.env)
    except FormError as error:
        errors += error.messages
    if errors:
        raise FormError(*errors)
    return {"port": int(port), "dockerfile_path": path, "env": encrypt_env(env)}


async def get_owned_project(session: AsyncSession, user: User, project_id: str) -> Project:
    """The only way the dashboard loads a project by id.

    A project of another user and a missing one look the same, so ids cannot be probed.
    """
    try:
        key = uuid.UUID(project_id)
    except ValueError:
        raise ProjectNotFound from None
    project = await session.scalar(
        select(Project).where(Project.id == key, Project.owner_id == user.id)
    )
    if project is None:
        raise ProjectNotFound
    return project


def webhook_url() -> str:
    return f"{settings.public_url.rstrip('/')}/webhooks/github"


def app_url(project: Project) -> str:
    """Public address of the running application."""
    return settings.app_url_template.format(slug=project.slug)


async def list_projects(session: AsyncSession, user: User) -> Sequence[Project]:
    return (
        await session.scalars(
            select(Project).where(Project.owner_id == user.id).order_by(Project.created_at.desc())
        )
    ).all()


async def list_repositories(user: User) -> list[github.Repository]:
    return await github.list_repositories(decrypt(user.access_token))


async def create_project(session: AsyncSession, user: User, form: ProjectForm) -> Project:
    slug = form.slug.strip()
    errors = []
    if not SLUG.fullmatch(slug):
        errors.append(
            "Поддомен: от 2 до 31 символа, строчные латинские буквы, цифры и дефис, первой буква."
        )
    elif slug in RESERVED_SLUGS:
        errors.append("Этот поддомен занят.")
    try:
        values = _settings_values(form)
    except FormError as error:
        errors += error.messages
    if not REPOSITORY.fullmatch(form.repo):
        errors.append("Выберите репозиторий.")
    if errors:
        raise FormError(*errors)

    # The list in the form is only a hint: the request can carry any name.
    try:
        repository = await github.get_repository(decrypt(user.access_token), form.repo)
    except github.NotFound:
        raise FormError("Репозиторий не найден.") from None
    if repository.private or repository.owner_id != user.github_id:
        raise FormError("Можно подключить только свой публичный репозиторий.")

    project = Project(
        owner_id=user.id,
        repo_full_name=repository.full_name,
        default_branch=repository.default_branch,
        slug=slug,
        webhook_secret=secrets.token_hex(20),
        **values,
    )
    session.add(project)
    try:
        await session.commit()
    except IntegrityError as error:
        # The unique constraints decide, so two simultaneous requests cannot both succeed.
        await session.rollback()
        if "uq_projects_slug" in str(error.orig):
            raise FormError("Этот поддомен занят.") from None
        if "uq_projects_repo_full_name" in str(error.orig):
            raise FormError("Этот репозиторий уже подключён.") from None
        raise
    return project


def current_settings(project: Project) -> SettingsForm:
    env = "\n".join(f"{name}={value}" for name, value in decrypt_env(project.env).items())
    return SettingsForm(str(project.port), project.dockerfile_path, env)


async def update_settings(session: AsyncSession, project: Project, form: SettingsForm) -> None:
    """The slug and the repository stay: containers and images are named after the slug."""
    for name, value in _settings_values(form).items():
        setattr(project, name, value)
    await session.commit()


async def delete_project(session: AsyncSession, project: Project) -> bool:
    """Delete the project with its history, then stop its containers.

    The database goes first, so the gateway cannot start the application again. Returns False if
    the gateway did not confirm: the container then stays until it is stopped as idle.
    """
    slug = project.slug
    await session.delete(project)
    await session.commit()
    try:
        await gateway.delete_project(slug)
    except gateway.GatewayUnavailable:
        return False
    return True
