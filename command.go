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
	"github.com/opencharly/spec/spec"
)

// arguments is the config core sends for the command table of `charly volume`.
type arguments struct {
	Remove *struct {
		Name spec.Name `json:"name"`
	} `json:"remove"`
}

func command(ctx context.Context, c sdk.Command, a arguments) error {
	if a.Remove == nil {
		return errors.New("volume: name a command, remove")
	}
	return removeCommand(ctx, c, spec.Ref(a.Remove.Name))
}

// removeCommand is `charly volume remove`: it removes the storage of a volume of this machine that no
// configured deployment mounts (D-VOL-5). The node stays in the local document, which this command does not
// write (D-DOC-4).
func removeCommand(ctx context.Context, c sdk.Command, id spec.Ref) error {
	document, err := localDocument(ctx)
	if err != nil {
		return err
	}
	node, _ := document[string(id)].(map[string]any)
	body, ok := node["volume"].(map[string]any)
	if !ok {
		return fmt.Errorf("%s is no volume of this machine", id)
	}
	if by := mounting(document, string(id)); len(by) > 0 {
		return fmt.Errorf("%s is mounted by %s; remove that first with `charly deploy del`", id, strings.Join(by, ", "))
	}
	v, err := read(id, body)
	if err != nil {
		return err
	}
	if v.external {
		return fmt.Errorf("%s is external, and an external volume is never removed", id)
	}
	record, err := recall(ctx, id)
	if err != nil {
		return err
	}
	removed := record.Host != ""
	if removed {
		if err := transition(ctx, spec.TransitionInput{Identity: id, Body: body, To: "absent"}); err != nil {
			return err
		}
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

// localDocument is this machine's own document, as a tree.
func localDocument(ctx context.Context) (map[string]any, error) {
	core, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return nil, err
	}
	got, err := core.Get(ctx, spec.StoreKeyWire{LocalDocument: &struct{}{}})
	if err != nil {
		return nil, err
	}
	if got.LocalDocument == nil {
		return nil, errors.New("core answered without the local document")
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

// mounting are the deployments of the document, at any depth, that mount the volume by its name.
func mounting(document map[string]any, name string) []string {
	var found []string
	var walk func(at string, node map[string]any)
	walk = func(at string, node map[string]any) {
		for _, key := range slices.Sorted(maps.Keys(node)) {
			child, ok := node[key].(map[string]any)
			if !ok {
				continue
			}
			if key == "mount" {
				for _, m := range child {
					if mount, _ := m.(map[string]any); mount["name"] == name {
						found = append(found, at)
						break
					}
				}
				continue
			}
			// The body of a node stands under the word of its kind; a node written inside it has a name of its own.
			next := at
			switch key {
			case "pod", "vm", "local", "kubernetes", "agent":
			default:
				next = strings.TrimPrefix(at+"."+key, ".")
			}
			walk(next, child)
		}
	}
	walk("", document)
	return slices.Compact(found)
}
