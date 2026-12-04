# justfile — Go star recipes.
#
# The gate is the push: commit, `git push`, and the door runs the branch's lanes on the
# cluster, and repo_ci_logs reads them. Nothing builds or tests on this machine.
# `just` with no argument lists everything.
#
# Poured verbatim by copier (no .jinja suffix): just's {{ }} interpolation and
# Jinja's {{ }} are the same delimiters, so a .jinja suffix here would have Jinja
# eat every recipe parameter at pour time.
#
# THE TEMPLATE OWNS THIS FILE, and every star carries the same bytes. `copier
# update` rewrites it, so an edit here is lost at the next update. There is no
# per-star recipe: a recipe that only one star needs is either generic enough to
# live here for every star, or it belongs in CI or in the star's own scripts.

set shell := ["bash", "-euo", "pipefail", "-c"]

# The star name, read from the copier answers — matches the binary the
# Dockerfile installs at /<star> and the image published as rob/<star>. Not the
# directory name: a worktree's directory is named for its branch and session.
star := `sed -n 's/^service_name: *//p' .copier-answers.yml`

# List available recipes
default:
    @just --list

# Build artefacts and caches live on the engine now; this removes what predates that.
clean:
    rm -f /tmp/{{star}}
    rm -rf release

# Preview the next semver and regenerate the changelog.
#
# feat -> MINOR, fix -> PATCH, `!` or BREAKING CHANGE -> MAJOR (MINOR below 1.0).
# Prints what it would do unless you pass 1.
#
# THIS DOES NOT TAG, and that is the fix. A Go star carries NO version literal —
# nothing here to bump — so the ourea door takes the computed bump directly and
# mints refs/tags/vX.Y.Z itself when your work merges. This recipe used to run
# `git tag -a`, which both duplicates the door and creates a version tag by
# hand, forbidden fleet-wide for that reason.
#
# So there is nothing to "release" here beyond the changelog: land the work,
# and the tag follows from the commit types the door reads off the merge.
#
# INVOKE AS `just release 1`, NOT `just release EXECUTE=1`. The second form
# looks like it sets the parameter and does not: just reads `NAME=value` as a
# variable assignment, so the RECIPE PARAMETER keeps its "0" default and the
# run silently dry-runs. That was the old recipe's own advice and it is why
# this was never run — the documented invocation could not work.
[doc('Preview the next semver the door will mint, and regenerate the changelog')]
release EXECUTE="0":
    #!/usr/bin/env bash
    set -euo pipefail
    next="$(uvx git-cliff@2.13.1 --config cliff.toml --bumped-version)"
    echo "next version: ${next}  (no literal — the door mints this on merge)"
    if [[ "{{EXECUTE}}" != "1" ]]; then
        echo "dry run — re-run as \`just release 1\` to regenerate the changelog"
        exit 0
    fi
    uvx git-cliff@2.13.1 --config cliff.toml --bump -o CHANGELOG.md
    echo "regenerated CHANGELOG.md — the door mints ${next} when your work merges"

# Run `<star> admin <args>` as a one-shot Job, never inside the serving pod.
#
# `kubectl exec deploy/<star> -- /<star> admin ...` runs the act inside the
# serving container, under the memory limit it shares with the process answering
# the gateway (athena restarted that way on 2026-10-28). The Job is the
# Deployment's own pod template, read live, so it carries the same
# ServiceAccount, env, sidecars, trust bundle and image, with the serving-only
# parts cut: the probes, the ports and the `app` label the Service selects on.
# It gets its own memory limit, ADMIN_MEM (default 512Mi), and is reaped an hour
# after it finishes. ADMIN_NS picks the namespace (default prime), ADMIN_IMAGE
# an image other than the deployed one.
#
#   just admin status
#   ADMIN_MEM=1Gi just admin inspect <verb>
#
# Output is the subcommand's own; the exit code is its exit code.
[doc('Run `<star> admin <args>` as a Job off the serving pod (ADMIN_MEM sets its memory limit)')]
[positional-arguments]
admin *ARGS:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ $# -gt 0 ]] || { echo "usage: just admin <subcommand> [options]  (just admin --help lists them)" >&2; exit 2; }
    star="{{star}}"
    ns="${ADMIN_NS:-prime}"
    mem="${ADMIN_MEM:-512Mi}"
    args="$(printf '%s\n' "$@" | jq -R . | jq -s .)"
    job="$(kubectl -n "$ns" get "deploy/$star" -o json | jq --arg star "$star" --arg mem "$mem" --arg img "${ADMIN_IMAGE:-}" --argjson args "$args" '
      .spec.template as $t
      | { apiVersion: "batch/v1", kind: "Job",
          metadata: { generateName: ($star + "-admin-"), namespace: .metadata.namespace,
                      labels: { owner: "rob", app: ($star + "-admin") } },
          spec: { backoffLimit: 0, activeDeadlineSeconds: 1800, ttlSecondsAfterFinished: 3600,
                  template: {
                    metadata: { labels: ($t.metadata.labels + { app: ($star + "-admin") }) },
                    spec: ($t.spec | .restartPolicy = "Never"
                      | .containers[0] |= (del(.livenessProbe, .readinessProbe, .startupProbe, .ports)
                          | (if $img != "" then .image = $img else . end)
                          | .command = ["/" + $star]
                          | .args = (["admin"] + $args)
                          | .resources = { requests: { cpu: "50m", memory: $mem }, limits: { memory: $mem } })) } } }
    ' | kubectl create -f - -o name)"
    job="${job#*/}"
    container="$(kubectl -n "$ns" get "job/$job" -o jsonpath='{.spec.template.spec.containers[0].name}')"
    echo "job/$job (memory limit $mem)" >&2
    until [[ -n "$(kubectl -n "$ns" get job "$job" -o jsonpath='{.status.succeeded}{.status.failed}')" ]]; do sleep 3; done
    kubectl -n "$ns" logs "job/$job" -c "$container"
    code="$(kubectl -n "$ns" get pods -l "job-name=$job" -o jsonpath="{.items[0].status.containerStatuses[?(@.name==\"$container\")].state.terminated.exitCode}")"
    [[ -n "$code" ]] || { echo "job/$job ended without an exit code: kubectl -n $ns describe job/$job" >&2; exit 2; }
    exit "$code"

# Run every //go:generate directive in the module (controller-gen, stringer,
# and the like). A star that generates code says how in a //go:generate line
# beside the code it generates, not in a recipe here.
[doc('Run the go:generate directives')]
generate:
    go generate ./...

# The star's WIT world: resolve wit/ with its deps and prove the <star>-star
# world encodes as a component. CI's wit:validate atom runs this recipe in any
# tree that tracks wit/**/*.wit; a tree with no wit/ passes it as a no-op.
[doc('Resolve wit/ and prove the <star>-star world encodes as a component')]
validate:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ -d wit ]] || { echo "no wit/ — nothing to validate"; exit 0; }
    command -v wasm-tools >/dev/null || { echo "wasm-tools is required (cargo install wasm-tools)" >&2; exit 2; }
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    wasm-tools component wit wit/ >/dev/null
    wasm-tools component embed wit/ --world "{{star}}-star" --dummy -o "$tmp/core.wasm"
    wasm-tools component new "$tmp/core.wasm" -o "$tmp/star.wasm"
    wasm-tools validate "$tmp/star.wasm"

# >>> go-repo-template openapi — managed block, edits here are overwritten >>>
# openapi.json is the committed copy of the /openapi.json this star serves,
# written by stellar-core-go rest.OpenAPI and held by the TestOpenAPI drift test
# (resttest.OpenAPI) in the go:test lane. Never edit it by hand: regenerate it.
[doc('Regenerate openapi.json from the served surface')]
openapi:
    OPENAPI_UPDATE=1 go test -run 'TestOpenAPI$' ./...

# Where Go cannot run, the red TestOpenAPI's CI log carries the generated file
# between its BEGIN and END lines: pipe that log in to write openapi.json.
[doc('Write openapi.json from a TestOpenAPI drift log on stdin')]
openapi-unarmor:
    sed 's/^[[:space:]]*//' | sed -n '/^-----BEGIN openapi.json.gz.b64-----$/,/^-----END openapi.json.gz.b64-----$/p' | grep -v '^-----' | base64 -d | gunzip > openapi.json
# <<< go-repo-template openapi <<<
