package main

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"sort"
	"strconv"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const (
	labelManaged    = "paas.managed"
	labelSlug       = "paas.slug"
	labelProject    = "paas.project_id"
	labelDeployment = "paas.deployment_id"
	labelPort       = "paas.port"
)

// appContainer is a container created by the gateway.
type appContainer struct {
	ID           string
	Name         string
	Slug         string
	ProjectID    string
	DeploymentID string
	Port         int
	Running      bool
	Created      int64
}

// Runtime is everything the gateway needs from Docker. Tests replace it with a fake.
type Runtime interface {
	// EnsureImage downloads the image if there is no local copy.
	EnsureImage(ctx context.Context, image string) error
	Create(ctx context.Context, info runtimeInfo) (appContainer, error)
	Start(ctx context.Context, id string) error
	Running(ctx context.Context, id string) (bool, error)
	// List returns the containers of one slug, or all of them for "". Oldest first.
	List(ctx context.Context, slug string) ([]appContainer, error)
	Stop(ctx context.Context, id string) error
	// Remove deletes a container, running or not. A missing container is not an error.
	Remove(ctx context.Context, id string) error
	Logs(ctx context.Context, id string, tail int, w io.Writer) error
}

type dockerRuntime struct {
	cli     *client.Client
	network string
}

func newDockerRuntime(network string) (*dockerRuntime, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	return &dockerRuntime{cli: cli, network: network}, nil
}

// Subnets returns the address ranges of the network where student apps run.
func (d *dockerRuntime) Subnets(ctx context.Context) ([]netip.Prefix, error) {
	res, err := d.cli.NetworkInspect(ctx, d.network, client.NetworkInspectOptions{})
	if err != nil {
		return nil, err
	}
	var subnets []netip.Prefix
	for _, c := range res.Network.IPAM.Config {
		if c.Subnet.IsValid() {
			subnets = append(subnets, c.Subnet)
		}
	}
	if len(subnets) == 0 {
		return nil, fmt.Errorf("network %s has no subnet", d.network)
	}
	return subnets, nil
}

func (d *dockerRuntime) EnsureImage(ctx context.Context, image string) error {
	_, err := d.cli.ImageInspect(ctx, image)
	if err == nil || !errdefs.IsNotFound(err) {
		return err
	}
	pull, err := d.cli.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer pull.Close()
	// Without Wait the download is cut off.
	return pull.Wait(ctx)
}

func containerName(slug, deploymentID string) string {
	return "paas-" + slug + "-" + deploymentID[:min(8, len(deploymentID))]
}

// containerEnv builds KEY=value pairs. PORT of the platform wins over a project variable.
func containerEnv(vars map[string]string, port int) []string {
	var env []string
	for name, value := range vars {
		if name != "PORT" {
			env = append(env, name+"="+value)
		}
	}
	sort.Strings(env)
	return append(env, "PORT="+strconv.Itoa(port))
}

func (d *dockerRuntime) Create(ctx context.Context, info runtimeInfo) (appContainer, error) {
	app := appContainer{
		Name:         containerName(info.Slug, info.DeploymentID),
		Slug:         info.Slug,
		ProjectID:    info.ProjectID,
		DeploymentID: info.DeploymentID,
		Port:         info.Port,
	}
	pids := int64(100)
	init := true // forwards SIGTERM, so that apps stop quickly

	result, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: app.Name,
		Config: &container.Config{
			Image: info.Image,
			Env:   containerEnv(info.Env, info.Port),
			Labels: map[string]string{
				labelManaged:    "true",
				labelSlug:       info.Slug,
				labelProject:    info.ProjectID,
				labelDeployment: info.DeploymentID,
				labelPort:       strconv.Itoa(info.Port),
			},
		},
		// No ports are published and no volumes are mounted.
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode(d.network),
			SecurityOpt: []string{"no-new-privileges"},
			Init:        &init,
			LogConfig:   container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "1"}},
			Resources: container.Resources{
				Memory:    512 << 20,
				NanoCPUs:  500_000_000,
				PidsLimit: &pids,
			},
		},
	})
	if err != nil {
		return appContainer{}, err
	}
	app.ID = result.ID
	return app, nil
}

func (d *dockerRuntime) Start(ctx context.Context, id string) error {
	_, err := d.cli.ContainerStart(ctx, id, client.ContainerStartOptions{})
	return err
}

func (d *dockerRuntime) Running(ctx context.Context, id string) (bool, error) {
	result, err := d.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return result.Container.State != nil && result.Container.State.Running, nil
}

func (d *dockerRuntime) List(ctx context.Context, slug string) ([]appContainer, error) {
	filters := client.Filters{}.Add("label", labelManaged+"=true")
	if slug != "" {
		filters.Add("label", labelSlug+"="+slug)
	}
	result, err := d.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return nil, err
	}
	var apps []appContainer
	for _, c := range result.Items {
		port, err := strconv.Atoi(c.Labels[labelPort])
		if err != nil || len(c.Names) == 0 {
			continue
		}
		apps = append(apps, appContainer{
			ID:           c.ID,
			Name:         c.Names[0][1:], // Docker names start with "/"
			Slug:         c.Labels[labelSlug],
			ProjectID:    c.Labels[labelProject],
			DeploymentID: c.Labels[labelDeployment],
			Port:         port,
			Running:      c.State == container.StateRunning,
			Created:      c.Created,
		})
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Created < apps[j].Created })
	return apps, nil
}

func (d *dockerRuntime) Stop(ctx context.Context, id string) error {
	timeout := 5
	_, err := d.cli.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &timeout})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerRuntime) Remove(ctx context.Context, id string) error {
	_, err := d.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerRuntime) Logs(ctx context.Context, id string, tail int, w io.Writer) error {
	logs, err := d.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(tail),
	})
	if err != nil {
		return err
	}
	defer logs.Close()
	// Without a TTY Docker mixes stdout and stderr into one stream with headers.
	_, err = stdcopy.StdCopy(w, w, logs)
	return err
}
