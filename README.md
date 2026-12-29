# plugin-volume

The kind `volume`: a named volume with its own lifecycle, which pods and virtual machines mount.

## What it provides

- `kind:volume` — one node for one volume. A deployment, which is a `pod` or a `vm`, mounts it by its name in `mount:`.
  A volume at the top of `charly.yml` stays when the deployments that mount it are removed. A volume that is written
  inside a deployment is removed with that deployment, its files too unless it is `external`.
- `subcommand:volume` — the command `charly volume remove`, described below.
- `driver:volume` — makes the storage of a volume when it is realized, and answers its place: for `bind` the directory
  `host`, for `volume` the engine volume `charly-<name>`, for `encrypted` the directory `files` within the plaintext
  mounted at `$CHARLY_RUNTIME_DIR/volume/<name>`. An `external` volume is never made, filled or removed. `volume` calls
  `podman`; `encrypted` calls `gocryptfs` and `fusermount3`, and keeps its key in charly's `secret` store: without the
  key the volume cannot be opened, and its files stay encrypted.

Only the `description` is required:

| Field | What it says | Without it |
|---|---|---|
| `type` | what holds the data: `bind`, a directory; `volume`, a volume of the container engine; `encrypted`, an encrypted directory | `bind` |
| `host` | the directory on the host | for a `bind`, `$CHARLY_DATA_HOME/volume/<name>` |
| `from` | what the volume starts as: a box, for what it has at the mount point of the volume's name, or a source or another volume, for all of it | the volume starts empty |
| `pull` | a list of what to add: a download (`url`), a `source`, or a `command` that a tool of the box runs (of the three, only `url` works yet, see below); a file that is there stays as it is | nothing is added |
| `external` | `true` for a volume that charly mounts, but never creates, fills or removes | `false` |
| `lease` | `exclusive`: only one deployment may write the volume, whatever the mount points of the boxes say; `shared` changes nothing | the boxes decide |
| `config` | options for that `type` | none |

**A volume starts once.** What `from` names is copied in when the volume is made, and a file that is there already stays.
A later deploy copies nothing: a file you deleted stays deleted, and a new version of the box does not reach the volume.
A pod needs no `from` for a mount point that its box declares: unless the mount says a `path` or the `name` of a volume,
its volume starts as what the box has there.

For a pod that runs inside another deployment, `from` and `pull` work the same way: the files are fetched on your
machine and then sent into that deployment, which needs a POSIX shell and `mktemp` for it.

A `from` that names another volume copies that one as it is at that moment, once. The other volume has to exist
already, or the deploy is an error: deploy something that mounts it first. The volume copied from cannot be one of a pod
that runs inside another deployment; the copy may be.

Not possible yet, and an error: a `source` or `command` row of `pull`.

**One volume has one writer.** A mount writes, unless it or the mount point of the box says `writable: false`. A second
deployment that writes the same volume is an error. Three ways to put it right:

- Add `writable: false` to the mount of the deployment that only reads.
- Give each deployment a volume of its own.
- Declare the mount point with `lease: shared` in every box that mounts the volume, when its program is safe with several
  writers: `mount: {data: {path: /data, lease: shared}}`. A mount point without `lease` is `exclusive`.

Two more errors: two volumes with the same `host`, and `lease: shared` on a volume whose mount point is `exclusive`.

**Removing a volume's storage.** `charly volume remove <name>` removes what holds the files of a volume: its
directory, its engine volume, or its encrypted files (their key stays in the `secret` store). It refuses while a
deployment in this machine's own `charly.yml` mounts that name, for an `external` volume, and for a volume written
inside a deployment, whose files `charly deploy del` removes with that deployment. The volume's entry stays in its
file. The next deployment that mounts it makes a new volume, and fills it from `from` and `pull` again.

## Use it

This `charly.yml` is complete. Every kind it uses is built into charly, so there is nothing to install:

```yaml
repo: example/demo                  # the GitHub owner and name of your repository

shop-data:                          # the volume
  volume:
    description: The orders of the shop.
    host: ~/shop

shop:                               # writes the volume
  pod:
    description: The shop.
    from: shop-box
    mount: {data: {name: shop-data}}

report:                             # only reads it
  pod:
    description: A second pod, which reads the orders.
    from: shop-box
    mount: {data: {name: shop-data, writable: false}}

shop-box:                           # the box both pods run
  description: A box with one mount point.
  from: fedora-image
  mount:
    data: {path: /data}

# What the box starts from, and the operating system it holds.
fedora-image: {source: {description: The Fedora base image., oci: 'quay.io/fedora/fedora:44', os: fedora}}
fedora:
  os:
    description: Fedora Linux.
    family: fedora
    package_manager: dnf
    init: {container: supervisord, system: systemd}
supervisord: {init: {description: Runs services in a container., format: supervisord}}
systemd: {init: {description: Runs services on a booted system., format: systemd}}
```

Run `charly box validate` in the directory of that `charly.yml`. It ends with exit code 0, or names the file, the line
and the mistake. Without the `writable: false` above, the mistake is that two pods write the volume `shop-data`.

Full reference: https://opencharly.ai/reference/plugin/github-com-opencharly-plugin-volume/plugin-volume/

## OpenCharly

**The hive coding tool for you and your agents.**

- Documentation: https://opencharly.ai
- Development happens in the [opencharly/opencharly](https://github.com/opencharly/opencharly) umbrella: its README is the development setup, its `AGENTS.md` is the rulebook.
- Issues: file them in this repository, through the org issue form.
