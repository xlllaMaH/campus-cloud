from pathlib import Path

from fastapi.templating import Jinja2Templates

# Jinja2Templates escapes values in .html templates by default.
templates = Jinja2Templates(directory=Path(__file__).parents[1] / "templates")
