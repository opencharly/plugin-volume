package volume

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// shellOf is the command that reaches the venue of the test: a shell with roots of its own, or the command in
// ZZ_VENUE, which has to see the temporary directory of the test there.
func shellOf(t *testing.T, data string) []string {
	words := []string{"env", "-i", "PATH=/usr/bin:/bin"}
	if v := os.Getenv("ZZ_VENUE"); v != "" {
		words = append(strings.Fields(v), "env")
	}
	return append(words, "HOME="+t.TempDir(), "XDG_DATA_HOME="+data)
}

// TestAPullFillsAVolumeInsideADeployment (D-PULL-1, D-VOL-4, D-VOL-8): the files arrive in the venue, and one
// that is there stays.
func TestAPullFillsAVolumeInsideADeployment(t *testing.T) {
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(root, "cache"))
	c.entry["secret token"] = []byte(`"aHVzaA=="`)
	data := t.TempDir()
	c.container = shellOf(t, data)
	parent := spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}}
	at := files(t)
	row := func(to string) any {
		return map[string]any{"url": at.URL + "/model.bin", "to": to, "secret": "token"}
	}
	body := spec.Opaque{"pull": []any{row("models/a.bin"), row("kept.bin"), row("link/out.bin")}}
	dir := data + "/charly/volume/vm--web--data"
	outside := t.TempDir()
	must(t, os.MkdirAll(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "kept.bin"), []byte("tuned"), 0o600))
	must(t, os.Symlink(outside, filepath.Join(dir, "link")))
	for range 2 {
		placed(t, ctx, "vm.web.data", body, parent)
	}
	for name, want := range map[string]string{"models/a.bin": "weights", "kept.bin": "tuned"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s holds %q, %v, want %q", name, b, err, want)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("a link of the venue was followed: %v, %v", entries, err)
	}
	found, err := filepath.Glob(filepath.Join(dir, "models", ".charly-part*"))
	must(t, err)
	if len(found) != 0 {
		t.Errorf("a part is left: %v", found)
	}
}

// TestAVolumeInsideADeploymentStartsAsTheContentOfItsBox (D-VOL-7): with modes and links, and a path with a
// space.
func TestAVolumeInsideADeploymentStartsAsTheContentOfItsBox(t *testing.T) {
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	data := filepath.Join(t.TempDir(), "app data")
	c.container = shellOf(t, data)
	of := stored(t, c, labels, layerOf(t, entry{"srv/", ""}, entry{"srv/db/", ""}, entry{"srv/db/a b", "one"}, entry{"srv/db/d/", ""}, entry{"srv/db/d/x", "two"}, entry{"srv/db/l -> a b", ""}))
	in := from("vm.web.db", "box", "candy", of)
	in.Parent = spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}}
	out, err := realize(ctx, in, nil)
	must(t, err)
	dir := string(out.Volume.Directory)
	if !strings.HasPrefix(dir, data) {
		t.Fatalf("the place is %q, want one of the venue", dir)
	}
	for name, want := range map[string]string{"a b": "one", "d/x": "two", "l": "one"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s holds %q, %v", name, b, err)
		}
	}
	if at, err := os.Stat(filepath.Join(dir, "d")); err != nil || at.Mode().Perm() != 0o750 {
		t.Errorf("a directory lost its mode: %v, %v", at, err)
	}
	// What the deployment removed later stays removed.
	must(t, os.Remove(filepath.Join(dir, "a b")))
	_, err = realize(ctx, in, nil)
	must(t, err)
	if _, err := os.Stat(filepath.Join(dir, "a b")); err == nil {
		t.Error("a second realize put a removed file back")
	}
}

// TestAWriteThatFailsInTheVenueFailsTheRealize (D-LAW-5): a directory, a link and a file that cannot be written
// are each an error, never a skip.
func TestAWriteThatFailsInTheVenueFailsTheRealize(t *testing.T) {
	if os.Geteuid() == 0 || os.Getenv("ZZ_VENUE") != "" {
		t.Skip("root writes into a read-only directory")
	}
	for kind, one := range map[string]entry{"directory": {"srv/db/d/", ""}, "link": {"srv/db/l -> a", ""}, "file": {"srv/db/a", "one"}} {
		t.Run(kind, func(t *testing.T) {
			ctx, c, root := begin(t)
			t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
			data := t.TempDir()
			c.container = shellOf(t, data)
			dir := data + "/charly/volume/vm--web--db"
			must(t, os.MkdirAll(dir, 0o700))
			must(t, os.Chmod(dir, 0o500))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			in := from("vm.web.db", "box", "candy", stored(t, c, labels, layerOf(t, entry{"srv/", ""}, entry{"srv/db/", ""}, one)))
			in.Parent = spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}}
			_, err := realize(ctx, in, nil)
			refusal(t, err, "vm.web.db", "status 64")
		})
	}
}
