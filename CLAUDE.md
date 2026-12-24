# This file

Only commands, conventions and traps that the code does not show. What a component does, and why, goes in the README or
in an ADR, never here. A new line here must name something an agent would get wrong without it.

# Commands

- Every push to `develop` that changes more than Markdown needs `make pre-push` green, after `git pull --rebase`. If `develop` moved during the run, rebase, and repeat it only when the new commits touch code that your change uses or changes. It runs what the CI runs plus the Docker suites. The CI does not run those, so a push without it can break `develop` with no red check. Never add a `push` or `pull_request` trigger to `integration.yml`: Actions minutes are limited.
- `make vuln` (govulncheck) and `make secrets` (gitleaks on the commits out of `develop`) are part of `pre-push`. In a container that blocks vuln.go.dev, build the database from the module `golang.org/x/vulndb` (`cmd/indexdb` over `data/osv`) and set `VULN_DB=file://<dir>`. A false positive of gitleaks gets `gitleaks:allow` on its line.
- All libraries: `make lint`, `make test`, `make test-integration` at the root. Each target runs in every `kumi-*` folder whose `Makefile` defines it.
- One library: `make -C kumi-store test`, or `cd kumi-store/go && go test -race -count=1 ./postgres -run TestName`.
- Integration tests use the `integration` build tag: `cd kumi-tenancy/go && go test -tags integration ./registry -run TestName`. They need Docker.
- Error catalog: `make -C kumi-core generate` after adding an entry to `kumi-core/errors.yaml`.
- Real-cloud storage conformance: `make -C kumi-storage test-cloud`, with the `STORAGE_TEST_*` variables of the target cloud set.

# Conventions

- Each `kumi-*` folder is its own Go module (`github.com/kumi-blocks/libs/<lib>/go`). A library that depends on a sibling declares a `replace` to the sibling folder. Add the `replace` when you add the `require`.
- A `require` of a sibling names a version that exists, a snapshot or a pseudo-version, so a service can `go get` a commit of `develop`. When a module starts to use new API of a sibling, move its `require` to the pseudo-version of the commit that added it. Then run `go mod tidy` in every module: the `replace` makes the higher `require` reach the modules that depend on it, and they do not build until theirs is as high.
- A cloud SDK lives in its own module (`kumi-keys/go/awskms`, `kumi-storage/go/s3`, `azblob`, `gcs`). The base modules of `kumi-keys` and `kumi-storage` use only the standard library.
- A module with sub-modules lists them in `MODULES` in its `Makefile`. A new sub-module goes there, or CI does not test it.
- Run tests with `-race -count=1`, as the Makefiles do.
- `kumi-core/go/errs/base.go` and `kumi-core/conformance/base_codes.yaml` are generated from `errors.yaml`. Do not edit them by hand. A released `KUMI-NNNN` never changes.
- Language-independent cases live as data in the `conformance/` folders of `kumi-auth`, `kumi-core`, `kumi-events`, `kumi-keys` and `kumi-tenancy`. A behavior change there updates the cases too.
- `kumi-testkit` only takes helpers that at least two suites repeat.
- READMEs are in Portuguese. Code, comments and commit messages are in English.

# Gotchas

- There is no `go.work`, and CI sets `GOWORK=off`. A stray `go.work` above the repo hides a missing `replace`.
- `make test-integration` sets `DOCKER_HOST` from `docker context inspect` (and `TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE` in kumi-auth, kumi-events, kumi-ratelimit and kumi-tenancy). kumi-keys starts its containers with `docker run`. Run it through `make` so Testcontainers finds the daemon.
- `make -C kumi-core lint` includes `mk/api.mk` from `kumi-apitools`. It uses `../tools/kumi-apitools` when that sibling checkout exists. Otherwise it clones the tag in `APITOOLS_VERSION`, which needs network.
- `kumi-keys` integration starts Vault and local-kms with `docker run` and stops them on exit, not through Testcontainers.
- Services require these modules by published version: the `cd` workflow, run by hand on `develop`, tags `<dir>/vX.Y.Z-snapshot.N` on a stamp commit (tools `scripts/release/gomods.sh`), finals come only from `main`. Bump a service with tools `scripts/release/libs-bump.sh <version>`. Try an unreleased change from a `go.work` outside the repos, never a `replace`.

# Boundaries

- Libraries never import a service module (`kagi`, `mado`, `kanri`, `kura`, `nagare`, `kiroku`). A rule of one product stays in that product.
- The tenant comes only from the verified `tid` claim, never from a header, path or body.
- `kumi-store` relies on RLS: the application role must be `NOSUPERUSER` without `BYPASSRLS`.
- Issuing licenses and other binaries live in the `tools` repo, not here.
