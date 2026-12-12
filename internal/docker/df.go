package docker

import (
	"context"
	"net/http"
)

// DiskUsage is the Engine's own accounting from GET /system/df. It is what the
// disk explorer shows for Docker: the walk skips the Docker data directory, so
// these numbers are the only source for images, containers, volumes and build
// cache.
type DiskUsage struct {
	Images     []ImageUsage      `json:"images"`
	Containers []ContainerUsage  `json:"containers"`
	Volumes    []VolumeUsage     `json:"volumes"`
	BuildCache []BuildCacheEntry `json:"build_cache"`
}

// ImageUsage is one image. Size is the full size; SharedSize is the part shared
// with other images. Containers is the number of containers using it, or -1
// when the Engine did not count.
type ImageUsage struct {
	ID         string   `json:"id"`
	Tags       []string `json:"tags"`
	Size       int64    `json:"size"`
	SharedSize int64    `json:"shared_size"`
	Containers int64    `json:"containers"`
}

// ContainerUsage is a container's writable layer.
type ContainerUsage struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	SizeRW int64  `json:"size_rw"`
	Size   int64  `json:"size"`
}

// VolumeUsage is a volume's data size and how many containers use it.
type VolumeUsage struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	RefCount int64  `json:"ref_count"`
}

// BuildCacheEntry is one record of the build cache.
type BuildCacheEntry struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Size        int64  `json:"size"`
	InUse       bool   `json:"in_use"`
	Shared      bool   `json:"shared"`
}

// SystemDF reads the Engine's disk usage.
func (c *Client) SystemDF(ctx context.Context) (DiskUsage, error) {
	var raw struct {
		Images []struct {
			ID         string   `json:"Id"`
			RepoTags   []string `json:"RepoTags"`
			Size       int64    `json:"Size"`
			SharedSize int64    `json:"SharedSize"`
			Containers int64    `json:"Containers"`
		} `json:"Images"`
		Containers []struct {
			ID         string   `json:"Id"`
			Names      []string `json:"Names"`
			SizeRw     int64    `json:"SizeRw"`
			SizeRootFs int64    `json:"SizeRootFs"`
		} `json:"Containers"`
		Volumes []struct {
			Name      string `json:"Name"`
			UsageData struct {
				Size     int64 `json:"Size"`
				RefCount int64 `json:"RefCount"`
			} `json:"UsageData"`
		} `json:"Volumes"`
		BuildCache []struct {
			ID          string `json:"ID"`
			Type        string `json:"Type"`
			Description string `json:"Description"`
			Size        int64  `json:"Size"`
			InUse       bool   `json:"InUse"`
			Shared      bool   `json:"Shared"`
		} `json:"BuildCache"`
	}
	if err := c.call(ctx, request{op: "disk usage", method: http.MethodGet, path: "/system/df"}, &raw); err != nil {
		return DiskUsage{}, err
	}
	var out DiskUsage
	for _, im := range raw.Images {
		tags := im.RepoTags
		if tags == nil {
			tags = []string{}
		}
		out.Images = append(out.Images, ImageUsage{ID: im.ID, Tags: tags, Size: im.Size, SharedSize: im.SharedSize, Containers: im.Containers})
	}
	for _, ct := range raw.Containers {
		name := ""
		if len(ct.Names) > 0 {
			name = ct.Names[0]
		}
		out.Containers = append(out.Containers, ContainerUsage{ID: ct.ID, Name: name, SizeRW: ct.SizeRw, Size: ct.SizeRootFs})
	}
	for _, v := range raw.Volumes {
		out.Volumes = append(out.Volumes, VolumeUsage{Name: v.Name, Size: v.UsageData.Size, RefCount: v.UsageData.RefCount})
	}
	for _, b := range raw.BuildCache {
		out.BuildCache = append(out.BuildCache, BuildCacheEntry{ID: b.ID, Type: b.Type, Description: b.Description, Size: b.Size, InUse: b.InUse, Shared: b.Shared})
	}
	return out, nil
}

// BuildPrune removes the build cache no build uses and returns the bytes the
// Engine reports as reclaimed.
func (c *Client) BuildPrune(ctx context.Context) (int64, error) {
	var raw struct {
		SpaceReclaimed int64 `json:"SpaceReclaimed"`
	}
	if err := c.post(ctx, request{op: "prune build cache", path: "/build/prune"}, nil, &raw); err != nil {
		return 0, err
	}
	return raw.SpaceReclaimed, nil
}
