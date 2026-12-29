package volume

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// rows is the list of what fills a volume, empty where it is absent.
func rows(body spec.Opaque) ([]spec.Pull, error) {
	list, ok := body["pull"].([]any)
	if !ok && body["pull"] != nil {
		return nil, errors.New("its `pull` is no list")
	}
	pulls := make([]spec.Pull, 0, len(list))
	for _, row := range list {
		entry, ok := row.(map[string]any)
		if !ok {
			return nil, errors.New("an entry of its `pull` is no map")
		}
		pulls = append(pulls, entry)
	}
	return pulls, nil
}

// fillable refuses a volume whose filling this driver does not serve, before anything is made: a volume that
// stayed empty without a word would look filled. An external volume is never filled (D-VOL-5).
func (v volume) fillable(in spec.RealizeInput) error {
	switch {
	case v.external:
		return nil
	case v.from == "" && len(v.pull) == 0:
		return nil
	case v.from != "" && in.Reference[v.from].Kind == "volume":
		return fmt.Errorf("it is a clone of %s, and no volume is cloned yet", v.from)
	case v.from != "" && in.Artifact.Digest == "":
		return fmt.Errorf("core gave no image of %s", v.from)
	}
	for _, row := range v.pull {
		_, arm, err := deploykit.DecodePull(row)
		if err != nil {
			return err
		}
		if arm != deploykit.PullURL {
			return fmt.Errorf("a `%s` row of `pull` is not served", arm)
		}
	}
	return nil
}

// fill puts what `pull` lists into the volume, whose files are in the directory dir of the site at, and
// replaces none of them (D-PULL-1, D-VOL-4).
func fill(ctx context.Context, v volume, at site, dir spec.Directory) (err error) {
	if v.external || len(v.pull) == 0 {
		return nil
	}
	env := deploykit.PullEnv{
		VolumeRoot: string(dir),
		ResolveSecret: func(name string) (string, error) {
			return secret(ctx, spec.Name(name))
		},
	}
	// A plugin has no environment, so core says where the roots are (D-PROTO-24).
	core, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return err
	}
	for root, place := range map[string]*string{
		"$CHARLY_STATE_HOME": &env.LockRoot, "$CHARLY_CACHE_HOME": &env.CacheRoot, "$CHARLY_RUNTIME_DIR": &env.RuntimeRoot,
	} {
		if *place, err = (here{core}).dir(ctx, root); err != nil {
			return err
		}
	}
	if far, ok := at.(inside); ok { // the rows write on this host, and the store sends what they write
		stage, err := v.staging(ctx)
		if err != nil {
			return err
		}
		env.VolumeRoot, env.Store = stage, sent{at: far, staging: stage, dir: string(dir)}
		// A failed row leaves nothing behind: the core's cache keeps what was downloaded.
		defer func() { err = errors.Join(err, os.RemoveAll(stage)) }()
	}
	run, err := deploykit.RunVolumePull(ctx, deploykit.VolumePullRequest{VolumeName: v.foreign(), Entries: v.pull, Env: env})
	if err == nil {
		err = run.Wait(ctx)
	}
	if err != nil {
		return callerror.Errorf("unavailable", "%s", fmt.Errorf("the volume %s: %w", v.id, err))
	}
	return nil
}

// secret is the value of a secret of the credential store.
func secret(ctx context.Context, name spec.Name) (string, error) {
	e, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return "", err
	}
	got, err := e.Get(ctx, spec.StoreKeyWire{Secret: name})
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(string(got.Secret))
	return string(raw), err
}
