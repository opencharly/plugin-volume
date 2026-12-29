package volume

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

func document(t *testing.T, c *core, yaml string) {
	t.Helper()
	raw, err := json.Marshal(spec.StoreValueWire{LocalDocument: &spec.LocalDocument{Content: spec.Base64(base64.StdEncoding.EncodeToString([]byte(yaml)))}})
	must(t, err)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entry["local_document"] = raw
}

func removed(ctx context.Context, name, format string) (string, error) {
	var out bytes.Buffer
	a := arguments{}
	if err := json.Unmarshal([]byte(`{"remove":{"name":"`+name+`"}}`), &a); err != nil {
		return "", err
	}
	err := command(ctx, sdk.Command{Format: format, Stdout: &out}, a)
	return out.String(), err
}

// TestAVolumeIsRemovedWhenNoDeploymentMountsIt (D-VOL-5): at any depth; an external one never is.
func TestAVolumeIsRemovedWhenNoDeploymentMountsIt(t *testing.T) {
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	dir := string(placed(t, ctx, "models", spec.Opaque{}, nil).Directory)
	must(t, os.WriteFile(filepath.Join(dir, "m"), []byte("x"), 0o600))
	const node = "models:\n  volume: {description: d}\n"
	for by, mounted := range map[string]string{
		"web":     "web:\n  pod:\n    mount:\n      m: {name: models}\n",
		"app.api": "app:\n  pod: {}\n  api:\n    pod:\n      mount:\n        m: {name: models}\n",
	} {
		document(t, c, node+mounted)
		_, err := removed(ctx, "models", "text")
		refusal(t, err, "models", "mounted by "+by+";")
	}
	document(t, c, "models:\n  volume: {external: true, host: /srv/m}\n")
	_, err := removed(ctx, "models", "text")
	refusal(t, err, "external")
	document(t, c, node)
	_, err = removed(ctx, "other", "text")
	refusal(t, err, "other is no volume")
	if _, err := os.Stat(filepath.Join(dir, "m")); err != nil {
		t.Fatalf("a refused removal touched the files: %v", err)
	}
	said, err := removed(ctx, "models", "json")
	must(t, err)
	if strings.TrimSpace(said) != `{"removed":true,"volume":"models"}` {
		t.Errorf("it says %q", said)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the storage is left")
	}
	said, err = removed(ctx, "models", "text")
	must(t, err)
	if said != "models has no storage\n" {
		t.Errorf("it says %q", said)
	}
}
