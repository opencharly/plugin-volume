package volume

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// arguments is the config core sends for the command table of `charly volume`: core starts no command that the
// table does not have (D-CLI-8).
type arguments struct {
	Remove struct {
		Name spec.Ref `json:"name"`
	} `json:"remove"`
}

func command(ctx context.Context, c sdk.Command, a arguments) error {
	return removeCommand(ctx, c, a.Remove.Name)
}

// removeCommand is `charly volume remove`: it removes the storage of a volume that no configured deployment
// mounts (D-VOL-5). Core holds the volume's lock for the command (D-DEP-4), resolves every node (D-DEF-3) and
// calls the driver. The node stays in its document, which this command does not write (D-DOC-4).
func removeCommand(ctx context.Context, c sdk.Command, id spec.Ref) error {
	core, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return err
	}
	node, err := core.Project(ctx, string(id))
	if err != nil {
		return err
	}
	if node.Kind != "volume" {
		return fmt.Errorf("%s is a %s, not a volume", id, node.Kind)
	}
	by, err := mounting(ctx, core, id)
	if err != nil {
		return err
	}
	if len(by) > 0 {
		return fmt.Errorf("%s is mounted by %s; remove that first with `charly deploy del`", id, strings.Join(by, ", "))
	}
	if external, _ := node.Value["external"].(bool); external {
		return fmt.Errorf("%s is external, and an external volume is never removed", id)
	}
	record, err := recall(ctx, id)
	if err != nil {
		return err
	}
	removed := record.Host != ""
	if err := core.Transition(ctx, "kind:volume", spec.TransitionRequest{Identity: id, To: "absent"}); err != nil {
		return err
	}
	if c.Format == "json" {
		return json.NewEncoder(c.Stdout).Encode(map[string]any{"volume": id, "removed": removed})
	}
	said := "removed the storage of " + string(id)
	if !removed {
		said = string(id) + " has no storage"
	}
	_, err = fmt.Fprintln(c.Stdout, said)
	return err
}

// mounting are the deployments of this machine that mount the volume by its name: as their resolved value has it,
// and as this machine's document writes it, for a node of the project with the same name answers for the former
// (D-ROLE-9). Core says which entries of the document are nodes: a field such as `driver:` is keyed by the same words
// (D-LOAD-2).
func mounting(ctx context.Context, core *sdk.Executor, id spec.Ref) ([]string, error) {
	document, err := localDocument(ctx, core)
	if err != nil {
		return nil, err
	}
	var by []string
	for _, d := range deployments("", document) {
		resolved, err := core.Project(ctx, d.name)
		var said *callerror.Error
		if errors.As(err, &said) && said.Said.Code == "not_found" {
			continue
		}
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(string(id), d.name+".") {
			return nil, fmt.Errorf("%s is written inside %s, and goes with that deployment", id, d.name)
		}
		if names(resolved.Value["mount"], id) || names(d.node["mount"], id) {
			by = append(by, d.name)
		}
	}
	return by, nil
}

// names says whether a mount of the map names the volume.
func names(mount any, id spec.Ref) bool {
	named, _ := mount.(map[string]any)
	for _, m := range named {
		if written, _ := m.(map[string]any); written["name"] == string(id) {
			return true
		}
	}
	return false
}

// localDocument is this machine's own document, as a tree.
func localDocument(ctx context.Context, core *sdk.Executor) (map[string]any, error) {
	got, err := core.Get(ctx, spec.StoreKeyWire{LocalDocument: &struct{}{}})
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(string(got.LocalDocument.Content))
	if err != nil {
		return nil, fmt.Errorf("the local document: %w", err)
	}
	document := map[string]any{}
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("the local document: %w", err)
	}
	return document, nil
}

// candidate is one that may be a deployment: its name and what the document writes under it.
type candidate struct {
	name string
	node map[string]any
}

// deployments are the entries below at that carry the word of a deployment kind, with those written inside them
// (D-NEST-1).
func deployments(at string, nodes map[string]any) []candidate {
	var found []candidate
	for _, key := range slices.Sorted(maps.Keys(nodes)) {
		node, ok := nodes[key].(map[string]any)
		if !ok {
			continue
		}
		for _, kind := range []string{"pod", "vm", "local", "kubernetes", "agent"} {
			if _, ok := node[kind]; ok {
				name := strings.TrimPrefix(at+"."+key, ".")
				body, _ := node[kind].(map[string]any)
				found = append(append(found, candidate{name, body}), deployments(name, node)...)
				break
			}
		}
	}
	return found
}
