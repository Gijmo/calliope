# Dockerfile — the calliope star image: the fleet's bun base plus the bundle
# the Gate built. No build stage, and nothing installs or bundles here (CA
# master-plan F17).
#
# THE BUNDLE IS NOT BUILT HERE. The push's Gate builds it once (foundry-tools
# ts:release) ON THIS SAME BASE: `bun install --frozen-lockfile`, then
# the repo's package.json release script (`bun
# apps/calliope/scripts/bundle.ts release`), which bundle the streamable-HTTP
# entry and its dependencies into one bun-target file, release/server.js. No
# node_modules ship. Through the script rather than `bun build` inline: the
# core's Kafka client needs a resolve-time swap (its WebAssembly is read off
# disk relative to the module, which a one-file bundle cannot carry) and the
# CLI takes no plugins. The build lane stages the result at release/ in the
# build context before this file runs: `COPY release/…` is what asks for it
# (foundry-tools buildlane.CopiesRelease). release/ is never in the tree —
# .gitignore refuses it.
#
# THE BASE is oven/bun slim (foundry/base-images/bun); its ENTRYPOINT is empty,
# so this CMD is PID 1. Renovate moves the digest.
FROM registry.notusmi.com/foundry/base-images/bun:stable@sha256:355dec4c34817a6d572e75bf117d869ff80ff3e2604016fca1a0bce688356f24
WORKDIR /app
# Numeric, so the host and the kubelet can resolve it without the image's
# /etc/passwd: the base's bun user, measured uid=1000 gid=1000 on the running pod.
COPY --chown=1000:1000 release/server.js ./server.js
# The REST door is the star's only listener (REST mesh P7, wonka68-rm39): no
# /mcp, no loopback port. Flux sets the same port.
ENV NODE_ENV=production STELLAR_REST_PLAINTEXT_PORT=8207
USER 1000:1000
EXPOSE 8207
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD ["bun", "-e", "fetch('http://127.0.0.1:'+(process.env.STELLAR_REST_PLAINTEXT_PORT||8207)+'/live').then(function(r){process.exit(r.status===200?0:1)}).catch(function(){process.exit(1)})"]
CMD ["bun", "server.js"]
