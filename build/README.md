# go-nfc-build

Builds the **nbdkit-nfc plugin image** from the current repository and
publishes it to Quay. The image contains a single file,
`/nbdkit-nfc-plugin.so` (entrypoint copies it to `/opt/`), for consumers
that mount it into a `nbdkit-server` container.

The build is Konflux-ready: with `rpms.lock.yaml` committed, the image
builds hermetically (no network) via the standard Konflux `docker-build`
pipeline with dependency prefetching enabled. Every dependency resolves
from public content — no subscription, no activation key.

## How the image is built

`Containerfile` compiles the cgo plugin **from this repository** in a
`ubi10/go-toolset` builder stage:

1. `dnf install gcc glibc-devel pkgconf-pkg-config` — the cgo toolchain
   (all three already ship in the go-toolset base image, so this is an
   assertion that the builder needs nothing else; see *RPM prefetch*).
2. `COPY . go-nfc` — the repository (build context = repository root) is
   the only source. `plugins/nbdkit-nfc/vendor/` holds all Go dependencies
   of the plugin module, including the nbdkit golang bindings, and
   `plugins/nbdkit-nfc/include/` holds the nbdkit C plugin headers.
   `./build.sh` then compiles the plugin in vendor mode (Go switches to
   `-mod=vendor` automatically when `vendor/` is present and consistent);
   `pkgconfig/nbdkit.pc` points the cgo build at the vendored headers.
3. The final UBI stage carries `/nbdkit-nfc-plugin.so`.

`.git` is copied into the image on purpose: `plugins/nbdkit-nfc/build.sh`
stamps the plugin version with `git describe`.

The vendored bindings and headers come from a pinned nbdkit source RPM —
see [Why vendored nbdkit sources](#why-vendored-nbdkit-sources). No Fedora
package is ever installed. The runtime nbdkit (`nbdkit-server` in the test
image, and in consumers' environments) stays on RHEL/UBI builds; the
plugin ABI used by the Go bindings (struct version 3) is stable across
those versions.

## Why vendored nbdkit sources

The plugin uses golang bindings APIs that only exist from upstream nbdkit
1.49 on: `nbdkit.ReadPassword`, `nbdkit.ParseBool` and the extents
callback plumbing (`nbdkit.Extent`). Those APIs are not in:

- RHEL 10 / UBI 10 (nbdkit 1.47.6),
- released Fedora branches (nbdkit 1.48.1),

and the Go module proxy only serves release tags, so 1.49.x can only be
taken from a Fedora rawhide build. The bindings (the `libguestfs.org/nbdkit`
module inside the nbdkit sources) and the three public plugin headers are
therefore vendored into the repository from the source RPM of the exact
nbdkit build the plugin was developed against:

- `plugins/nbdkit-nfc/vendor/libguestfs.org/nbdkit/` — the bindings,
- `plugins/nbdkit-nfc/include/` — `nbdkit-plugin.h`, `nbdkit-common.h`,
  `nbdkit-version.h`.

The pin lives in `build/scripts/vendor-nbdkit.sh` (kojipkgs URL + sha256;
koji keeps every package build forever). When moving to a newer nbdkit:
pick a build from
<https://kojipkgs.fedoraproject.org/packages/nbdkit/> (version ≥ 1.49),
update the URL and checksum in that script, run `make -C build vendor`,
and commit the `vendor/`, `include/` and script changes together.
Nothing else changes — image and local builds never touch the SRPM.

## Config

Edit `build-config.yaml`:

| Field | Meaning |
| --- | --- |
| `name` / `summary` / `description` | Plugin image labels |
| `quay.repository` | Delivery image, for example `quay.io/org/go-nfc` |
| `quay.secret` | Name of the env var / GitLab CI variable that holds Quay credentials |

The image version and the `go-nfc.git.*` labels come from `git describe` of
this repository. The published tag is `{prefix}-b`:

- tag `v1.2.3` or `1.2.3` → `1.2.3-1`
- SHA (`--always`) → first 12 hex characters
- branch-derived names → sanitized with `-` for `/` `:` `_`

`make push` reads existing tags with that prefix from the target repository
and increments `b` (starting at `1`).

## Secrets

Do not put secrets in the config file. Use GitLab CI/CD variables, the
environment, or an untracked `.secrets.env` in `build/`:

```
QUAY_AUTH=/path/to/auth.json
```

| Variable | Used for |
| --- | --- |
| `QUAY_AUTH` (or the name in `quay.secret`) | Quay pull/push. GitLab File variable with `auth.json`, raw docker-config JSON, or `username:password` |

No subscription or registry credentials are needed for building: the
binary RPMs come from the public UBI CDN (and, for the test image, the
public CentOS Stream mirror).

## Konflux

The component is this repository:

- `path-context`: `.` (repository root)
- `dockerfile`: `build/Containerfile`
- `hermetic`: `true`
- `build-platforms`: `["linux/x86_64"]` — the rpm lockfiles cover exactly
  this one architecture (see *RPM prefetch*)
- `prefetch-input` (custom parameter on the build task):

  ```json
  [
    {"type": "rpm", "path": "build"},
    {"type": "rpm", "path": "build/nbdkit-server"}
  ]
  ```

  The first rpm item covers the builder toolchain (gcc, glibc-devel,
  pkgconf-pkg-config); the second covers `nbdkit-server` for the test
  image. Hermeto merges the outputs of all rpm lockfiles into one set of
  repositories. There is **no gomod item**: the plugin module builds
  entirely from the committed `plugins/nbdkit-nfc/vendor/` tree, so the
  image build needs neither network nor module-cache contents.

The standard task chain works: `clone-repository` →
`prefetch-dependencies` (Hermeto) → `build-container`. No custom
`run-script` task is needed.

### RPM prefetch

There are two rpm lockfiles, one per concern:

**`build/rpms.in.yaml` → `build/rpms.lock.yaml` (generated)**

The builder toolchain. `packagesFromContainerfile` extracts the
builder-stage installs (`gcc`, `glibc-devel`, `pkgconf-pkg-config`). All
three already ship in the go-toolset base image, so the generated
lockfile is expected to list **zero packages** — the hermetic `dnf
install` finds everything present in the base image ("Nothing to do").
Don't "fix" the empty lockfile: it is the checked assertion that the
builder needs nothing beyond its base image. If a future go-toolset
bump drops a tool, regenerating this lockfile will surface it.
`context.image` must stay in sync with the builder-stage `FROM` in
`Containerfile` (dependency resolution runs against that image's
rpmdb).

**`build/nbdkit-server/rpms.in.yaml` → `build/nbdkit-server/rpms.lock.yaml` (generated)**

`nbdkit-server` for the test image. It is a separate lockfile on
purpose: the package is **not** in the public UBI content, and it must
resolve against the plain `ubi:10.2` rpmdb it is installed into (the
test image base), not against the go-toolset builder. Binary packages
come from the public CentOS Stream 10 mirrors — the public el10 content
stream that carries nbdkit (1.47.6-2.el10, same build as RHEL 10).

The image is **x86_64 only** and every rpm lockfile covers exactly that
architecture — that must match the Konflux component's build platform(s),
because Hermeto fails the prefetch if the pipeline builds an
architecture the lockfiles don't cover (and `noSources: true` +
regeneration works on any machine with internet access — no
subscription, no committed `redhat.repo`, no activation key):

```bash
# any machine with internet, or via the tool's own container
# (https://github.com/konflux-ci/rpm-lockfile-prototype#running-in-a-container):
curl https://raw.githubusercontent.com/konflux-ci/rpm-lockfile-prototype/refs/heads/main/Containerfile \
  | podman build -t rpm-lockfile-prototype -
cd build && podman run --rm -v "$PWD":/work:Z rpm-lockfile-prototype \
  --arch x86_64 --outfile rpms.lock.yaml rpms.in.yaml
cd nbdkit-server && podman run --rm -v "$PWD":/work:Z rpm-lockfile-prototype \
  --arch x86_64 --outfile rpms.lock.yaml rpms.in.yaml
git add rpms.in.yaml rpms.lock.yaml nbdkit-server
```

(If aarch64 is ever wanted: add it to the `arches:` lists, add
`--arch aarch64` here, and declare the platform in the Konflux
component.)

During the hermetic build Hermeto installs createrepo metadata for every
prefetched repository and the Konflux build harness mounts them over
`/etc/yum.repos.d`, so the `dnf install` in the Containerfile runs
without network. Locally (no prefetch mount), the toolchain RPMs come
from the public UBI repos, and Containerfile-test pulls nbdkit-server
from the public CentOS Stream mirror (the unreachable-repo case is
skipped with `skip_if_unavailable`, so hermetic builds use the
prefetched one).

### Go dependencies

There is no gomod prefetch: the plugin module builds entirely from the
committed `plugins/nbdkit-nfc/vendor/` tree — Go switches to `-mod=vendor`
automatically when `vendor/` is present and consistent — so the image
build needs neither network access nor module-cache contents. This also
removes any coupling between the root module's requirements and the image
build.

`plugins/nbdkit-nfc/go.mod` keeps its two `replace` directives —
`github.com/kubev2v/go-nfc => ../..` (this repository's library packages)
and `libguestfs.org/nbdkit => ../../../nbdkit/...` (the pinned nbdkit
sources). They are ignored while `vendor/` exists and is consistent; they
only matter for `go mod vendor` runs (`make -C build vendor`) and for
`-mod=mod` development builds against the live tree.

Because `vendor/` snapshots **this repository's packages** too (the plugin
imports `github.com/kubev2v/go-nfc`), edits to `pkg/` or `internal/` are
not picked up by plugin builds until `go mod vendor` runs again — re-run
`make -C build vendor` whenever the library changes (it runs `go mod
tidy` first, so moved requirements converge as well; for plain edits both
steps are churn-free). For live-tree development, see the re-vendoring
section of `plugins/nbdkit-nfc/README.md`.

Hermeto's environment variables are still applied to the build steps
automatically by the build task; the Containerfile also sources
`/prefetch/prefetch.env` defensively when present. All `RUN` instructions
are shell form (required for that mechanism).

### Notes

- The vendored bindings (`vendor/libguestfs.org/nbdkit/`) and the vendored
  headers (`include/`) must stay in sync — `make -C build vendor` refreshes
  both from the same pinned source RPM.
- The `nfc` plugin registered via the bindings will report the pinned
  nbdkit version (1.49.3) under `extents`-capable metadata; the actual
  `nbdkit-server` running it can be older (RHEL/UBI builds) — the plugin
  ABI in use is stable.
- The test image is not built by the Konflux component (one Containerfile
  per component). Run the `make test` flow from CI, or exercise the
  published plugin image via a Konflux integration-test pipeline.

## Local prerequisites

- **make**, **git**, **bash**
- **podman**, **docker**, or **buildah**
- **skopeo**, for `make push`
- Plain internet access (public UBI CDN for the toolchain RPMs and the
  CentOS Stream mirror for the test image — the plugin itself builds
  from the repository)
- The Quay credential named by `quay.secret` for `make push` (and for
  pulling a private plugin image during `make test`)

Pulling the UBI base images needs no credentials (`registry.access.redhat.com`).

## Local use

```bash
export QUAY_AUTH="$HOME/.config/containers/auth.json"

make build                          # build the plugin image from this repository
make test                           # dump-plugin (uses the image from make build)
make test PLUGIN_IMAGE=repo:tag     # dump-plugin using a specific plugin image
make push                           # tag x.y.z-b and push (uses the image from make build)
make release                        # build, test, then push
```

Built images are tagged `{quay.repository}:{version}-build`; the last one
is remembered in `build/.build/plugin-image` for `make test` / `make push`.

The plugin build itself has no download step: `vendor/` and `include/`
carry everything, so besides pulling the base images and installing the
toolchain RPMs the image builds offline.

## Test image

`make test` builds `Containerfile-test`, which copies
`/nbdkit-nfc-plugin.so` from the plugin image into UBI with `nbdkit-server`
installed from the public CentOS Stream 10 mirror (el10 content; the
package is not in the public UBI subset), then runs
`nbdkit nfc --dump-plugin`.

## GitLab CI

`build/.gitlab-ci.yml` is meant to be included from a root
`.gitlab-ci.yml` (`include: local: build/.gitlab-ci.yml`).

- Merge requests run `make build` and `make test`.
- Pushes to the default branch run the same plus `make push`.
- Pipelines run only when the build recipe or the plugin sources change.
- Runners need plain internet access (public UBI CDN and the CentOS
  Stream mirror for the test image); no subscriptions or injected
  secrets.
