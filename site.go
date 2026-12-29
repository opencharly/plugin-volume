package volume

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/shellquote"
	"github.com/opencharly/spec/spec"
)

// site is where a volume is realized: charly's own host, or the venue of the deployment around it (D-VOL-8).
// The storage runs the same commands in both.
type site interface {
	// dir is the directory that a host path stands for there (D-STORE-13).
	dir(ctx context.Context, host string) (string, error)
	// run runs a script with its arguments as $1, $2, … and answers its output and its exit status.
	run(ctx context.Context, stdin []byte, script string, args ...string) (string, int, error)
}

// kept is the record of a realized volume. It holds what a later call is not told: the storage as it was made,
// whatever the document says by then, and the deployment whose venue has it.
type kept struct {
	Type   string   `json:"type,omitempty"`
	Host   string   `json:"host,omitempty"`
	Within spec.Ref `json:"within,omitempty"`
	// Started says that the volume has the content of its `from`, which it gets once.
	Started bool `json:"started,omitempty"`
}

func (k kept) site(ctx context.Context) (site, error) {
	e, err := sdk.ExecutorForInvoke(ctx, string(k.Within))
	if err != nil {
		return nil, callerror.Errorf("internal", "%s", err)
	}
	if k.Within == "" {
		return here{e}, nil
	}
	return inside{e}, nil
}

func recordKey(id spec.Ref) spec.StateKey { return spec.StateKey{Identity: id, Name: "place"} }

func keep(ctx context.Context, id spec.Ref, record kept) error {
	e, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	value := spec.Opaque{}
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	_, err = e.Put(ctx, spec.PutInputWire{State: &value, Key: recordKey(id)})
	return err
}

// recall is empty for a volume that was never realized.
func recall(ctx context.Context, id spec.Ref) (kept, error) {
	var record kept
	e, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return record, err
	}
	key := recordKey(id)
	got, err := e.Get(ctx, spec.StoreKeyWire{State: &key})
	if answered(err, "not_found") || err == nil && got.State == nil {
		return record, nil
	}
	if err != nil {
		return record, err
	}
	raw, err := json.Marshal(got.State)
	if err != nil {
		return record, err
	}
	return record, json.Unmarshal(raw, &record)
}

// answered tells the error code of a store from any other error, such as that of a store that did not answer.
func answered(err error, code string) bool {
	var e *callerror.Error
	return errors.As(err, &e) && string(e.Said.Code) == code
}

// search is where a host tool is looked for: a plugin starts without an environment (D-PROTO-2).
const search = "PATH=/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin"

type here struct{ core *sdk.Executor }

func (h here) dir(ctx context.Context, host string) (string, error) {
	got, err := h.core.Get(ctx, spec.StoreKeyWire{HostPath: spec.HostPath(host)})
	return string(got.HostPath), err
}

func (h here) run(ctx context.Context, stdin []byte, script string, args ...string) (string, int, error) {
	home, err := h.dir(ctx, "~/")
	if err != nil {
		return "", 0, err
	}
	runtime, err := h.dir(ctx, "$XDG_RUNTIME_DIR")
	if err != nil {
		return "", 0, err
	}
	c := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", script, "sh"}, args...)...)
	c.Env = []string{search, "HOME=" + home, "XDG_RUNTIME_DIR=" + runtime}
	c.Stdin = bytes.NewReader(stdin)
	var out, said bytes.Buffer
	c.Stdout, c.Stderr = &out, &said
	err = c.Run()
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		return "", 0, callerror.Errorf("internal", "%s", err)
	}
	return answer(out.String(), said.String(), c.ProcessState.ExitCode())
}

type inside struct{ venue *sdk.Executor }

// roots are the roots of D-STORE-1 in a venue: charly's own override, then the variable of the specification,
// then its default; a relative one is ignored.
const roots = `
abs() { for p; do case $p in /*) printf '%s\n' "$p"; return;; esac; done; exit 1; }
base() { case $1 in
	CONFIG) abs "${XDG_CONFIG_HOME-}" "$HOME/.config";;
	DATA) abs "${XDG_DATA_HOME-}" "$HOME/.local/share";;
	STATE) abs "${XDG_STATE_HOME-}" "$HOME/.local/state";;
	CACHE) abs "${XDG_CACHE_HOME-}" "$HOME/.cache";;
	esac; }
case $1 in
'~/'*) abs "$HOME/${1#??}";;
'$CHARLY_RUNTIME_DIR'*) r=$(abs "${CHARLY_RUNTIME_DIR-}" "${XDG_RUNTIME_DIR:+$XDG_RUNTIME_DIR/charly}" "${CHARLY_STATE_HOME-}" "$(base STATE)/charly") && printf '%s\n' "$r${1#*_DIR}";;
'$XDG_RUNTIME_DIR'*) r=$(abs "${XDG_RUNTIME_DIR-}") && printf '%s\n' "$r${1#*_DIR}";;
'$CHARLY_'*) w=${1#*_}; w=${w%%_HOME*}; eval "own=\${CHARLY_${w}_HOME-}"; r=$(abs "$own" "$(base "$w")/charly") && printf '%s\n' "$r${1#*_HOME}";;
'$XDG_'*) w=${1#*_}; w=${w%%_HOME*}; r=$(base "$w") && printf '%s\n' "$r${1#*_HOME}";;
*) abs "$1";;
esac`

func (i inside) dir(ctx context.Context, host string) (string, error) {
	out, exit, err := i.run(ctx, nil, roots, host)
	if err == nil && exit != 0 {
		err = callerror.Errorf("unavailable", "the deployment around the volume has no directory for %s", host)
	}
	return strings.TrimSuffix(out, "\n"), err
}

func (i inside) run(ctx context.Context, stdin []byte, script string, args ...string) (string, int, error) {
	var input io.Reader // none, unless the script reads one
	if stdin != nil {
		input = bytes.NewReader(stdin)
	}
	return i.send(ctx, input, script, args...)
}

// send is run with an input that is read while the script runs, as a file of any size is.
func (i inside) send(ctx context.Context, input io.Reader, script string, args ...string) (string, int, error) {
	words := []string{"sh -c", shellquote.ShellQuote(script), "sh"}
	for _, a := range args {
		words = append(words, shellquote.ShellQuote(a))
	}
	out, said, exit, err := i.venue.RunCaptureInput(ctx, strings.Join(words, " "), "", input)
	if err != nil {
		return "", 0, err
	}
	return answer(out, said, exit)
}

// answer keeps the statuses up to 9 for the scripts themselves, and makes an error of any other one.
func answer(out, said string, exit int) (string, int, error) {
	if exit > 9 {
		return "", exit, callerror.Errorf("internal", "%s", strings.TrimSpace(fmt.Sprintf("a command ended with status %d: %s", exit, said)))
	}
	return out, exit, nil
}
