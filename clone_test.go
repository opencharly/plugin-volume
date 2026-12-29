package volume

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

func cloneOf(id, source string, body spec.Opaque, parent spec.VenueOutput) spec.RealizeInput {
	in := from(id, source, "volume", spec.WireArtifactRef{})
	for k, v := range body {
		in.Body[k] = v
	}
	in.Parent = parent
	return in
}

func holds(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for name, text := range want {
		if b, err := os.ReadFile(filepath.Join(dir, name)); string(b) != text {
			t.Errorf("%s holds %q, %v, want %q", name, b, err, text)
		}
	}
}

// TestAVolumeIsACloneOfAnother (D-VOL-7): once, with modes and links, and it replaces no file (D-VOL-4).
func TestAVolumeIsACloneOfAnother(t *testing.T) {
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	_, err := realize(ctx, cloneOf("copy", "source", nil, nil), nil)
	refusal(t, err, "copy", "not made yet")
	source := string(placed(t, ctx, "source", spec.Opaque{}, nil).Directory)
	must(t, os.MkdirAll(filepath.Join(source, "d d"), 0o750))
	must(t, os.WriteFile(filepath.Join(source, "d d/a"), []byte("one"), 0o640))
	must(t, os.WriteFile(filepath.Join(source, "kept"), []byte("new"), 0o600))
	must(t, os.Symlink("d d/a", filepath.Join(source, "l")))
	given := t.TempDir()
	must(t, os.WriteFile(filepath.Join(given, "kept"), []byte("old"), 0o600))
	in := cloneOf("copy2", "source", spec.Opaque{"host": given}, nil)
	_, err = realize(ctx, in, nil)
	must(t, err)
	holds(t, given, map[string]string{"d d/a": "one", "l": "one", "kept": "old"})
	if at, err := os.Stat(filepath.Join(given, "d d")); err != nil || at.Mode().Perm() != 0o750 {
		t.Errorf("a directory lost its mode: %v, %v", at, err)
	}
	must(t, os.Remove(filepath.Join(given, "d d/a")))
	_, err = realize(ctx, in, nil)
	must(t, err)
	if _, err := os.Stat(filepath.Join(given, "d d/a")); err == nil {
		t.Error("a second realize copied again")
	}
	// The copy of a volume on the host reaches a volume inside a deployment.
	data := t.TempDir()
	c.container = []string{"env", "-i", "PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "XDG_DATA_HOME=" + data}
	out, err := realize(ctx, cloneOf("vm.web.db", "source", nil, spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}}), nil)
	must(t, err)
	if !strings.HasPrefix(string(out.Volume.Directory), data) {
		t.Fatalf("the place is %q", out.Volume.Directory)
	}
	holds(t, string(out.Volume.Directory), map[string]string{"d d/a": "one", "l": "one"})
}

// TestAVolumeOfTheEngineIsCloned: the source is a volume the engine keeps.
func TestAVolumeOfTheEngineIsCloned(t *testing.T) {
	podman(t)
	ctx, _, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	const name = "charly-source"
	t.Cleanup(func() { _ = exec.Command("podman", "volume", "rm", "-f", name).Run() })
	placed(t, ctx, "source", spec.Opaque{"type": "volume"}, nil)
	at, err := exec.Command("podman", "volume", "inspect", "--format", "{{.Mountpoint}}", name).Output()
	must(t, err)
	must(t, os.WriteFile(filepath.Join(strings.TrimSpace(string(at)), "f"), []byte("one"), 0o600))
	out, err := realize(ctx, cloneOf("copy", "source", nil, nil), nil)
	must(t, err)
	holds(t, string(out.Volume.Directory), map[string]string{"f": "one"})
}

// TestAnEncryptedVolumeThatIsClosedStaysClosed: it is mounted for the copy only.
func TestAnEncryptedVolumeThatIsClosedStaysClosed(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, _, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	mount := filepath.Join(root, "run dir/volume/source")
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", mount).Run() })
	body := spec.Opaque{"type": "encrypted"}
	dir := string(placed(t, ctx, "source", body, nil).Directory)
	must(t, os.WriteFile(filepath.Join(dir, "f"), []byte("one"), 0o600))
	must(t, to(ctx, "source", body, "stopped"))
	out, err := realize(ctx, cloneOf("copy", "source", nil, nil), nil)
	must(t, err)
	holds(t, string(out.Volume.Directory), map[string]string{"f": "one"})
	is(t, ctx, "source", body, "stopped")
}

// TestAVolumeInsideADeploymentIsNotCloned: its files are in the venue around it, out of reach of the copy.
func TestAVolumeInsideADeploymentIsNotCloned(t *testing.T) {
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	c.container = []string{"env", "-i", "PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "XDG_DATA_HOME=" + t.TempDir()}
	placed(t, ctx, "vm.web.data", spec.Opaque{}, spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}})
	_, err := realize(ctx, cloneOf("copy", "vm.web.data", nil, nil), nil)
	refusal(t, err, "copy", "vm.web.data", "inside a deployment")
}
