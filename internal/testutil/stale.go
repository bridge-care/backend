package testutil

import (
	"context"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

const testContainerLabel = "io.bridge-care.backend.test"
const testContainerOwner = "bridge-care-backend"

func testContainerLabels() testcontainers.CustomizeRequestOption {
	return testcontainers.WithLabels(map[string]string{testContainerLabel: testContainerOwner})
}

func isStaleTestContainer(item container.Summary, now time.Time) bool {
	return item.Labels[testContainerLabel] == testContainerOwner && item.Created > 0 && time.Unix(item.Created, 0).Before(now.Add(-time.Hour))
}

func cleanStaleTestContainers() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	docker, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		return
	}
	defer func() { _ = docker.Close() }()
	filters := make(client.Filters).Add("label", testContainerLabel+"="+testContainerOwner)
	result, err := docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return
	}
	now := time.Now()
	for _, item := range result.Items {
		if isStaleTestContainer(item, now) {
			_, _ = docker.ContainerRemove(ctx, item.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		}
	}
}
