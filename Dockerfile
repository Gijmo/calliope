# Dockerfile — the calliope star image: the fleet's Go runtime base plus the
# binary the Gate built. No build stage (CA master-plan F14/F17; Rob: "FROM
# base + COPY").
#
# THE BINARY IS NOT COMPILED HERE. The push's Gate compiles the star's release
# once (foundry-tools go:release — CGO_ENABLED=0 -trimpath -ldflags="-s -w"),
# and the build lane stages the artifact at release/ in the build context
# before this file runs: `COPY release/…` is what asks for it (foundry-tools
# buildlane.CopiesRelease). release/ is never in the tree — .gitignore refuses
# it. The release builds ./cmd/calliope; the desktop sidecar
# (./cmd/calliope-sidecar) is built by hand for Windows and is not in the image.
#
# THE RUNTIME BASE IS distroless/static. foundry/base-images/go carries no boot
# wrapper: its ENTRYPOINT is empty and the CMD below is PID 1. Renovate moves
# the digest.
FROM registry.notusmi.com/foundry/base-images/go:stable@sha256:d0b5ceb99787b484900998b61d2c80c2e9a2673b40862848e85a969885e68317
COPY release/calliope /calliope

# 8207 is the REST door, STELLAR_REST_PLAINTEXT_PORT; the probes read that variable.
EXPOSE 8207

# CMD, not ENTRYPOINT: the base's ENTRYPOINT is empty, so this CMD is PID 1.
CMD ["/calliope"]
