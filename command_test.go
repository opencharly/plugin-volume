package volume

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func document(t *testing.T, c *core, yaml string) {
	t.Helper()
	raw, err := json.Marshal(spec.StoreValueWire{LocalDocument: &spec.LocalDocument{Content: spec.Base64(base64.StdEncoding.EncodeToString([]byte(yaml))), Read: spec.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(yaml))))}})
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
	ctx = sdk.ContextWithCallHeader(ctx, []byte(`{"call_id":"c","key":"subcommand:volume","project":""}`))
	err := command(ctx, sdk.Command{Format: format, Stdout: &out}, a)
	return out.String(), err
}

// Project and Transition stand in for core's rows: the nodes are those of the test, and a transition goes to the
// driver with the node's body.
func (c *core) Project(_ context.Context, in *pb.ProjectInput) (*pb.ProjectOutput, error) {
	var req struct{ Identity string }
	if err := json.Unmarshal(in.GetProject(), &req); err != nil {
		return nil, err
	}
	node, ok := c.nodes[req.Identity]
	if !ok {
		return nil, callerror.Errorf("not_found", "no node %s", req.Identity)
	}
	raw, err := json.Marshal(node)
	return &pb.ProjectOutput{Project: raw}, err
}

func (c *core) Transition(_ context.Context, in *pb.TransitionInput) (*pb.TransitionOutput, error) {
	var req spec.TransitionRequest
	if err := json.Unmarshal(in.GetTransition(), &req); err != nil {
		return nil, err
	}
	c.moved = append(c.moved, string(req.Identity)+" "+req.To)
	err := transition(c.call, spec.TransitionInput{Identity: req.Identity, Body: c.nodes[string(req.Identity)].Value, To: req.To})
	return &pb.TransitionOutput{Transition: []byte(`{}`)}, err
}

func node(kind string, value spec.Opaque) spec.Resolved {
	return spec.Resolved{Kind: spec.Word(kind), Digest: spec.Digest("sha256:" + strings.Repeat("0", 64)), Value: value}
}

// mountOf is the resolved value of a deployment that mounts the volume of the name.
func mountOf(name string) spec.Opaque {
	return spec.Opaque{"mount": map[string]any{"m": map[string]any{"name": name}}}
}

// TestAVolumeIsRemovedWhenNoDeploymentMountsIt (D-VOL-5): at any depth; an external one never is.
func TestAVolumeIsRemovedWhenNoDeploymentMountsIt(t *testing.T) {
	ctx, c, root := begin(t)
	t.Setenv("CHARLY_STATE_HOME", filepath.Join(root, "state"))
	dir := string(placed(t, ctx, "models", spec.Opaque{}, nil).Directory)
	must(t, os.WriteFile(filepath.Join(dir, "m"), []byte("x"), 0o600))
	c.call = ctx
	const volume = "models:\n  volume: {description: d}\n"
	for _, deployed := range []struct {
		by, document string
		web          spec.Opaque // the resolved value of web, which a node of the project may answer
	}{
		{"web", "web:\n  pod: {}\n", mountOf("models")},
		{"app.api", "app:\n  pod: {}\n  api:\n    pod: {}\n", nil},
		{"web", "web:\n  pod: {mount: {m: {name: models}}}\n", nil},
	} {
		document(t, c, volume+deployed.document)
		c.nodes = map[string]spec.Resolved{"models": node("volume", spec.Opaque{}), "web": node("pod", deployed.web), "app": node("pod", nil), "app.api": node("pod", mountOf("models"))}
		_, err := removed(ctx, "models", "text")
		refusal(t, err, "models", "mounted by "+deployed.by+";")
	}
	document(t, c, volume+"web:\n  pod: {}\n")
	c.nodes = map[string]spec.Resolved{"models": node("volume", spec.Opaque{"external": true, "host": "/srv/m"}), "web": node("pod", mountOf("other"))}
	_, err := removed(ctx, "models", "text")
	refusal(t, err, "external")
	document(t, c, "app:\n  pod: {}\n  data:\n    volume: {}\n")
	c.nodes = map[string]spec.Resolved{"app": node("pod", nil), "app.data": node("volume", spec.Opaque{})}
	_, err = removed(ctx, "app.data", "text")
	refusal(t, err, "written inside app")
	c.nodes["web"] = node("pod", nil)
	_, err = removed(ctx, "web", "text")
	refusal(t, err, "web is a pod, not a volume")
	if len(c.moved) != 0 {
		t.Fatalf("a refused removal moved %v", c.moved)
	}
	c.nodes["models"] = node("volume", spec.Opaque{})
	// `driver:` is a field of the document, though its keys are the words of the deployment kinds (D-DRV-1).
	document(t, c, "driver:\n  pod: podman\n"+volume+"web:\n  pod: {}\n")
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
	if said != "models has no storage\n" || strings.Join(c.moved, ",") != "models absent,models absent" {
		t.Errorf("it says %q and moved %v", said, c.moved)
	}
}
