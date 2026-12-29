package volume

import (
	"context"
	"path"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// storage is one way to keep a volume. A row of backings is all that tells two of them apart (D-DRV-3).
type storage interface {
	// open makes what is missing, unless the volume is external, and answers the place of the files.
	open(ctx context.Context, at site, v volume, create bool) (spec.VolumePlace, error)
	close(ctx context.Context, at site, v volume) error
	remove(ctx context.Context, at site, v volume) error
	state(ctx context.Context, at site, v volume) (string, error)
}

// backings has a row for each word of #VolumeBackingWord.
var backings = map[string]storage{"bind": directory{}, "volume": engine{}, "encrypted": sealed{}}

// volume is a node of the kind, as its driver reads it.
type volume struct {
	id       spec.Ref
	backing  string
	host     string // the host path it names, or the default one of its backing
	external bool
	from     string // the node it starts as the content of, empty where it starts empty
	pull     []spec.Pull
}

// foreign is the name of the node outside charly (D-NEST-4).
func (v volume) foreign() string { return strings.ReplaceAll(string(v.id), ".", "--") }

// mount is the mount that an implicit volume is made for, whose name it has (D-VOL-2).
func (v volume) mount() string { return string(v.id[strings.LastIndex(string(v.id), ".")+1:]) }

func read(id spec.Ref, body spec.Opaque) (volume, error) {
	v := volume{id: id}
	var err error
	if v.backing, err = text(body, "type", "#VolumeBackingWord"); err != nil {
		return v, refused(id, err)
	}
	if v.host, err = text(body, "host", "#HostPath"); err != nil {
		return v, refused(id, err)
	}
	if v.external, err = truth(body, "external", false); err != nil {
		return v, refused(id, err)
	}
	if v.from, err = text(body, "from", "#Ref"); err != nil {
		return v, refused(id, err)
	}
	if v.pull, err = rows(body); err != nil {
		return v, refused(id, err)
	}
	if v.backing == "" {
		v.backing = "bind"
	}
	if v.host == "" {
		v.host = "$CHARLY_DATA_HOME/volume/" + v.foreign()
	}
	v.host = path.Clean(v.host)
	return v, nil
}

func refused(id spec.Ref, err error) error {
	return callerror.Errorf("invalid", "the volume %s: %s", id, err)
}

// realize sends no arm: its commands say nothing that is not in their error.
func realize(ctx context.Context, in spec.RealizeInput, _ sdk.Arm) (spec.RealizeOutput, error) {
	var out spec.RealizeOutput
	v, err := read(in.Identity, in.Body)
	if err != nil {
		return out, err
	}
	if err := v.fillable(in); err != nil {
		return out, refused(v.id, err)
	}
	record := kept{Type: v.backing, Host: v.host}
	if in.Parent != nil {
		record.Within = around(v.id)
	}
	at, err := record.site(ctx)
	if err != nil {
		return out, err
	}
	before, err := recall(ctx, v.id)
	if err != nil {
		return out, err
	}
	if before.Started && before.Type == record.Type && before.Host == record.Host && before.Within == record.Within {
		state, err := backings[v.backing].state(ctx, at, v)
		if err != nil {
			return out, err
		}
		record.Started = state != "absent"
	}
	// The record comes first: what a realize that fails halfway leaves behind can then still be removed.
	if err := keep(ctx, v.id, record); err != nil {
		return out, err
	}
	place, err := backings[v.backing].open(ctx, at, v, !v.external)
	if err != nil {
		return out, err
	}
	dir := place.Directory
	if v.backing == "volume" && !v.external && (v.from != "" || len(v.pull) > 0) {
		if dir, err = (engine{}).files(ctx, at, v); err != nil {
			return out, err
		}
	}
	if v.from != "" && !v.external && !record.Started {
		if err := v.startAt(ctx, in, at, string(dir)); err != nil {
			return out, refused(v.id, err)
		}
		record.Started = true
		if err := keep(ctx, v.id, record); err != nil {
			return out, err
		}
	}
	if err := fill(ctx, v, at, dir); err != nil {
		return out, err
	}
	out.Volume = &place
	return out, nil
}

// around names the deployment whose venue holds the volume: a volume is written in the deployment that mounts
// it, and is made where that one runs, so it is the one around both.
func around(id spec.Ref) spec.Ref {
	parts := strings.Split(string(id), ".")
	return spec.Ref(strings.Join(parts[:max(len(parts)-2, 0)], "."))
}

func status(ctx context.Context, in spec.NodeInput) (spec.StatusOutput, error) {
	v, at, made, err := again(ctx, in.Identity, in.Body)
	if err != nil || !made {
		return spec.StatusOutput{State: "absent"}, err
	}
	state, err := backings[v.backing].state(ctx, at, v)
	return spec.StatusOutput{State: state}, err
}

func transition(ctx context.Context, in spec.TransitionInput) error {
	v, at, made, err := again(ctx, in.Identity, in.Body)
	if err != nil {
		return err
	}
	keeps := backings[v.backing]
	switch {
	case !made && in.To == "running":
		return callerror.Errorf("not_found", "the volume %s is not realized", v.id)
	case !made:
		return nil
	case in.To == "running":
		_, err := keeps.open(ctx, at, v, false)
		return err
	case in.To == "stopped":
		return keeps.close(ctx, at, v)
	}
	if v.external { // it is mounted, never removed (D-VOL-5)
		err = keeps.close(ctx, at, v)
	} else {
		err = keeps.remove(ctx, at, v)
	}
	if err != nil {
		return err
	}
	return keep(ctx, v.id, kept{})
}

// again is the volume where its realize put it, whatever the document says now.
func again(ctx context.Context, id spec.Ref, body spec.Opaque) (volume, site, bool, error) {
	v, err := read(id, body)
	if err != nil {
		return v, nil, false, err
	}
	record, err := recall(ctx, id)
	if err != nil || record.Host == "" {
		return v, nil, false, err
	}
	v.backing, v.host = record.Type, record.Host
	at, err := record.site(ctx)
	return v, at, true, err
}
