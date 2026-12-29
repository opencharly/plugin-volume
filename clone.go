package volume

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/opencharly/spec/spec"
)

// clone starts the volume, whose files are in the directory dir of the site at, as a copy of the volume that
// `from` names (D-VOL-7). That one is made already: an empty volume in place of a copy would look filled. It is
// left as it was, so an encrypted one that was not mounted is not mounted after.
func (v volume) clone(ctx context.Context, at site, dir string) (err error) {
	id := spec.Ref(v.from)
	record, err := recall(ctx, id)
	if err != nil {
		return err
	}
	if record.Host == "" {
		return fmt.Errorf("it is a clone of %s, which is not made yet", id)
	}
	if record.Within != "" {
		return fmt.Errorf("it is a clone of %s, which is inside a deployment, and such a volume is not cloned", id)
	}
	source := volume{id: id, backing: record.Type, host: record.Host}
	host, err := record.site(ctx)
	if err != nil {
		return err
	}
	keeps := backings[source.backing]
	before, err := keeps.state(ctx, host, source)
	if err != nil {
		return err
	}
	place, err := keeps.open(ctx, host, source, false)
	if err != nil {
		return err
	}
	if before != "running" {
		defer func() { err = errors.Join(err, keeps.close(ctx, host, source)) }()
	}
	files := place.Directory
	if source.backing == "volume" {
		if files, err = (engine{}).files(ctx, host, source); err != nil {
			return err
		}
	}
	if far, ok := at.(inside); ok {
		return far.put(ctx, string(files), dir)
	}
	stage := filepath.Join(dir, staged)
	if err := os.RemoveAll(stage); err != nil { // of a realize that was cut off
		return err
	}
	if _, _, err = host.run(ctx, nil, fail+`cp -a -- "$1" "$2" || fail`, string(files), stage); err == nil { // a part of it is never the volume's
		err = merge(stage, dir)
	}
	return errors.Join(err, os.RemoveAll(stage))
}
