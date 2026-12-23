"""HTML pages of the dashboard."""

from typing import Annotated

from fastapi import APIRouter, Depends, Form, Request
from fastapi.responses import HTMLResponse, RedirectResponse, Response

from app.models import FINAL_STATUSES, Deployment, Project, User
from app.services import deployments, gateway, projects
from app.web import csrf
from app.web.auth import Session, optional_user, require_user
from app.web.errors import PageError
from app.web.templating import templates

router = APIRouter()

CurrentUser = Annotated[User, Depends(require_user)]


async def owned_project(project_id: str, session: Session, user: CurrentUser) -> Project:
    """Dependency of every route under /projects/{project_id}."""
    try:
        return await projects.get_owned_project(session, user, project_id)
    except projects.ProjectNotFound:
        raise PageError(404, "Проект не найден.") from None


OwnedProject = Annotated[Project, Depends(owned_project)]


@router.get("/")
async def home(
    request: Request, session: Session, user: Annotated[User | None, Depends(optional_user)]
) -> HTMLResponse:
    items = await projects.list_projects(session, user) if user else []
    return templates.TemplateResponse(request, "home.html", {"user": user, "projects": items})


async def _new_project_page(
    request: Request,
    user: User,
    form: projects.ProjectForm,
    errors: list[str] | None = None,
) -> HTMLResponse:
    context = {
        "user": user,
        "repositories": await projects.list_repositories(user),
        "form": form,
        "errors": errors,
    }
    return templates.TemplateResponse(
        request, "project_new.html", context, status_code=422 if errors else 200
    )


@router.get("/projects/new")
async def new_project(request: Request, user: CurrentUser) -> HTMLResponse:
    return await _new_project_page(request, user, projects.ProjectForm())


@router.post("/projects", dependencies=[Depends(csrf.require_csrf)])
async def create_project(
    request: Request,
    session: Session,
    user: CurrentUser,
    repo: Annotated[str, Form()] = "",
    slug: Annotated[str, Form()] = "",
    port: Annotated[str, Form()] = "",
    dockerfile_path: Annotated[str, Form()] = "",
    env: Annotated[str, Form()] = "",
) -> Response:
    form = projects.ProjectForm(
        repo=repo, slug=slug, port=port, dockerfile_path=dockerfile_path, env=env
    )
    try:
        project = await projects.create_project(session, user, form)
    except projects.FormError as error:
        # After the rollback of a failed insert the user object must be loaded again.
        await session.refresh(user)
        return await _new_project_page(request, user, form, error.messages)
    return RedirectResponse(f"/projects/{project.id}", status_code=303)


async def _project_page(
    request: Request,
    session: Session,
    user: User,
    project: Project,
    form: projects.SettingsForm | None = None,
    errors: list[str] | None = None,
    deploy_error: str | None = None,
) -> HTMLResponse:
    try:
        app_log = await gateway.app_logs(project.slug)
    except gateway.GatewayUnavailable:
        app_log = None
    context = {
        "user": user,
        "project": project,
        "form": form or projects.current_settings(project),
        "errors": errors,
        "deploy_error": deploy_error,
        "deployments": await deployments.history(session, project),
        "app_log": app_log,
    }
    status_code = 422 if errors else 409 if deploy_error else 200
    return templates.TemplateResponse(request, "project.html", context, status_code=status_code)


@router.get("/projects/{project_id}")
async def project_page(
    request: Request, session: Session, user: CurrentUser, project: OwnedProject
) -> HTMLResponse:
    return await _project_page(request, session, user, project)


@router.post("/projects/{project_id}/deploy", dependencies=[Depends(csrf.require_csrf)])
async def deploy(
    request: Request, session: Session, user: CurrentUser, project: OwnedProject
) -> Response:
    try:
        deployment = await deployments.deploy_latest(session, user, project)
    except deployments.DeployInProgress:
        message = "Предыдущий деплой ещё не завершён. Дождитесь его окончания."
        return await _project_page(request, session, user, project, deploy_error=message)
    except deployments.NothingToDeploy:
        message = (
            "Не удалось прочитать последний коммит. Репозиторий должен быть публичным и не пустым."
        )
        raise PageError(502, message) from None
    # The deployment page shows the progress and the build log as they arrive.
    url = f"/projects/{project.id}/deployments/{deployment.id}"
    return RedirectResponse(url, status_code=303)


@router.post("/projects/{project_id}/settings", dependencies=[Depends(csrf.require_csrf)])
async def update_settings(
    request: Request,
    session: Session,
    user: CurrentUser,
    project: OwnedProject,
    port: Annotated[str, Form()] = "",
    dockerfile_path: Annotated[str, Form()] = "",
    env: Annotated[str, Form()] = "",
) -> Response:
    form = projects.SettingsForm(port, dockerfile_path, env)
    try:
        await projects.update_settings(session, project, form)
    except projects.FormError as error:
        return await _project_page(request, session, user, project, form, error.messages)
    return RedirectResponse(f"/projects/{project.id}", status_code=303)


@router.post("/projects/{project_id}/delete", dependencies=[Depends(csrf.require_csrf)])
async def delete_project(
    request: Request, session: Session, user: CurrentUser, project: OwnedProject
) -> Response:
    slug = project.slug
    if await projects.delete_project(session, project):
        return RedirectResponse("/", status_code=303)
    context = {"user": user, "slug": slug}
    return templates.TemplateResponse(request, "project_deleted.html", context)


async def owned_deployment(
    deployment_id: str, session: Session, project: OwnedProject
) -> Deployment:
    try:
        return await deployments.get_deployment(session, project, deployment_id)
    except deployments.DeploymentNotFound:
        raise PageError(404, "Деплой не найден.") from None


OwnedDeployment = Annotated[Deployment, Depends(owned_deployment)]


async def _deployment_context(
    session: Session, project: Project, deployment: Deployment
) -> dict[str, object]:
    # The status was read before the log: once it is final, the log that follows is complete.
    return {
        "project": project,
        "deployment": deployment,
        "finished": deployment.status in FINAL_STATUSES,
        "log": await deployments.log_tail(session, deployment),
    }


@router.get("/projects/{project_id}/deployments/{deployment_id}")
async def deployment_page(
    request: Request,
    session: Session,
    user: CurrentUser,
    project: OwnedProject,
    deployment: OwnedDeployment,
) -> HTMLResponse:
    context = await _deployment_context(session, project, deployment)
    return templates.TemplateResponse(request, "deployment.html", context | {"user": user})


@router.get("/projects/{project_id}/deployments/{deployment_id}/status")
async def deployment_status(
    request: Request, session: Session, project: OwnedProject, deployment: OwnedDeployment
) -> HTMLResponse:
    """The fragment that HTMX reloads while the build is running."""
    context = await _deployment_context(session, project, deployment)
    return templates.TemplateResponse(request, "_deployment_status.html", context)
