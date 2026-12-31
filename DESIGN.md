# DESIGN.md — plugin-volume: the kind `volume`

The umbrella `DESIGN.md` holds the laws and the rules general to every word. This file holds the design of
the kind `volume`, which this repository serves. Its rules have ids of their own, `D-VOLUME-<n>`.

**D-VOLUME-1 The kind `volume` is one named volume with its own lifecycle, which pods and virtual machines
mount by its name in `mount:`.** A volume at the top of `charly.yml` stays when the deployments that mount
it are removed; a volume written inside a deployment is removed with that deployment, its files too unless
it is `external`. Only `description` is required.

**D-VOLUME-2 `type` says what holds the data: `bind`, a directory (`host`, or `$CHARLY_DATA_HOME/volume/<name>`
without it); `volume`, a volume of the container engine named `charly-<name>`; `encrypted`, an encrypted
directory whose plaintext is at `$CHARLY_RUNTIME_DIR/volume/<name>`, its key in charly's `secret` store.**
`config` carries the backing's own options. An `external` volume is mounted, never created, filled or
removed, and no name or path of a volume says how it is used. The driver makes the storage when the volume
is realized and answers its place: for `bind` the directory `host`, for `volume` the engine volume, for
`encrypted` the directory `files` within the plaintext. `volume` calls `podman`; `encrypted` calls
`gocryptfs` and `fusermount3`.

**D-VOLUME-3 A volume starts once: `from` fills it when it is made, a fill holds the volume's lock so two
fills never run at once, and a file that is there already stays; without `from` it starts empty.** A pod
needs no `from` for a mount point its box declares: unless the mount says a `path` or the `name` of a
volume, its volume starts as what the box has there. `from` names a box (what it has at the mount point of
the volume's name), a source or another volume (all of it, copied as it is at that moment, and that volume
must exist already); a pod inside another deployment has the files fetched on your machine and sent into
it, which needs a POSIX shell and `mktemp`, and the volume it copies from cannot be one of a pod inside
another deployment. A `source` or `command` row of `pull` is not possible yet and an error. `pull` adds what
is missing: a `url` download, a `source`, or a `command` that a tool of the box runs.

**D-VOLUME-4 One volume has one writer.** A mount writes unless it or the mount point of the box says
`writable: false`, and a `writable: false` mount takes a reader's lease that conflicts with no one; a second
deployment that writes the same volume is an error. A mount point without `lease` is `exclusive`; mount
points declared `lease: shared` in every box that mounts the volume permit several writers when the program
is safe with them. `lease: exclusive` on the volume makes only one deployment write it, whatever the mount
points of the boxes say; `lease: shared` changes nothing; `lease: shared` on a volume whose mount point is
`exclusive` is an error. A volume for one writer is planned as a lease with the volume as its key and the
holder under `want`, and a conflict names both deployments. Two volumes with the same `host` are an error.

**D-VOLUME-5 `charly volume remove <name>` removes what holds the files of a volume:** its directory, its
engine volume, or its encrypted files (their key stays in the `secret` store). It refuses while a deployment
in this machine's own `charly.yml` mounts that name, for an `external` volume, and for a volume written
inside a deployment. The volume's entry stays in its file, and the next deployment that mounts it makes a
new volume and fills it from `from` and `pull` again.

## Shapes

`schema/volume.cue` holds `#VolumeKind` and `#VolumeFields`; `schema/command.cue` holds the command rows of
`charly volume`.
