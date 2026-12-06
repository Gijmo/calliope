set shell := ["bash", "-euo", "pipefail", "-c"]

# The star name, read from the copier answers — matches the binary the
# Dockerfile installs at /<star> and the image published as rob/<star>. Not the
# directory name: a worktree's directory is named for its branch and session.
star := `sed -n 's/^name: *//p' .copier-answers.yml`

# List available recipes
default:
    @just --list

# Build artefacts and caches live on the engine now; this removes what predates that.
clean:
    rm -f /tmp/{{star}}
    rm -rf release

# Run `<star> admin <args>` as a one-shot Job, never inside the serving pod.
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
