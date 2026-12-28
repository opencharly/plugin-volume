package volume

import (
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

type nodes map[string]spec.KindNode

// box declares the mount point `data` with that body, or none.
func box(point spec.Opaque) spec.KindNode {
	b := spec.KindNode{Kind: "candy", Body: spec.Opaque{"from": "base"}}
	if point != nil {
		point["path"] = "/data"
		b.Body["mount"] = map[string]any{"data": map[string]any(point)}
	}
	return b
}

// runs is a deployment of a node, with the entry for its mount `data`.
func runs(kind spec.Word, from string, entry map[string]any) spec.KindNode {
	return spec.KindNode{Kind: kind, Reference: map[string]spec.Ref{from: spec.Ref(from)},
		Body: spec.Opaque{"from": from, "mount": map[string]any{"data": entry, "log": map[string]any{}}}}
}

func on(volume string) map[string]any { return map[string]any{"name": volume} }

func reads(volume string) map[string]any { return map[string]any{"name": volume, "writable": false} }

func validate(t *testing.T, plugin pb.CharlyClient, identity string, body spec.Opaque, others nodes, stack map[string][]spec.Ref) ([]string, string) {
	t.Helper()
	for name, n := range others {
		if n.Identity == "" {
			n.Identity = spec.Ref(name)
		}
		if n.Reference == nil {
			n.Reference = map[string]spec.Ref{}
		}
		others[name] = n
	}
	if stack == nil {
		stack = map[string][]spec.Ref{}
	}
	got, failed := plugintest.Validate(t.Context(), t, plugin, "volume",
		spec.ValidateInput{Identity: spec.Ref(identity), Body: body, Reference: map[string]spec.Ref{}, Repo_root: "/repo", Node: others, Stack: stack})
	said := []string{}
	for _, d := range got {
		said = append(said, d.Message)
	}
	return said, failed
}

// TestWhoMayWriteAVolume: each case has the parts of its one message, or none.
func TestWhoMayWriteAVolume(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", nil)
	shared := func() spec.KindNode { return box(spec.Opaque{"lease": "shared"}) }
	in := func(namespace string, n spec.KindNode) spec.KindNode {
		n.Identity = spec.Ref(namespace)
		return n
	}
	for name, c := range map[string]struct {
		lease string
		node  nodes
		stack map[string][]spec.Ref
		want  []string
	}{
		"two writers of a point that says nothing": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("vm", "app", on("shop"))}, nil,
			[]string{"the pod a and the vm b write the volume shop"}},
		"three writers are one message": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop")), "c": runs("pod", "app", on("shop"))}, nil,
			[]string{"the pod a and the pod b and the pod c write"}},
		"one writer and a reader": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", reads("shop"))}, nil, nil},
		"a box that only reads":   {"", nodes{"app": box(spec.Opaque{}), "view": box(spec.Opaque{"writable": false}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "view", on("shop"))}, nil, nil},
		"a reader that is made a writer": {"", nodes{"app": box(spec.Opaque{}), "view": box(spec.Opaque{"writable": false}), "a": runs("pod", "app", on("shop")),
			"b": runs("pod", "view", map[string]any{"name": "shop", "writable": true})}, nil, []string{"the pod a and the pod b write"}},
		"concurrent writers are safe": {"", nodes{"app": shared(), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop"))}, nil, nil},
		"the volume tightens the lease": {"exclusive", nodes{"app": shared(), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop"))}, nil,
			[]string{"the pod a and the pod b write"}},
		"one box of two is exclusive": {"", nodes{"app": shared(), "db": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "db", on("shop"))}, nil,
			[]string{"the pod a and the pod b write"}},
		"an exclusive reader beside two writers": {"", nodes{"app": shared(), "db": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop")), "c": runs("pod", "db", reads("shop"))}, nil,
			[]string{"the pod a and the pod b write"}},
		"a shared volume at an exclusive point": {"shared", nodes{"app": box(spec.Opaque{"lease": "exclusive"}), "a": runs("pod", "app", on("shop"))}, nil,
			[]string{"the volume shop has `lease: shared`", "the box app", "the pod a", "data"}},
		"a candy of the stack declares the point": {"shared", nodes{"app": box(nil), "store": box(spec.Opaque{}), "a": runs("pod", "app", on("shop"))}, map[string][]spec.Ref{"app": {"store"}},
			[]string{"the box app"}},
		"the strictest of two candies": {"shared", nodes{"app": shared(), "store": box(spec.Opaque{}), "a": runs("pod", "app", on("shop"))}, map[string][]spec.Ref{"app": {"store"}},
			[]string{"the box app"}},
		"the strictest of two candies, the other way round": {"shared", nodes{"app": box(spec.Opaque{}), "store": shared(), "a": runs("pod", "app", on("shop"))}, map[string][]spec.Ref{"app": {"store"}},
			[]string{"the box app"}},
		"one of two candies writes": {"", nodes{"app": box(spec.Opaque{"writable": false}), "store": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop"))},
			map[string][]spec.Ref{"app": {"store"}}, []string{"the pod a and the pod b write"}},
		"an instance runs the box of its origin": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "a", on("shop"))}, nil,
			[]string{"the pod a and the pod b write"}},
		"a mount no candy declares": {"", nodes{"app": box(nil), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop"))}, nil, nil},
		"the same with an exclusive volume": {"exclusive", nodes{"app": box(nil), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("shop"))}, nil,
			[]string{"the pod a and the pod b write"}},
		"another volume": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("pod", "app", on("other")), "c": runs("pod", "app", map[string]any{"name": nil})}, nil, nil},
		"the same name in another project": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")),
			"lib.b": in("b", runs("pod", "app", on("shop")))}, nil, nil},
		"a kind that mounts nothing": {"", nodes{"app": box(spec.Opaque{}), "a": runs("pod", "app", on("shop")), "b": runs("later", "app", on("shop"))}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			body := spec.Opaque{"description": "d"}
			if c.lease != "" {
				body["lease"] = c.lease
			}
			got, failed := validate(t, plugin, "shop", body, c.node, c.stack)
			if failed != "" || len(got) != min(len(c.want), 1) {
				t.Fatalf("answered %q, error %q, want %q", got, failed, c.want)
			}
			for _, part := range c.want {
				if !strings.Contains(got[0], part) || !strings.Contains(got[0], "D-VAL-18") {
					t.Errorf("%q does not say %q", got[0], part)
				}
			}
		})
	}
	// A volume written in a deployment: its name in `name:` has the name of the deployment before it.
	inner, failed := validate(t, plugin, "a.files", spec.Opaque{"description": "d"}, nodes{"app": box(spec.Opaque{}),
		"a": runs("pod", "app", on("a.files")), "b": runs("pod", "app", on("a.files")), "c": runs("pod", "app", on("c.files"))}, nil)
	if failed != "" || len(inner) != 1 || !strings.Contains(inner[0], "the pod a and the pod b write the volume a.files") {
		t.Errorf("a volume written in a pod: %q, error %q", inner, failed)
	}
	// Both nodes in an imported project: `name:` is a node of that project.
	got, failed := validate(t, plugin, "lib.shop", spec.Opaque{"description": "d"}, nodes{"app": box(spec.Opaque{}),
		"lib.a": in("a", runs("pod", "app", on("shop"))), "lib.web.b": in("web.b", runs("pod", "app", on("shop"))), "c": runs("pod", "app", on("shop"))}, nil)
	if failed != "" || len(got) != 1 || !strings.Contains(got[0], "the pod lib.a and the pod lib.web.b write the volume lib.shop") {
		t.Errorf("in an imported project: %q, error %q", got, failed)
	}
}

func TestTwoVolumesHaveNoSharedPlace(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", nil)
	at := func(host string) nodes {
		return nodes{"b": {Kind: "volume", Body: spec.Opaque{"host": host}}, "none": {Kind: "volume", Body: spec.Opaque{}}, "pod": {Kind: "pod", Body: spec.Opaque{"host": host}}}
	}
	for _, c := range []struct {
		volume, host, other string
		wrong               bool
	}{
		{"c", "/srv/shop", "/srv/shop", true},
		{"c", "/srv/shop/", "/srv//shop", true},
		{"c", "~/shop", "~/shop", true},
		{"c", "/srv/shop", "/srv/shop2", false},
		{"c", "/srv/shop", "/srv/shop/part", false},
		{"a", "/srv/shop", "/srv/shop", false}, // b reports it
	} {
		got, failed := validate(t, plugin, c.volume, spec.Opaque{"description": "d", "host": c.host}, at(c.other), nil)
		if failed != "" || len(got) > 1 || (len(got) == 1) != c.wrong {
			t.Errorf("%s beside %s: %q, error %q", c.host, c.other, got, failed)
		}
		if len(got) == 1 && !strings.Contains(got[0], "the volumes b and c have one place on the host, "+strings.TrimSuffix(c.host, "/")) {
			t.Errorf("message %q", got[0])
		}
	}
	if got, failed := validate(t, plugin, "c", spec.Opaque{"description": "d"}, at("/srv/shop"), nil); failed != "" || len(got) != 0 {
		t.Errorf("a volume with no place of its own: %q, error %q", got, failed)
	}
}

// TestAnotherNodesFieldIsHeldToItsDefinition: a field that does not fit ends the call with an error that names
// both nodes, and is never skipped (D-ROLE-8).
func TestAnotherNodesFieldIsHeldToItsDefinition(t *testing.T) {
	plugin := plugintest.Start(t, "./cmd/serve", nil)
	pod := func(mount any) spec.KindNode {
		p := runs("pod", "app", on("shop"))
		p.Body["mount"] = mount
		return p
	}
	from := func(mount map[string]any, value any) spec.KindNode {
		p := runs("pod", "app", mount)
		p.Body["from"] = value
		return p
	}
	for name, c := range map[string]struct {
		at   string
		node nodes
	}{
		"mount":           {"web", nodes{"web": pod([]any{"data"})}},
		"entry":           {"web", nodes{"web": pod(map[string]any{"data": "shop"})}},
		"name":            {"web", nodes{"web": pod(map[string]any{"data": map[string]any{"name": 7}})}},
		"bad name":        {"web", nodes{"web": pod(map[string]any{"data": map[string]any{"name": "Not A Name"}})}},
		"writable":        {"web", nodes{"app": box(nil), "web": pod(map[string]any{"data": map[string]any{"name": "shop", "writable": "no"}})}},
		"point":           {"app", nodes{"app": {Kind: "candy", Body: spec.Opaque{"mount": map[string]any{"data": "/data"}}}, "web": runs("pod", "app", on("shop"))}},
		"points":          {"app", nodes{"app": {Kind: "candy", Body: spec.Opaque{"mount": 7}}, "web": runs("pod", "app", on("shop"))}},
		"point, lease":    {"app", nodes{"app": box(spec.Opaque{"lease": "many"}), "web": runs("pod", "app", on("shop"))}},
		"point, writable": {"app", nodes{"app": box(spec.Opaque{"writable": 1}), "web": runs("pod", "app", on("shop"))}},
		"from":            {"web", nodes{"web": from(on("shop"), 7)}},
		"bad from":        {"web", nodes{"web": from(on("shop"), "Not A Ref")}},
		"from, instance":  {"app", nodes{"app": from(nil, 7), "web": runs("pod", "app", on("shop"))}},
		"host":            {"disk", nodes{"disk": {Kind: "volume", Body: spec.Opaque{"host": "srv"}}}},
	} {
		got, failed := validate(t, plugin, "shop", spec.Opaque{"description": "d", "host": "/srv/shop"}, c.node, nil)
		if len(got) != 0 || !strings.Contains(failed, "invalid") || !strings.Contains(failed, " "+c.at) || !strings.Contains(failed, "shop") {
			t.Errorf("%s: answered %q, error %q", name, got, failed)
		}
	}
}
