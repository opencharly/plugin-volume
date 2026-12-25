package volume

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

// exclusive is the lease that admits one writer (D-VOL-6).
const exclusive = "exclusive"

// rules checks a volume against the other nodes of the load (D-VAL-18): who writes it at one time, and which
// other volume has its place.
func rules(_ context.Context, node spec.ValidateInput) ([]string, error) {
	own, err := text(node.Body, "lease", "#LeaseModeWord")
	if err != nil {
		return nil, err
	}
	var broken, writers []string
	alone := own == exclusive
	for _, at := range slices.Sorted(maps.Keys(node.Node)) {
		other := node.Node[at]
		if other.Kind != "pod" && other.Kind != "vm" {
			continue
		}
		mounted, err := mounts(node, at)
		if err != nil {
			return nil, fmt.Errorf("the %s %s, which %s is compared with: %w", other.Kind, at, node.Identity, err)
		}
		for _, m := range mounted {
			alone = alone || m.lease == exclusive
			if own == "shared" && m.lease == exclusive {
				broken = append(broken, fmt.Sprintf("the volume %s has `lease: shared`, and the box %s, which the %s %s runs, declares the mount point %s `exclusive` (D-VAL-18)",
					node.Identity, m.box, other.Kind, at, m.name))
			}
		}
		if slices.ContainsFunc(mounted, func(m mount) bool { return m.writes }) {
			writers = append(writers, fmt.Sprintf("the %s %s", other.Kind, at))
		}
	}
	if alone && len(writers) > 1 {
		broken = append(broken, fmt.Sprintf("%s write the volume %s, which admits one writer: give all but one of them `writable: false`, or a volume of its own (D-VAL-18)",
			strings.Join(writers, " and "), node.Identity))
	}
	shared, err := samePlace(node)
	return append(broken, shared...), err
}

// mount is one mount of the volume: the name of its mount point, the box that declares the point with its
// lease, both empty where none does, and whether the deployment writes there.
type mount struct {
	name, box, lease string
	writes           bool
}

// mounts are the mounts of the volume by one deployment.
func mounts(node spec.ValidateInput, at string) ([]mount, error) {
	deployment := node.Node[at]
	// `name:` is a node of the deployment's own project (D-VOL-2), and at is its identity there behind the
	// namespace of that project.
	namespace := strings.TrimSuffix(at, string(deployment.Identity))
	entries, err := table(deployment.Body, "mount")
	if err != nil {
		return nil, err
	}
	var found []mount
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		entry, err := table(entries, name)
		if err != nil {
			return nil, err
		}
		volume, err := text(entry, "name", "#Name")
		if err != nil {
			return nil, err
		}
		if volume == "" || namespace+volume != string(node.Identity) {
			continue
		}
		m, err := declared(node, at, name)
		if err != nil {
			return nil, err
		}
		if m.writes, err = truth(entry, "writable", m.writes); err != nil {
			return nil, err
		}
		found = append(found, m)
	}
	return found, nil
}

// declared is the mount point of that name in the stack of the box the deployment runs. The strictest lease of
// several candies that declare it counts, and one of them that writes is enough. A name that no candy declares
// is the deployment's own, and it writes there (D-VOL-2).
func declared(node spec.ValidateInput, at, name string) (mount, error) {
	m := mount{name: name, writes: true}
	box, err := boxOf(node, at)
	if err != nil {
		return m, err
	}
	found := false
	for _, candy := range append(slices.Clone(node.Stack[box]), spec.Ref(box)) {
		points, err := table(node.Node[string(candy)].Body, "mount")
		if err != nil {
			return m, fmt.Errorf("the candy %s: %w", candy, err)
		}
		if _, ok := points[name]; !ok {
			continue
		}
		point, err := table(points, name)
		if err != nil {
			return m, fmt.Errorf("the candy %s: %w", candy, err)
		}
		lease, err := text(point, "lease", "#LeaseModeWord")
		if err != nil {
			return m, fmt.Errorf("the candy %s: %w", candy, err)
		}
		writes, err := truth(point, "writable", true)
		if err != nil {
			return m, fmt.Errorf("the candy %s: %w", candy, err)
		}
		if m.lease != exclusive {
			m.lease = cmp.Or(lease, exclusive) // `exclusive` is the default of a mount point
		}
		m.box, m.writes = box, writes || found && m.writes
		found = true
	}
	return m, nil
}

// boxOf is the box a deployment runs: its `from:`, or that of the deployment it is an instance of (D-DEP-9).
// It is empty where the deployment starts from a source, which declares no mount point.
func boxOf(node spec.ValidateInput, at string) (string, error) {
	for range node.Node { // a reference is no cycle, and this ends if one is
		n := node.Node[at]
		if n.Kind == "candy" {
			return at, nil
		}
		if n.Kind != "pod" && n.Kind != "vm" {
			return "", nil
		}
		from, err := text(n.Body, "from", "#Ref")
		if err != nil {
			return "", fmt.Errorf("the %s %s: %w", n.Kind, at, err)
		}
		at = string(n.Reference[from])
	}
	return "", nil
}

// samePlace names each other volume at the host path of this one. Of two volumes the later name reports it, so
// that one mistake is one message.
func samePlace(node spec.ValidateInput) ([]string, error) {
	own, err := place(node.Body)
	if err != nil || own == "" {
		return nil, err
	}
	var broken []string
	for _, at := range slices.Sorted(maps.Keys(node.Node)) {
		if node.Node[at].Kind != "volume" || at > string(node.Identity) {
			continue
		}
		other, err := place(node.Node[at].Body)
		if err != nil {
			return nil, fmt.Errorf("the volume %s, which %s is compared with: %w", at, node.Identity, err)
		}
		if other == own {
			broken = append(broken, fmt.Sprintf("the volumes %s and %s have one place on the host, %s (D-VAL-18)", at, node.Identity, own))
		}
	}
	return broken, nil
}

// place is the host path a volume names, as it is written: a path of another form may be the same directory on
// one machine and another one on the next (D-STORE-13).
func place(body spec.Opaque) (string, error) {
	host, err := text(body, "host", "#HostPath")
	if err != nil || host == "" {
		return "", err
	}
	return path.Clean(host), nil
}

// table is the map a field holds, nil where it is absent.
func table(body map[string]any, field string) (map[string]any, error) {
	switch v := body[field].(type) {
	case nil:
		return nil, nil
	case map[string]any:
		return v, nil
	default:
		return nil, fmt.Errorf("its `%s` is no map", field)
	}
}

// text is the word a field holds, under its definition in the contract; empty where it is absent.
func text(body map[string]any, field, definition string) (string, error) {
	v, ok := body[field]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("its `%s` is no text", field)
	}
	if err := sdk.ValidateGenerated(definition, s); err != nil {
		return "", fmt.Errorf("its `%s`: %w", field, err)
	}
	return s, nil
}

// truth is the switch a field holds, or what holds where it is absent.
func truth(body map[string]any, field string, absent bool) (bool, error) {
	v, ok := body[field]
	if !ok || v == nil {
		return absent, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("its `%s` is no true or false", field)
	}
	return b, nil
}
