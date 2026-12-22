from pydantic import SecretStr
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    """Settings read from the environment; docker-compose.yaml provides all of them."""

    # A configuration error must not print secrets into the log.
    model_config = SettingsConfigDict(hide_input_in_errors=True)

    database_url: SecretStr
    rabbitmq_url: SecretStr
    internal_token: SecretStr
    session_secret: SecretStr
    encryption_key: SecretStr

    github_client_id: str = ""
    github_client_secret: SecretStr = SecretStr("")
    # Comma-separated GitHub logins.
    allowed_github_logins: str = ""

    public_url: str = "http://localhost:8000"
    app_url_template: str = "http://{slug}.localhost:8080"
    gateway_internal_url: str = "http://runtime-gateway:8081"


settings = Settings()
