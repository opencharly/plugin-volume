package volume

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/containerd/containerd/v2/pkg/archive"
	"github.com/containerd/containerd/v2/pkg/archive/compression"
	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// labelMount is the image label of the declared mount points, the word `mount` of the labels table (D-CANDY-8).
const labelMount = "ai.opencharly.mount"

// staged is the directory in a volume that holds what `from` starts it as, until it is all there.
const staged = ".charly-from"

// An image is an artifact of the store: an OCI Image Layout of one image (D-PROTO-22).
type image struct {
	dir      string
	manifest v1.Manifest
	label    map[string]string
}

func imageOf(ctx context.Context, digest spec.Digest) (image, error) {
	var at image
	e, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return at, err
	}
	got, err := e.Get(ctx, spec.StoreKeyWire{Artifact: digest})
	if err != nil {
		return at, err
	}
	at.dir = string(got.Artifact)
	var index v1.Index
	raw, err := os.ReadFile(filepath.Join(at.dir, v1.ImageIndexFile))
	if err == nil {
		err = json.Unmarshal(raw, &index)
	}
	if err == nil && len(index.Manifests) != 1 {
		err = fmt.Errorf("its index names %d images", len(index.Manifests))
	}
	var config v1.Image
	if err == nil {
		err = at.read(index.Manifests[0], &at.manifest)
	}
	if err == nil {
		err = at.read(at.manifest.Config, &config)
	}
	if err != nil {
		return at, fmt.Errorf("the image %s: %w", digest, err)
	}
	at.label = config.Config.Labels
	return at, nil
}

func (i image) blob(of v1.Descriptor) string {
	return filepath.Join(i.dir, v1.ImageBlobsDir, of.Digest.Algorithm().String(), of.Digest.Encoded())
}

func (i image) read(of v1.Descriptor, into any) error {
	raw, err := os.ReadFile(i.blob(of))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// mountPoint is the guest path of a mount point that the box declares, or a candy of it.
func (i image) mountPoint(name string) (string, error) {
	var points []spec.LabelMount
	if said := i.label[labelMount]; said != "" {
		if err := json.Unmarshal([]byte(said), &points); err != nil {
			return "", fmt.Errorf("the label %s of the image: %w", labelMount, err)
		}
	}
	for _, p := range points {
		if string(p.Name) != name {
			continue
		}
		at := string(p.Path)
		if rest, ok := strings.CutPrefix(at, "~/"); ok {
			var home string
			if err := json.Unmarshal([]byte(i.label[spec.LabelHome]), &home); err != nil {
				return "", fmt.Errorf("the label %s of the image: %w", spec.LabelHome, err)
			}
			at = filepath.Join(home, rest)
		}
		return at, nil
	}
	return "", fmt.Errorf("its box declares no mount point %s", name)
}

// unpack puts what the image has at a path into a directory, layer by layer. The files belong to who runs
// charly, which is the box's user in a rootless deployment (D-HW-10).
func (i image) unpack(ctx context.Context, from, into string) error {
	from = strings.Trim(filepath.Clean("/"+from), "/")
	for _, layer := range i.manifest.Layers {
		if err := i.layer(ctx, layer, from, into); err != nil {
			return fmt.Errorf("the layer %s: %w", layer.Digest, err)
		}
	}
	return nil
}

func (i image) layer(ctx context.Context, of v1.Descriptor, from, into string) error {
	blob, err := os.Open(i.blob(of))
	if err != nil {
		return err
	}
	defer func() { _ = blob.Close() }()
	plain, err := compression.DecompressStream(blob)
	if err != nil {
		return err
	}
	defer func() { _ = plain.Close() }()
	_, err = archive.Apply(ctx, into, plain, archive.WithNoSameOwner(), archive.WithFilter(func(h *tar.Header) (bool, error) {
		return concerns(h, from)
	}))
	return err
}

// concerns says whether an entry of a layer has a part in what the image has at a path: the path itself, what is
// below it, or the removal of a directory around it.
func concerns(h *tar.Header, from string) (bool, error) {
	name := strings.TrimPrefix(h.Name, "/")
	if from == "" || strings.HasPrefix(name, from+"/") {
		return true, nil
	}
	if strings.HasPrefix(from+"/", name+"/") { // the path itself, or a directory around it
		if h.Typeflag == tar.TypeSymlink { // followed, it would lead out of the image
			return false, fmt.Errorf("/%s is a link; the mount point /%s has to name the path it leads to", name, from)
		}
		return name == from, nil
	}
	dir, base := filepath.Split(name)
	gone, isWhiteout := strings.CutPrefix(base, ".wh.")
	switch {
	case !isWhiteout:
		return false, nil
	case base == ".wh..wh..opq":
		return strings.HasPrefix(from+"/", dir), nil
	}
	return strings.HasPrefix(from+"/", dir+gone+"/"), nil
}

// start puts what `from` names into the volume. It happens once: a file the deployment removed later stays removed.
func (v volume) start(ctx context.Context, in spec.RealizeInput, dir string) error {
	at, err := imageOf(ctx, in.Artifact.Digest)
	if err != nil {
		return err
	}
	from := "/"
	if in.Reference[v.from].Kind != "source" {
		if from, err = at.mountPoint(v.mount()); err != nil {
			return err
		}
	}
	stage := filepath.Join(dir, staged)
	if err := os.RemoveAll(stage); err != nil { // of a realize that was cut off
		return err
	}
	if err := os.Mkdir(stage, 0o700); err != nil {
		return err
	}
	if err = at.unpack(ctx, from, stage); err == nil { // a part of it is never the volume's
		err = merge(filepath.Join(stage, from), dir)
	}
	return errors.Join(err, os.RemoveAll(stage))
}

// merge moves what one directory has into another, and replaces no file there (D-VOL-4).
func merge(from, into string) error {
	entries, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) { // the image has nothing there
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		old, new := filepath.Join(from, e.Name()), filepath.Join(into, e.Name())
		there, err := os.Lstat(new)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = os.Rename(old, new)
		case err == nil && e.IsDir() && there.IsDir():
			err = merge(old, new)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
