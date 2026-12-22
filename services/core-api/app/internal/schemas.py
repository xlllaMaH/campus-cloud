import uuid
from typing import Literal

from pydantic import BaseModel, Field, model_validator

from app.models import Status

CHUNK_LIMIT = 65536  # characters, not bytes


class StatusUpdate(BaseModel):
    status: Literal[Status.BUILDING, Status.READY, Status.FAILED]
    image: str | None = Field(default=None, min_length=1, pattern=r"^[^\x00]*$")
    error: str | None = Field(default=None, min_length=1)

    @model_validator(mode="after")
    def check_required_fields(self):
        if self.status == Status.READY and self.image is None:
            raise ValueError("ready requires image")
        if self.status == Status.FAILED and self.error is None:
            raise ValueError("failed requires error")
        return self


class LogChunk(BaseModel):
    seq: int = Field(strict=True, ge=1, le=2**31 - 1)
    chunk: str = Field(max_length=CHUNK_LIMIT)


class RuntimeTarget(BaseModel):
    project_id: uuid.UUID
    slug: str
    deployment_id: uuid.UUID
    image: str
    port: int
    env: dict[str, str]
