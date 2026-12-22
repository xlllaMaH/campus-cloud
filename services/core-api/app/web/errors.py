class PageError(Exception):
    """Shown to the user as an HTML page with this status."""

    def __init__(self, status_code: int, message: str, relogin: bool = False) -> None:
        self.status_code = status_code
        self.message = message
        self.relogin = relogin  # offer to log in with GitHub again
