package volume

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

// A volume inside a deployment has its files in that deployment's venue, where no program of charly runs. It is
// filled on this host, in a directory of its own, and what is there is then sent to the venue.

// staging is an empty directory of this host for the files of the volume.
func (v volume) staging(ctx context.Context) (string, error) {
	core, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return "", err
	}
	state, err := (here{core}).dir(ctx, "$CHARLY_STATE_HOME")
	if err != nil {
		return "", err
	}
	stage := filepath.Join(state, "volume", v.foreign()+".staging")
	if err := os.RemoveAll(stage); err != nil { // of a realize that was cut off
		return "", err
	}
	return stage, os.MkdirAll(stage, 0o700)
}

// startAt is start for a volume of any site.
func (v volume) startAt(ctx context.Context, in spec.RealizeInput, at site, dir string) error {
	if in.Reference[v.from].Kind == "volume" {
		return v.clone(ctx, at, dir)
	}
	far, ok := at.(inside)
	if !ok {
		return v.start(ctx, in, dir)
	}
	stage, err := v.staging(ctx)
	if err != nil {
		return err
	}
	if err = v.start(ctx, in, stage); err == nil {
		err = far.put(ctx, stage, dir)
	}
	return errors.Join(err, os.RemoveAll(stage))
}

// put sends what the directory from of this host has into the directory into of the venue, and replaces
// nothing there (D-VOL-4). It goes through no link of the venue, which could lead out of the volume. A file
// takes its name only once it is whole.
func (i inside) put(ctx context.Context, from, into string) error {
	return filepath.WalkDir(from, func(at string, e fs.DirEntry, err error) error {
		if err != nil || at == from {
			return err
		}
		name, err := filepath.Rel(from, at)
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		there, mode := path.Join(into, filepath.ToSlash(name)), fmt.Sprintf("%o", info.Mode().Perm())
		switch {
		case e.IsDir():
			_, exit, err := i.run(ctx, nil, fail+`[ ! -L "$1" ] || exit 1
[ ! -d "$1" ] || exit 0
[ ! -e "$1" ] || exit 1
mkdir -m "$2" -- "$1" || fail`, there, mode)
			if err == nil && exit != 0 {
				return fs.SkipDir // what is there is no directory, and stays
			}
			return err
		case e.Type() == fs.ModeSymlink:
			to, err := os.Readlink(at)
			if err != nil {
				return err
			}
			_, _, err = i.run(ctx, nil, fail+`[ -e "$1" ] || [ -L "$1" ] || ln -s -- "$2" "$1" || fail`, there, to)
			return err
		default:
			file, err := os.Open(at)
			if err != nil {
				return err
			}
			_, _, err = i.send(ctx, file, fail+`if [ -e "$1" ] || [ -L "$1" ]; then cat >/dev/null; exit 0; fi
part=$(mktemp "${1%/*}/.charly-part.XXXXXX") || fail
cat >"$part" && chmod "$2" "$part" && ln -- "$part" "$1" || { rm -f -- "$part"; fail; }
rm -f -- "$part" || fail`, there, mode)
			return errors.Join(err, file.Close())
		}
	})
}

// sent is the store of a `pull` whose volume is in a venue.
type sent struct {
	at           inside
	staging, dir string
}

// Prepare does nothing: the staging directory is made empty before the rows run.
func (sent) Prepare() error { return nil }

func (s sent) Holds(ctx context.Context, rel string) (bool, error) {
	_, exit, err := s.at.run(ctx, nil, `[ -e "$1" ] || [ -L "$1" ] || exit 1`, path.Join(s.dir, rel))
	return err == nil && exit == 0, err
}

// Commit sends the staged files and then removes them here.
func (s sent) Commit(ctx context.Context) error {
	if err := s.at.put(ctx, s.staging, s.dir); err != nil {
		return err
	}
	staged, err := os.ReadDir(s.staging)
	for _, e := range staged {
		err = errors.Join(err, os.RemoveAll(filepath.Join(s.staging, e.Name())))
	}
	return err
}
