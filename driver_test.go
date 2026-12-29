package volume

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/plugintest"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
	"github.com/opencharly/spec/transport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// core stands in for the host service: its stores are maps, and its `exec` enters one container.
type core struct {
	pb.UnimplementedCharlyServer
	mu        sync.Mutex
	entry     map[string]json.RawMessage
	container []string
	// between runs before a secret is stored: what another call does, or the error the store has.
	between func(name string) error
	// nodes are what `project` answers, and call the context of the test, in which a transition reaches the driver.
	nodes map[string]spec.Resolved
	call  context.Context
	moved []string
}

func (c *core) Get(_ context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	var key spec.StoreKeyWire
	if err := json.Unmarshal(in.GetGet(), &key); err != nil {
		return nil, err
	}
	if key.HostPath != "" {
		dir, err := resolve(string(key.HostPath))
		if err != nil {
			return nil, callerror.Errorf("unavailable", "%s", err)
		}
		raw, err := json.Marshal(spec.StoreValueWire{HostPath: spec.Directory(dir)})
		return &pb.GetOutput{Get: raw}, err
	}
	if key.LocalDocument != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		return &pb.GetOutput{Get: c.entry["local_document"]}, nil
	}
	name, store := string(key.Secret), "secret"
	if key.State != nil {
		name, store = string(key.State.Identity+"/")+string(key.State.Name), "state"
	}
	if key.Artifact != "" {
		name, store = string(key.Artifact), "artifact"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	value, ok := c.entry[store+" "+name]
	if !ok {
		return nil, callerror.Errorf("not_found", "no %s %s", store, name)
	}
	raw, err := json.Marshal(map[string]json.RawMessage{store: value})
	return &pb.GetOutput{Get: raw}, err
}

func (c *core) Put(_ context.Context, in *pb.PutInput) (*pb.PutOutput, error) {
	var put map[string]json.RawMessage
	if err := json.Unmarshal(in.GetPut(), &put); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var kept json.RawMessage
	if v, ok := put["secret"]; ok {
		var name string
		if err := json.Unmarshal(put["key"], &name); err != nil {
			return nil, err
		}
		if c.between != nil {
			if err := c.between(name); err != nil {
				return nil, err
			}
		}
		if _, there := c.entry["secret "+name]; there {
			return nil, callerror.Errorf("conflict", "the secret %s has a value", name)
		}
		c.entry["secret "+name] = v
		kept = v
	} else {
		var key spec.StateKey
		if err := json.Unmarshal(put["key"], &key); err != nil {
			return nil, err
		}
		c.entry["state "+string(key.Identity)+"/"+string(key.Name)] = put["state"]
		kept = put["state"]
	}
	answer, err := json.Marshal(spec.PutOutput{Digest: spec.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256(kept)))})
	return &pb.PutOutput{Put: answer}, err
}

func (c *core) Exec(stream pb.Charly_ExecServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	var in spec.ExecInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return err
	}
	argv := append([]string{}, c.container...)
	for _, w := range in.Command {
		argv = append(argv, string(w))
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	var said strings.Builder
	cmd.Stderr = &said
	feed, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	go func() {
		defer func() { _ = feed.Close() }()
		for {
			frame, err := stream.Recv()
			if err != nil {
				return
			}
			var m spec.StreamWire
			if json.Unmarshal(frame.GetStreamJson(), &m) != nil || m.Chunk == nil {
				return
			}
			data, _ := base64.StdEncoding.DecodeString(string(m.Chunk.Data))
			_, _ = feed.Write(data)
		}
	}()
	out, err := cmd.Output()
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		return err
	}
	for name, text := range map[string]string{"stdout": string(out), "stderr": said.String()} {
		raw, _ := json.Marshal(spec.StreamWire{Chunk: &spec.StreamChunk{Stream: name, Data: spec.Base64(base64.StdEncoding.EncodeToString([]byte(text)))}})
		if err := stream.Send(&pb.TerminalFrame{StreamJson: raw}); err != nil {
			return err
		}
	}
	raw, _ := json.Marshal(spec.StreamWire{Exit: &spec.StreamExit{Exit_status: int64(cmd.ProcessState.ExitCode())}})
	return stream.Send(&pb.TerminalFrame{StreamJson: raw})
}

func resolve(p string) (string, error) {
	head, rest, _ := strings.Cut(p, "/")
	switch head {
	case "":
		return p, nil
	case "~":
		home, err := os.UserHomeDir()
		return filepath.Join(home, rest), err
	case "$CHARLY_DATA_HOME":
		dir, err := storeroot.DataDir()
		return filepath.Join(dir, rest), err
	case "$CHARLY_STATE_HOME":
		dir, err := storeroot.Dir(storeroot.RootState)
		return filepath.Join(dir, rest), err
	case "$CHARLY_CACHE_HOME":
		dir, err := storeroot.CacheDir()
		return filepath.Join(dir, rest), err
	case "$CHARLY_RUNTIME_DIR":
		return filepath.Join(os.Getenv("CHARLY_RUNTIME_DIR"), rest), nil
	case "$XDG_RUNTIME_DIR":
		return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), rest), nil
	}
	return "", errors.New("no directory for " + p)
}

// begin gives a test a core, and the roots of a machine of its own.
func begin(t *testing.T) (context.Context, *core, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", filepath.Join(root, "data dir")) // a space, so a word that is not quoted shows
	t.Setenv("CHARLY_RUNTIME_DIR", filepath.Join(root, "run dir"))
	if os.Getenv("XDG_RUNTIME_DIR") == "" { // a CI job has none, and core answers no empty path
		run := filepath.Join(root, "user run")
		must(t, os.Mkdir(run, 0o700))
		t.Setenv("XDG_RUNTIME_DIR", run)
	}
	c := &core{entry: map[string]json.RawMessage{}}
	wire, server := bufconn.Listen(1<<20), grpc.NewServer()
	pb.RegisterCharlyServer(server, c)
	go func() { _ = server.Serve(wire) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///core", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return wire.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return sdk.ContextWithExecutor(t.Context(), sdk.NewInProcExecutor(pb.NewCharlyClient(conn), "")), c, root
}

func placed(t *testing.T, ctx context.Context, id string, body spec.Opaque, parent spec.VenueOutput) spec.VolumePlace {
	t.Helper()
	out, err := realize(ctx, spec.RealizeInput{Identity: spec.Ref(id), Body: body, Parent: parent}, nil)
	if err != nil {
		t.Fatalf("realize %s: %v", id, err)
	}
	if out.Volume == nil || out.Venue != nil {
		t.Fatalf("realize %s answers %+v, want the place of a volume", id, out)
	}
	return *out.Volume
}

func is(t *testing.T, ctx context.Context, id string, body spec.Opaque, want string) {
	t.Helper()
	if got, err := status(ctx, spec.NodeInput{Identity: spec.Ref(id), Body: body}); err != nil || got.State != want {
		t.Fatalf("%s is %q, %v, want %s", id, got.State, err, want)
	}
}

func to(ctx context.Context, id string, body spec.Opaque, state string) error {
	return transition(ctx, spec.TransitionInput{Identity: spec.Ref(id), Body: body, To: state})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func refusal(t *testing.T, err error, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("error %v, want %q", err, p)
		}
	}
}

// TestTheDriverAnswersAsAPlugin runs a volume through a process of its own, as core does.
func TestTheDriverAnswersAsAPlugin(t *testing.T) {
	_, c, root := begin(t)
	plugin := plugintest.Start(t, "./cmd/serve", c)
	header := []byte(`{"call_id":"` + strings.Repeat("0", 32) + `","key":"driver:volume","project":"sha256:` + strings.Repeat("a", 64) + `","deadline":"60s"}`)
	const node = `{"identity":"web.data","body":{},"reference":{}`
	stream, err := plugin.Realize(t.Context(), &pb.RealizeInput{HeaderJson: header, Realize: []byte(node + `,"binding":[]}`)})
	must(t, err)
	reply, err := transport.StreamReply(stream, func([]byte) error { return nil })
	must(t, callerror.Received(err, nil))
	dir := filepath.Join(root, "data dir/volume/web--data")
	if want := `{"volume":{"directory":"` + dir + `"}}`; string(reply) != want {
		t.Errorf("realize answers %s, want %s", reply, want)
	}
	for _, step := range []struct{ to, state string }{{"stopped", "running"}, {"running", "running"}, {"absent", "absent"}} {
		_, err := plugin.Transition(t.Context(), &pb.TransitionInput{HeaderJson: header, Transition: []byte(node + `,"to":"` + step.to + `"}`)})
		must(t, callerror.Received(err, nil))
		out, err := plugin.Status(t.Context(), &pb.StatusInput{HeaderJson: header, Status: []byte(node + `}`)})
		must(t, callerror.Received(err, nil))
		if string(out.GetStatus()) != `{"state":"`+step.state+`"}` {
			t.Errorf("after %s the volume is %s", step.to, out.GetStatus())
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory is left: %v", err)
	}
}

// TestAFailingBackingCommandIsAnError drives a backing command to fail: the directory it makes is a file.
func TestAFailingBackingCommandIsAnError(t *testing.T) {
	ctx, _, root := begin(t)
	at := filepath.Join(root, "taken")
	body := spec.Opaque{"type": "bind", "host": at}
	must(t, os.WriteFile(at, []byte("x"), 0o600))
	_, err := realize(ctx, spec.RealizeInput{Identity: "blocked", Body: body}, nil)
	refusal(t, err, "internal", "a command ended with status 64")
	// The path is a file, and no directory was ever placed there: absent leaves it as it is.
	is(t, ctx, "blocked", body, "absent")
	must(t, to(ctx, "blocked", body, "absent"))
	if b, err := os.ReadFile(at); err != nil || string(b) != "x" {
		t.Errorf("the file at %s is %q, %v", at, b, err)
	}
}

// TestAnExternalEncryptedVolumeIsNotMade: an external volume that is not there is refused, never made.
func TestAnExternalEncryptedVolumeIsNotMade(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, _, _ := begin(t)
	body := spec.Opaque{"type": "encrypted", "external": true}
	_, err := realize(ctx, spec.RealizeInput{Identity: "guarded.db", Body: body}, nil)
	refusal(t, err, "guarded.db", "has no encrypted files at")
}

func TestADirectoryIsMadeKeptAndRemoved(t *testing.T) {
	ctx, _, root := begin(t)
	body := spec.Opaque{}
	is(t, ctx, "web.data", body, "absent")
	refusal(t, to(ctx, "web.data", body, "running"), "web.data", "not realized")
	must(t, to(ctx, "web.data", body, "absent"))
	dir := string(placed(t, ctx, "web.data", body, nil).Directory)
	if want := filepath.Join(root, "data dir/volume/web--data"); dir != want {
		t.Fatalf("the place is %q, want %q", dir, want)
	}
	must(t, os.WriteFile(filepath.Join(dir, "f"), []byte("kept"), 0o600))
	placed(t, ctx, "web.data", body, nil)
	if b, _ := os.ReadFile(filepath.Join(dir, "f")); string(b) != "kept" {
		t.Error("a second realize lost a file")
	}
	is(t, ctx, "web.data", body, "running")
	// The document names another place since: what was made is what goes, and nothing at the new place.
	other := t.TempDir()
	must(t, to(ctx, "web.data", spec.Opaque{"host": other}, "absent"))
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory is left: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a directory that charly never made is gone: %v", err)
	}
	is(t, ctx, "web.data", body, "absent")
}

// TestABindVolumeDeletedOutOfBandIsAbsent: the directory is gone while the place is still recorded.
func TestABindVolumeDeletedOutOfBandIsAbsent(t *testing.T) {
	ctx, _, root := begin(t)
	body := spec.Opaque{"type": "bind"}
	dir := filepath.Join(root, "data dir/volume/zz--gone")
	if p := placed(t, ctx, "zz.gone", body, nil); string(p.Directory) != dir {
		t.Fatalf("the place is %q, want %q", p.Directory, dir)
	}
	is(t, ctx, "zz.gone", body, "running")
	must(t, os.RemoveAll(dir))
	is(t, ctx, "zz.gone", body, "absent")
}

func TestAnExternalVolumeIsNeverMadeOrRemoved(t *testing.T) {
	ctx, _, root := begin(t)
	dir := filepath.Join(root, "mine")
	body := spec.Opaque{"host": dir, "external": true}
	_, err := realize(ctx, spec.RealizeInput{Identity: "shop", Body: body}, nil)
	refusal(t, err, "shop", dir)
	must(t, os.Mkdir(dir, 0o700))
	placed(t, ctx, "shop", body, nil)
	must(t, to(ctx, "shop", body, "absent"))
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the external volume is gone: %v", err)
	}
}

func TestAnEncryptedVolume(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, c, root := begin(t)
	body := spec.Opaque{"type": "encrypted"}
	mount, cipher := filepath.Join(root, "run dir/volume/shop--db"), filepath.Join(root, "data dir/volume/shop--db")
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", mount).Run() })
	dir := string(placed(t, ctx, "shop.db", body, nil).Directory)
	if dir != filepath.Join(mount, "files") {
		t.Fatalf("the place is %q", dir)
	}
	file := filepath.Join(dir, "f")
	must(t, os.WriteFile(file, []byte("top secret text"), 0o600))
	if out, _ := exec.Command("grep", "-rl", "top secret text", cipher).Output(); len(out) != 0 {
		t.Errorf("the text is readable in %s", out)
	}
	is(t, ctx, "shop.db", body, "running")
	// A realize while it is mounted keeps the mount. The file is held open across it: a realize that unmounted
	// and mounted again would fail, for an unmount does not succeed while a file of the mount is open, and so
	// would the realize.
	held, err := os.Open(file)
	must(t, err)
	if again := placed(t, ctx, "shop.db", body, nil); string(again.Directory) != dir {
		t.Errorf("realize again answers %q, want %q", again.Directory, dir)
	}
	must(t, held.Close())
	if b, _ := os.ReadFile(file); string(b) != "top secret text" {
		t.Errorf("after a realize again the file holds %q", b)
	}
	is(t, ctx, "shop.db", body, "running")
	must(t, to(ctx, "shop.db", body, "stopped"))
	is(t, ctx, "shop.db", body, "stopped")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the place is there while nothing is mounted: %v", err)
	}
	must(t, to(ctx, "shop.db", body, "running"))
	if b, _ := os.ReadFile(file); string(b) != "top secret text" {
		t.Errorf("after a restart the file holds %q", b)
	}
	// Its process dies: the kernel still lists the mount.
	must(t, exec.Command("pkill", "-9", "-f", mount).Run())
	is(t, ctx, "shop.db", body, "stopped")
	placed(t, ctx, "shop.db", body, nil)
	if b, _ := os.ReadFile(file); string(b) != "top secret text" {
		t.Errorf("after its process died the file holds %q", b)
	}
	must(t, to(ctx, "shop.db", body, "stopped"))
	// Without its key nothing is made anew over the old files.
	kept := c.entry
	c.entry = map[string]json.RawMessage{}
	for k, v := range kept {
		if strings.HasPrefix(k, "state ") {
			c.entry[k] = v
		}
	}
	_, err = realize(ctx, spec.RealizeInput{Identity: "shop.db", Body: body}, nil)
	refusal(t, err, "shop.db", "the secret volume-shop-db-", "is gone")
	c.entry = kept
	must(t, to(ctx, "shop.db", body, "running"))
	must(t, to(ctx, "shop.db", body, "absent"))
	for _, d := range []string{mount, cipher} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", d, err)
		}
	}
}

// TestAKeyThatAnotherCallStoredIsUsed (D-SEC-4): two calls make the same volume, and the other one's key is stored
// after this one found none.
func TestAKeyThatAnotherCallStoredIsUsed(t *testing.T) {
	ctx, c, _ := begin(t)
	c.between = func(name string) error {
		c.entry["secret "+name] = json.RawMessage(strconv.Quote(base64.StdEncoding.EncodeToString([]byte("the other key"))))
		return nil
	}
	if key, err := (volume{id: "shop.db"}).key(ctx, true); err != nil || string(key) != "the other key" {
		t.Errorf("%q, %v", key, err)
	}
	c.between = func(string) error { return callerror.Errorf("unavailable", "the store is locked") }
	_, err := (volume{id: "shop.other"}).key(ctx, true)
	refusal(t, err, "the store is locked")
}

// TestAnEncryptedVolumeDeletedOutOfBandIsAbsent: the cipher directory is gone while the place is still recorded.
func TestAnEncryptedVolumeDeletedOutOfBandIsAbsent(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, _, root := begin(t)
	body := spec.Opaque{"type": "encrypted"}
	mount, cipher := filepath.Join(root, "run dir/volume/zz--sealed"), filepath.Join(root, "data dir/volume/zz--sealed")
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", mount).Run() })
	placed(t, ctx, "zz.sealed", body, nil)
	is(t, ctx, "zz.sealed", body, "running")
	must(t, to(ctx, "zz.sealed", body, "stopped"))
	must(t, os.RemoveAll(cipher))
	is(t, ctx, "zz.sealed", body, "absent")
}

// TestAnEncryptedVolumeWhoseMountDirectoryIsGoneIsRemoved: the runtime directory is ephemeral (D-STORE-1), so
// the mount directory can be gone while the record stays; absent removes the cipher directory and succeeds.
func TestAnEncryptedVolumeWhoseMountDirectoryIsGoneIsRemoved(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, _, root := begin(t)
	body := spec.Opaque{"type": "encrypted"}
	mount, cipher := filepath.Join(root, "run dir/volume/zz--cleared"), filepath.Join(root, "data dir/volume/zz--cleared")
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", mount).Run() })
	placed(t, ctx, "zz.cleared", body, nil)
	must(t, to(ctx, "zz.cleared", body, "stopped"))
	must(t, os.RemoveAll(mount))
	must(t, to(ctx, "zz.cleared", body, "absent"))
	if _, err := os.Stat(cipher); !os.IsNotExist(err) {
		t.Errorf("the cipher directory is left: %v", err)
	}
	is(t, ctx, "zz.cleared", body, "absent")
}

// TestAnEncryptedVolumeInsideADeployment: its key goes to the venue as input, so no argument has it.
func TestAnEncryptedVolumeInsideADeployment(t *testing.T) {
	for _, tool := range []string{"gocryptfs", "fusermount3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on this machine", tool)
		}
	}
	ctx, c, _ := begin(t)
	home, run := t.TempDir(), t.TempDir()
	args := filepath.Join(home, "args")
	// The venue writes down the arguments of every command it is given.
	c.container = []string{"env", "-i", "PATH=/usr/bin:/bin", "HOME=" + home, "XDG_RUNTIME_DIR=" + run, "sh", "-c", `printf '%s\n' "$@" >>"$0"; exec "$@"`, args}
	body := spec.Opaque{"type": "encrypted"}
	mount := filepath.Join(run, "charly/volume/vm--web--db")
	t.Cleanup(func() { _ = exec.Command("fusermount3", "-uz", mount).Run() })
	dir := string(placed(t, ctx, "vm.web.db", body, spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}}).Directory)
	if dir != filepath.Join(mount, "files") {
		t.Fatalf("the place is %q", dir)
	}
	var record kept
	must(t, json.Unmarshal(c.entry["state vm.web.db/place"], &record))
	if record.Within != "vm" {
		t.Errorf("the record names the venue %q, want the parent deployment vm", record.Within)
	}
	must(t, os.WriteFile(filepath.Join(dir, "f"), []byte("top secret text"), 0o600))
	must(t, to(ctx, "vm.web.db", body, "stopped"))
	is(t, ctx, "vm.web.db", body, "stopped")
	must(t, to(ctx, "vm.web.db", body, "running"))
	if b, _ := os.ReadFile(filepath.Join(dir, "f")); string(b) != "top secret text" {
		t.Errorf("after a restart the file holds %q", b)
	}
	seen, err := os.ReadFile(args)
	must(t, err)
	keys := 0
	for name, raw := range c.entry {
		if !strings.HasPrefix(name, "secret ") {
			continue
		}
		keys++
		var key []byte
		must(t, json.Unmarshal(raw, &key))
		if strings.Contains(string(seen), string(key)) {
			t.Error("the key is among the arguments of a command")
		}
	}
	if keys != 1 || !strings.Contains(string(seen), "gocryptfs") {
		t.Errorf("%d keys, and the arguments %.80q", keys, seen)
	}
	must(t, to(ctx, "vm.web.db", body, "absent"))
	is(t, ctx, "vm.web.db", body, "absent")
}

func TestAVolumeOfTheEngine(t *testing.T) {
	podman(t)
	ctx, _, _ := begin(t)
	body := spec.Opaque{"type": "volume"}
	id := "zz-trial.data"
	t.Cleanup(func() { _ = exec.Command("podman", "volume", "rm", "-f", "charly-zz-trial--data").Run() })
	_, err := realize(ctx, spec.RealizeInput{Identity: spec.Ref(id), Body: spec.Opaque{"type": "volume", "external": true}}, nil)
	refusal(t, err, id, "charly-zz-trial--data")
	for range 2 {
		if p := placed(t, ctx, id, body, nil); p.EngineVolume != "charly-zz-trial--data" || p.Directory != "" {
			t.Fatalf("the place is %+v", p)
		}
	}
	is(t, ctx, id, body, "running")
	// Gone from the engine, the volume reports absent.
	if out, err := exec.Command("podman", "volume", "rm", "-f", "charly-zz-trial--data").CombinedOutput(); err != nil {
		t.Fatalf("podman volume rm: %v: %s", err, out)
	}
	is(t, ctx, id, body, "absent")
	must(t, to(ctx, id, body, "absent"))
	if exec.Command("podman", "volume", "exists", "charly-zz-trial--data").Run() == nil {
		t.Error("the volume is left")
	}
}

// TestAnEngineVolumeIsRemovedAtAbsent: the engine still holds the volume when core asks for absent.
func TestAnEngineVolumeIsRemovedAtAbsent(t *testing.T) {
	podman(t)
	ctx, _, _ := begin(t)
	body := spec.Opaque{"type": "volume"}
	const id, name = "zz-sweep.data", "charly-zz-sweep--data"
	t.Cleanup(func() { _ = exec.Command("podman", "volume", "rm", "-f", name).Run() })
	if p := placed(t, ctx, id, body, nil); p.EngineVolume != name || p.Directory != "" {
		t.Fatalf("the place is %+v", p)
	}
	is(t, ctx, id, body, "running")
	must(t, to(ctx, id, body, "absent"))
	if exec.Command("podman", "volume", "exists", name).Run() == nil {
		t.Error("the engine volume is left")
	}
}

// podman gives the test an engine with a store of its own. In the one of the user who runs the test, a container
// whose processes were killed makes podman 5 refuse every command, and the test would leave its volumes there.
func podman(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not on this machine")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	for _, name := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, "")
	}
	t.Cleanup(func() { // ends the process that podman keeps for its user namespace
		if out, err := exec.Command("podman", "system", "migrate").CombinedOutput(); err != nil {
			t.Errorf("podman system migrate: %v: %s", err, out)
		}
	})
}

// TestAVolumeInsideADeployment: the driver works in the venue around the volume, with the roots of that one.
func TestAVolumeInsideADeployment(t *testing.T) {
	ctx, c, _ := begin(t)
	home, data := t.TempDir(), filepath.Join(t.TempDir(), "app data")
	c.container = []string{"env", "-i", "PATH=/usr/bin:/bin", "HOME=" + home, "XDG_DATA_HOME=" + data}
	if v := os.Getenv("ZZ_VENUE"); v != "" {
		c.container, home, data = strings.Fields(v), "/root", "/srv/data"
	}
	there := func(dir string) bool {
		return exec.Command(c.container[0], append(c.container[1:len(c.container):len(c.container)], "test", "-d", dir)...).Run() == nil
	}
	body := spec.Opaque{}
	dir := string(placed(t, ctx, "vm.web.data", body, spec.VenueOutput{"shell": map[string]any{}, "access": []any{"exec"}}).Directory)
	if want := data + "/charly/volume/vm--web--data"; dir != want {
		t.Fatalf("the place is %q, want %q", dir, want)
	}
	if !there(dir) {
		t.Error("the directory is not in the venue")
	}
	is(t, ctx, "vm.web.data", body, "running")
	must(t, to(ctx, "vm.web.data", body, "absent"))
	if there(dir) {
		t.Error("the directory is left")
	}
	// Each form of a host path, as the venue has it.
	venue, _ := sdk.ExecutorFromContext(ctx)
	in := inside{venue}
	for host, want := range map[string]string{
		"/srv/x": "/srv/x", "~/x": home + "/x", "$CHARLY_DATA_HOME/x": data + "/charly/x", "$XDG_DATA_HOME": data,
		"$CHARLY_CONFIG_HOME/x": home + "/.config/charly/x", "$XDG_CACHE_HOME/x": home + "/.cache/x",
		"$CHARLY_RUNTIME_DIR/x": home + "/.local/state/charly/x", "$CHARLY_STATE_HOME": home + "/.local/state/charly",
	} {
		if got, err := in.dir(ctx, host); err != nil || got != want {
			t.Errorf("%s is %q, %v, want %q", host, got, err, want)
		}
	}
	if got, err := in.dir(ctx, "$XDG_RUNTIME_DIR/x"); err == nil {
		t.Errorf("a runtime directory that is not there is %q", got)
	}
}
