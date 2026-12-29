package volume

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// fail ends a script with a status that is an error, and with the words of the command that failed.
const fail = `fail() { exit 64; }
`

// directory is the backing `bind`: a directory, the volume's own or one it is given.
type directory struct{}

func (directory) open(ctx context.Context, at site, v volume, create bool) (spec.VolumePlace, error) {
	var place spec.VolumePlace
	dir, err := at.dir(ctx, v.host)
	if err != nil {
		return place, err
	}
	script := `[ -d "$1" ] || exit 1`
	if create {
		script = fail + `[ -d "$1" ] || mkdir -p -m 700 -- "$1" || fail`
	}
	if _, exit, err := at.run(ctx, nil, script, dir); err != nil {
		return place, err
	} else if exit != 0 {
		return place, callerror.Errorf("not_found", "the volume %s is not at %s", v.id, dir)
	}
	place.Directory = spec.Directory(dir)
	return place, nil
}

func (directory) close(context.Context, site, volume) error { return nil }

func (directory) remove(ctx context.Context, at site, v volume) error {
	dir, err := at.dir(ctx, v.host)
	if err != nil {
		return err
	}
	// A path that is no directory never held the volume: a realize that failed there, as at a file, leaves it as it is.
	_, _, err = at.run(ctx, nil, fail+`[ -d "$1" ] || exit 0
rm -rf -- "$1" || fail`, dir)
	return err
}

func (directory) state(ctx context.Context, at site, v volume) (string, error) {
	dir, err := at.dir(ctx, v.host)
	if err != nil {
		return "", err
	}
	return word(at.run(ctx, nil, `[ -d "$1" ] && echo running || echo absent`, dir))
}

// engine is the backing `volume`: a volume that the container engine keeps.
type engine struct{}

func (v volume) engineName() string { return "charly-" + v.foreign() }

func (engine) open(ctx context.Context, at site, v volume, create bool) (spec.VolumePlace, error) {
	script := `podman volume exists "$1"`
	if create {
		script = fail + `podman volume create --ignore "$1" || fail`
	}
	_, exit, err := at.run(ctx, nil, script, v.engineName())
	if err == nil && exit != 0 {
		err = callerror.Errorf("not_found", "the volume %s is not in the engine as %s", v.id, v.engineName())
	}
	return spec.VolumePlace{EngineVolume: spec.Text(v.engineName())}, err
}

// files is the directory the engine keeps the volume in, where `from` and `pull` fill it.
func (engine) files(ctx context.Context, at site, v volume) (spec.Directory, error) {
	dir, err := word(at.run(ctx, nil, fail+`podman volume inspect --format '{{.Mountpoint}}' "$1" || fail`, v.engineName()))
	return spec.Directory(dir), err
}

func (engine) close(context.Context, site, volume) error { return nil }

// remove leaves the volume alone while a container has it: the engine then refuses with its own words.
func (engine) remove(ctx context.Context, at site, v volume) error {
	_, _, err := at.run(ctx, nil, fail+`podman volume exists "$1"; case $? in 0) podman volume rm "$1" || fail;; 1) ;; *) fail;; esac`, v.engineName())
	return err
}

func (engine) state(ctx context.Context, at site, v volume) (string, error) {
	return word(at.run(ctx, nil, fail+`podman volume exists "$1"; case $? in 0) echo running;; 1) echo absent;; *) fail;; esac`, v.engineName()))
}

func word(out string, _ int, err error) (string, error) { return strings.TrimSpace(out), err }

// sealed is the backing `encrypted`: gocryptfs keeps the files encrypted at the host path, and mounts them in
// plain below the runtime directory (D-VOL-3).
type sealed struct{}

// shell has the volume's own words: $1 is the encrypted directory and $2 the mount. A mount is read from the
// kernel's list, which writes a space in a path as \040; `live` asks the file system itself, because the kernel
// still lists a mount whose process died.
const shell = fail + `
has() { [ -f "$1/gocryptfs.conf" ]; }
listed() { m=$2 awk 'BEGIN { m = ENVIRON["m"]; gsub(/\\/, "\\134", m); gsub(/ /, "\\040", m); gsub(/\t/, "\\011", m) } $5 == m { f = 1 } END { exit !f }' /proc/self/mountinfo; }
live() { listed "$@" && stat -f -- "$2" >/dev/null 2>&1; }
shut() { ! listed "$@" || fusermount3 -u -- "$2" || fail; }
`

func (sealed) dirs(ctx context.Context, at site, v volume) (cipher, mount string, err error) {
	if cipher, err = at.dir(ctx, v.host); err == nil {
		mount, err = at.dir(ctx, "$CHARLY_RUNTIME_DIR/volume/"+v.foreign())
	}
	return cipher, mount, err
}

// secret is the name of the key in the credential store. The digest keeps `web.db` and `web-db` apart, because
// a name there has no dot.
func (v volume) secret() spec.Name {
	sum := sha256.Sum256([]byte(v.id))
	return spec.Name("volume-" + strings.ReplaceAll(string(v.id), ".", "-") + "-" + hex.EncodeToString(sum[:4]))
}

// open answers a directory within the mount, so a deployment that starts while nothing is mounted finds no
// place and writes nothing in plain.
func (s sealed) open(ctx context.Context, at site, v volume, create bool) (spec.VolumePlace, error) {
	var place spec.VolumePlace
	cipher, mount, err := s.dirs(ctx, at, v)
	if err != nil {
		return place, err
	}
	place.Directory = spec.Directory(mount + "/files")
	out, _, err := at.run(ctx, nil, shell+`if live "$@" && [ -d "$2/files" ]; then echo live; elif has "$@"; then echo made; fi`, cipher, mount)
	if err != nil {
		return place, err
	}
	found := strings.TrimSpace(out)
	if found == "live" {
		return place, nil
	}
	if found == "" && !create {
		return place, callerror.Errorf("not_found", "the volume %s has no encrypted files at %s", v.id, cipher)
	}
	key, err := v.key(ctx, found == "")
	if err != nil {
		return place, err
	}
	// The key is stored before anything is encrypted with it.
	_, _, err = at.run(ctx, key, shell+`key=$(cat)
shut "$@"
mkdir -p -m 700 -- "$1" "$2" || fail
has "$@" || printf %s "$key" | gocryptfs -q -init -- "$1" || fail
printf %s "$key" | gocryptfs -q -- "$1" "$2" || fail
mkdir -p -m 700 -- "$2/files" || fail`, cipher, mount)
	return place, err
}

// key is the stored key of an encrypted volume. With create, one that is not there is made and stored.
func (v volume) key(ctx context.Context, create bool) ([]byte, error) {
	e, err := sdk.ExecutorForInvoke(ctx, "")
	if err != nil {
		return nil, err
	}
	stored, err := v.storedKey(ctx, e)
	if err == nil {
		return stored, nil
	}
	if !answered(err, "not_found") {
		return nil, err
	}
	if !create {
		return nil, callerror.Errorf("not_found", "the volume %s is encrypted, and the secret %s that opens it is gone", v.id, v.secret())
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never fails
	key := []byte(hex.EncodeToString(raw))
	_, err = e.Put(ctx, spec.PutInputWire{Secret: new(spec.Base64(base64.StdEncoding.EncodeToString(key))), Key: v.secret()})
	if answered(err, "conflict") { // another call stored one since (D-SEC-4)
		return v.storedKey(ctx, e)
	}
	return key, err
}

func (v volume) storedKey(ctx context.Context, e *sdk.Executor) ([]byte, error) {
	got, err := e.Get(ctx, spec.StoreKeyWire{Secret: v.secret()})
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(string(*got.Secret))
}

func (s sealed) close(ctx context.Context, at site, v volume) error {
	cipher, mount, err := s.dirs(ctx, at, v)
	if err == nil {
		_, _, err = at.run(ctx, nil, shell+`shut "$@"`, cipher, mount)
	}
	return err
}

func (s sealed) remove(ctx context.Context, at site, v volume) error {
	cipher, mount, err := s.dirs(ctx, at, v)
	if err == nil {
		_, _, err = at.run(ctx, nil, shell+`shut "$@"
[ ! -d "$2" ] || rmdir -- "$2" || fail
rm -rf -- "$1" || fail`, cipher, mount)
	}
	return err
}

func (s sealed) state(ctx context.Context, at site, v volume) (string, error) {
	cipher, mount, err := s.dirs(ctx, at, v)
	if err != nil {
		return "", err
	}
	return word(at.run(ctx, nil, shell+`if ! has "$@"; then echo absent; elif live "$@"; then echo running; else echo stopped; fi`, cipher, mount))
}
