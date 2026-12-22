class PageError(Exception):
    """Shown to the user as an HTML page with this status."""

    def __init__(self, status_code: int, message: str) -> None:
        self.status_code = status_code
        self.message = message
