"""Encryption of secrets stored in the database (GitHub tokens, project variables)."""

import json

from cryptography.fernet import Fernet

from app.config import settings

_fernet = Fernet(settings.encryption_key.get_secret_value())


def encrypt(value: str) -> str:
    return _fernet.encrypt(value.encode()).decode()


def decrypt(token: str) -> str:
    return _fernet.decrypt(token.encode()).decode()


def encrypt_env(env: dict[str, str]) -> str:
    return encrypt(json.dumps(env))


def decrypt_env(token: str) -> dict[str, str]:
    return json.loads(decrypt(token))
