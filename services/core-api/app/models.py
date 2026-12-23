import uuid
from datetime import datetime
from enum import StrEnum

from sqlalchemy import (
    BigInteger,
    CheckConstraint,
    DateTime,
    ForeignKey,
    Index,
    MetaData,
    String,
    Text,
    func,
)
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column


class Status(StrEnum):
    QUEUED = "queued"
    BUILDING = "building"
    READY = "ready"
    FAILED = "failed"


FINAL_STATUSES = (Status.READY, Status.FAILED)

_STATUS_LIST = ", ".join(f"'{status}'" for status in Status)


class Base(DeclarativeBase):
    # Predictable constraint names, so later migrations can refer to them.
    metadata = MetaData(
        naming_convention={
            "ix": "ix_%(table_name)s_%(column_0_N_name)s",
            "uq": "uq_%(table_name)s_%(column_0_N_name)s",
            "ck": "ck_%(table_name)s_%(constraint_name)s",
            "fk": "fk_%(table_name)s_%(column_0_name)s_%(referred_table_name)s",
            "pk": "pk_%(table_name)s",
        }
    )
    type_annotation_map = {datetime: DateTime(timezone=True), str: Text}


class User(Base):
    __tablename__ = "users"

    id: Mapped[uuid.UUID] = mapped_column(primary_key=True, default=uuid.uuid4)
    github_id: Mapped[int] = mapped_column(BigInteger, unique=True)
    login: Mapped[str]
    access_token: Mapped[str]  # encrypted, see app/crypto.py


class Project(Base):
    __tablename__ = "projects"

    id: Mapped[uuid.UUID] = mapped_column(primary_key=True, default=uuid.uuid4)
    owner_id: Mapped[uuid.UUID] = mapped_column(
        ForeignKey("users.id", ondelete="CASCADE"), index=True
    )
    repo_full_name: Mapped[str] = mapped_column(unique=True)
    default_branch: Mapped[str]
    slug: Mapped[str] = mapped_column(String(31), unique=True)
    port: Mapped[int]
    dockerfile_path: Mapped[str]
    env: Mapped[str]  # encrypted JSON object, see app/crypto.py
    webhook_secret: Mapped[str]
    created_at: Mapped[datetime] = mapped_column(server_default=func.now())


class Deployment(Base):
    __tablename__ = "deployments"
    __table_args__ = (
        # A CHECK instead of a PostgreSQL ENUM: the list is easier to change in a migration.
        CheckConstraint(f"status IN ({_STATUS_LIST})", name="status"),
        Index(None, "project_id", "created_at"),
    )

    id: Mapped[uuid.UUID] = mapped_column(primary_key=True, default=uuid.uuid4)
    project_id: Mapped[uuid.UUID] = mapped_column(ForeignKey("projects.id", ondelete="CASCADE"))
    commit_sha: Mapped[str] = mapped_column(String(40))
    status: Mapped[str] = mapped_column(String(16), default=Status.QUEUED)
    image: Mapped[str | None]
    error: Mapped[str | None]
    created_at: Mapped[datetime] = mapped_column(server_default=func.now())
    started_at: Mapped[datetime | None]
    finished_at: Mapped[datetime | None]
    published_at: Mapped[datetime | None]  # empty until the build job reaches RabbitMQ
    delivery_id: Mapped[str | None] = mapped_column(unique=True)  # X-GitHub-Delivery


class BuildLog(Base):
    __tablename__ = "build_logs"

    deployment_id: Mapped[uuid.UUID] = mapped_column(
        ForeignKey("deployments.id", ondelete="CASCADE"), primary_key=True
    )
    seq: Mapped[int] = mapped_column(primary_key=True, autoincrement=False)
    chunk: Mapped[str]
