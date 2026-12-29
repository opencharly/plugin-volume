package volume

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// entry is one line of a layer: a file with its text, a directory (`d/`), or a link (`l -> to`).
type entry struct{ name, text string }

func layerOf(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var raw bytes.Buffer
	z := gzip.NewWriter(&raw)
	w := tar.NewWriter(z)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: 0o640, Size: int64(len(e.text)), Uid: 999, Gid: 999}
		if link, to, ok := strings.Cut(e.name, " -> "); ok {
			h.Name, h.Linkname, h.Typeflag = link, to, tar.TypeSymlink
		} else if strings.HasSuffix(e.name, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o750
		}
		must(t, w.WriteHeader(h))
		_, err := w.Write([]byte(e.text))
		must(t, err)
	}
	must(t, w.Close())
	must(t, z.Close())
	return raw.Bytes()
}

// stored puts an image into the core's store and answers the reference to it.
func stored(t *testing.T, c *core, label map[string]string, layers ...[]byte) spec.WireArtifactRef {
	t.Helper()
	dir := t.TempDir()
	put := func(data []byte) v1.Descriptor {
		of := v1.Descriptor{Digest: digest.FromBytes(data), Size: int64(len(data))}
		at := filepath.Join(dir, "blobs/sha256", of.Digest.Encoded())
		must(t, os.MkdirAll(filepath.Dir(at), 0o700))
		must(t, os.WriteFile(at, data, 0o600))
		return of
	}
	object := func(v any) []byte {
		raw, err := json.Marshal(v)
		must(t, err)
		return raw
	}
	m := v1.Manifest{Config: put(object(v1.Image{Config: v1.ImageConfig{Labels: label}}))}
	for _, l := range layers {
		m.Layers = append(m.Layers, put(l))
	}
	at := put(object(m))
	must(t, os.WriteFile(filepath.Join(dir, "index.json"), object(v1.Index{Manifests: []v1.Descriptor{at}}), 0o600))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entry["artifact "+string(at.Digest)] = object(dir)
	return spec.WireArtifactRef{Form: "image", Digest: spec.Digest(at.Digest)}
}

var labels = map[string]string{
	labelMount:     `[{"name":"db","path":"/srv/db"},{"name":"notes","path":"~/notes"},{"name":"linked","path":"/var/run/x"},{"name":"link","path":"/link"},{"name":"none","path":"/not/there"}]`,
	spec.LabelHome: `"/home/ada"`,
}

func from(id, node, kind string, of spec.WireArtifactRef) spec.RealizeInput {
	return spec.RealizeInput{Identity: spec.Ref(id), Body: spec.Opaque{"from": node}, Artifact: of, Reference: map[string]spec.Resolved{node: {Kind: spec.Word(kind)}}}
}

// started realizes a volume and answers its files, each with its text.
func started(t *testing.T, ctx context.Context, in spec.RealizeInput) (string, map[string]string) {
	t.Helper()
	out, err := realize(ctx, in, nil)
	if err != nil {
		t.Fatalf("realize %s: %v", in.Identity, err)
	}
	dir, got := string(out.Volume.Directory), map[string]string{}
	must(t, filepath.WalkDir(dir, func(at string, e os.DirEntry, err error) error {
		if err != nil || at == dir {
			return err
		}
		name, _ := filepath.Rel(dir, at)
		if e.IsDir() {
			got[name+"/"] = ""
			return nil
		}
		text, err := os.ReadFile(at)
		got[name] = string(text)
		return err
	}))
	return dir, got
}

func same(t *testing.T, got, want map[string]string) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if !bytes.Equal(a, b) {
		t.Errorf("the volume holds %s, want %s", a, b)
	}
}

// TestAVolumeStartsAsTheContentOfItsBox (D-VOL-7): what the last layer leaves at the mount point, and nothing else.
func TestAVolumeStartsAsTheContentOfItsBox(t *testing.T) {
	ctx, c, _ := begin(t)
	of := stored(t, c, labels,
		layerOf(t, entry{"srv/", ""}, entry{"srv/db/", ""}, entry{"srv/db/a", "one"}, entry{"srv/db/b", "one"}, entry{"srv/db/old/", ""}, entry{"srv/db/old/x", "one"}, entry{"srv/dbx", "no"}, entry{"etc/passwd", "no"}, entry{"home/ada/notes/n", "note"}),
		layerOf(t, entry{"srv/db/b", "two"}, entry{"srv/db/.wh.a", ""}, entry{"srv/db/old/.wh..wh..opq", ""}, entry{"srv/db/old/y", "two"}))
	dir, got := started(t, ctx, from("web.db", "box", "candy", of))
	same(t, got, map[string]string{"b": "two", "old/": "", "old/y": "two"})
	if at, err := os.Stat(filepath.Join(dir, "old")); err != nil || at.Mode().Perm() != 0o750 {
		t.Errorf("a directory lost its mode: %v, %v", at, err)
	}
	_, got = started(t, ctx, from("web.notes", "box", "candy", of))
	same(t, got, map[string]string{"n": "note"})
	_, got = started(t, ctx, from("web.none", "box", "candy", of))
	same(t, got, map[string]string{})
	_, got = started(t, ctx, from("copy", "source", "source", of)) // a source has no mount point: it is all of it
	if got["srv/dbx"] != "no" || got["srv/db/b"] != "two" {
		t.Errorf("a volume of a source holds %v", got)
	}
}

// TestALaterLayerRemovesWhatIsAroundAMountPoint: a removal of the directory around it reaches it.
func TestALaterLayerRemovesWhatIsAroundAMountPoint(t *testing.T) {
	for _, gone := range []entry{{".wh.srv", ""}, {"srv/.wh..wh..opq", ""}, {"srv/.wh.db", ""}, {".wh..wh..opq", ""}} {
		ctx, c, _ := begin(t)
		of := stored(t, c, labels, layerOf(t, entry{"srv/db/a", "one"}), layerOf(t, gone), layerOf(t, entry{"srv/db/b", "two"}))
		_, got := started(t, ctx, from("web.db", "box", "candy", of))
		same(t, got, map[string]string{"b": "two"})
	}
}

// TestAVolumeIsStartedOnce (D-VOL-4): a later realize brings no removed file back and changes none, and a file that
// was there before the first one stays. A volume whose store is gone starts again.
func TestAVolumeIsStartedOnce(t *testing.T) {
	ctx, c, _ := begin(t)
	of := stored(t, c, labels, layerOf(t, entry{"srv/db/a", "one"}, entry{"srv/db/b", "one"}, entry{"srv/db/d/x", "one"}))
	in := from("web.db", "box", "candy", of)
	host := t.TempDir()
	in.Body["host"] = host
	must(t, os.MkdirAll(filepath.Join(host, "d"), 0o700))
	must(t, os.WriteFile(filepath.Join(host, "a"), []byte("mine"), 0o600))
	must(t, os.MkdirAll(filepath.Join(host, staged, "half"), 0o700)) // of a realize that was cut off
	_, got := started(t, ctx, in)
	same(t, got, map[string]string{"a": "mine", "b": "one", "d/": "", "d/x": "one"})
	must(t, os.Remove(filepath.Join(host, "b")))
	_, got = started(t, ctx, in)
	same(t, got, map[string]string{"a": "mine", "d/": "", "d/x": "one"})
	must(t, os.RemoveAll(host))
	_, got = started(t, ctx, in)
	same(t, got, map[string]string{"a": "one", "b": "one", "d/": "", "d/x": "one"})
}

// TestAVolumeThatCannotStartIsRefused: it is an error, and never an empty volume; and a link never leads out of the
// image to a file of this machine.
func TestAVolumeThatCannotStartIsRefused(t *testing.T) {
	ctx, c, _ := begin(t)
	away := t.TempDir()
	must(t, os.WriteFile(filepath.Join(away, "mine"), []byte("mine"), 0o600))
	of := stored(t, c, labels, layerOf(t, entry{"link/x", "one"}), layerOf(t, entry{"var/run -> " + away, ""}, entry{"link -> " + away, ""}))
	for id, want := range map[string]string{
		"web.linked": "/var/run is a link", "web.link": "/link is a link", "web.other": "no mount point other",
	} {
		_, err := realize(ctx, from(id, "box", "candy", of), nil)
		refusal(t, err, id, want)
	}
	if left, err := filepath.Glob(filepath.Join(os.Getenv("CHARLY_DATA_HOME"), "volume/*/*")); err != nil || len(left) != 0 {
		t.Errorf("a refused volume keeps %v, %v", left, err)
	}
	of.Digest = "sha256:" + spec.Digest(strings.Repeat("0", 64))
	_, err := realize(ctx, from("web.db", "box", "candy", of), nil)
	refusal(t, err, "web.db", "no artifact")
	if text, err := os.ReadFile(filepath.Join(away, "mine")); string(text) != "mine" {
		t.Errorf("a file of the machine is %q, %v", text, err)
	}
}

// TestAVolumeOfTheEngineStartsAsTheContentOfItsBox: `from` fills the volume the engine keeps.
func TestAVolumeOfTheEngineStartsAsTheContentOfItsBox(t *testing.T) {
	podman(t)
	ctx, c, _ := begin(t)
	const name = "charly-web--db"
	t.Cleanup(func() { _ = exec.Command("podman", "volume", "rm", "-f", name).Run() })
	of := stored(t, c, labels, layerOf(t, entry{"srv/", ""}, entry{"srv/db/", ""}, entry{"srv/db/a", "one"}))
	in := from("web.db", "box", "candy", of)
	in.Body["type"] = "volume"
	if _, err := realize(ctx, in, nil); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("podman", "volume", "inspect", "--format", "{{.Mountpoint}}", name).Output()
	must(t, err)
	if b, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "a")); string(b) != "one" {
		t.Errorf("the volume holds %q, %v", b, err)
	}
}
