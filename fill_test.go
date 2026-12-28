package volume

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// files serves one body to who brings the credential.
func files(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hush" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("weights"))
	}))
	t.Cleanup(s.Close)
	return s
}

// filled is a core and the roots of a machine of its own, with a secret in its store.
func filled(t *testing.T) context.Context {
	t.Helper()
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(root, "cache"))
	value, err := json.Marshal(base64.StdEncoding.EncodeToString([]byte("hush")))
	must(t, err)
	c.entry["secret token"] = value
	return ctx
}

func TestARealizeFillsAVolumeAndReplacesNoFile(t *testing.T) {
	ctx, at := filled(t), files(t)
	body := spec.Opaque{"pull": []any{map[string]any{"url": at.URL + "/model.bin", "to": "models/model.bin", "secret": "token"}}}
	dir := string(placed(t, ctx, "web.data", body, nil).Directory)
	model := filepath.Join(dir, "models/model.bin")
	if b, err := os.ReadFile(model); string(b) != "weights" {
		t.Fatalf("the volume holds %q, %v", b, err)
	}
	must(t, os.WriteFile(model, []byte("tuned"), 0o600))
	placed(t, ctx, "web.data", body, nil)
	if b, _ := os.ReadFile(model); string(b) != "tuned" {
		t.Errorf("a second realize replaced the file with %q", b)
	}
}

func TestAFailedFillIsAnError(t *testing.T) {
	ctx, at := filled(t), files(t)
	body := spec.Opaque{"pull": []any{map[string]any{"url": at.URL + "/model.bin"}}} // no credential
	_, err := realize(ctx, spec.RealizeInput{Identity: "web.data", Body: body}, nil)
	refusal(t, err, "web.data", "401")
}

// TestAVolumeThatIsNotFilledIsRefused: nothing is made of a volume that would stay empty without a word.
func TestAVolumeThatIsNotFilledIsRefused(t *testing.T) {
	ctx := filled(t)
	pull := []any{map[string]any{"url": "https://example.invalid/f"}}
	for want, in := range map[string]spec.RealizeInput{
		"`from`":              {Identity: "web.data", Body: spec.Opaque{"from": "box"}},
		"engine":              {Identity: "web.data", Body: spec.Opaque{"type": "volume", "pull": pull}},
		"inside a deployment": {Identity: "web.app.data", Body: spec.Opaque{"pull": pull}, Parent: spec.VenueOutput{"a": "b"}},
		"no list":             {Identity: "web.data", Body: spec.Opaque{"pull": "f"}},
		"no map":              {Identity: "web.data", Body: spec.Opaque{"pull": []any{"f"}}},
	} {
		_, err := realize(ctx, in, nil)
		refusal(t, err, "web", want)
		is(t, ctx, string(in.Identity), spec.Opaque{}, "absent")
	}
}

// TestAnExternalVolumeIsNeverFilled: it is mounted as it is (D-VOL-5).
func TestAnExternalVolumeIsNeverFilled(t *testing.T) {
	ctx := filled(t)
	there := t.TempDir()
	body := spec.Opaque{"host": there, "external": true, "from": "box", "pull": []any{map[string]any{"url": "https://example.invalid/f"}}}
	placed(t, ctx, "web.data", body, nil)
	if entries, err := os.ReadDir(there); err != nil || len(entries) != 0 {
		t.Errorf("an external volume was written: %v, %v", entries, err)
	}
}

// TestARealizeAddsASource: the files of a directory are added, and a file that is there stays.
func TestARealizeAddsASource(t *testing.T) {
	ctx := filled(t)
	from := t.TempDir()
	must(t, os.WriteFile(filepath.Join(from, "a"), []byte("source"), 0o600))
	must(t, os.WriteFile(filepath.Join(from, "b"), []byte("source"), 0o600))
	there := t.TempDir()
	must(t, os.WriteFile(filepath.Join(there, "b"), []byte("own"), 0o600))
	placed(t, ctx, "web.data", spec.Opaque{"host": there, "pull": []any{map[string]any{"source": from}}}, nil)
	for name, want := range map[string]string{"a": "source", "b": "own"} {
		if got, err := os.ReadFile(filepath.Join(there, name)); string(got) != want {
			t.Errorf("%s is %q, %v, want %q", name, got, err, want)
		}
	}
}

// TestAnEncryptedVolumeIsFilled: the files go into the mount, and are not readable where they are kept.
func TestAnEncryptedVolumeIsFilled(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, _, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	mount := filepath.Join(root, "run dir/volume/shop--db")
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", mount).Run() })
	from := filepath.Join(t.TempDir(), "seed")
	must(t, os.WriteFile(from, []byte("top secret text"), 0o600))
	body := spec.Opaque{"type": "encrypted", "pull": []any{map[string]any{"source": from}}}
	dir := string(placed(t, ctx, "shop.db", body, nil).Directory)
	if got, err := os.ReadFile(filepath.Join(dir, "seed")); string(got) != "top secret text" {
		t.Fatalf("the mount holds %q, %v", got, err)
	}
	if out, _ := exec.Command("grep", "-rl", "top secret text", filepath.Join(root, "data dir/volume/shop--db")).Output(); len(out) != 0 {
		t.Errorf("the text is readable in %s", out)
	}
}
