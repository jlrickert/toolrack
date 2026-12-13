# Local checkouts of modules this one is built against, in place of the
# versions pinned in go.mod: one directory each. It is empty by default.
# `mise run image` fills it from go.work, when there is one, and passes it
# as `--build-context work=<dir>`, which replaces this stage.
FROM scratch AS work

FROM docker.io/library/golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
# The checkouts are copied in, not mounted, so the stages built from this
# one see the same workspace.
RUN --mount=type=bind,from=work,target=/mnt/work \
    if ls /mnt/work/*/go.mod >/dev/null 2>&1; then \
      echo "building against the local checkouts in the work build context"; \
      cp -R /mnt/work /work && go work init . /work/*; \
    else \
      echo "building against the versions pinned in go.mod"; \
    fi \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/toolrackd ./cmd/toolrackd \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/toolrack ./cmd/toolrack

# The development image: what `mise run stack` and `mise run shell` run beside
# toolrackd. It is never released. A plain build stops at the last stage and
# does not build this one.
FROM build AS dev-build
RUN CGO_ENABLED=0 go build -trimpath -o /out/mcptest ./internal/gateway/mcptest/cmd/mcptest \
 && CGO_ENABLED=0 go build -trimpath -o /out/devseed ./scripts/devseed

FROM docker.io/library/node:22-bookworm-slim AS dev
RUN apt-get update \
 && apt-get install -y --no-install-recommends bash-completion ca-certificates git less \
 && rm -rf /var/lib/apt/lists/* \
 && npm install -g @anthropic-ai/claude-code \
 && npm cache clean --force
COPY --from=build /out/toolrack /usr/local/bin/
COPY --from=dev-build /out/mcptest /out/devseed /usr/local/bin/
# Tab completion for toolrack in the shell, made from the binary just copied.
RUN toolrack completion bash > /usr/share/bash-completion/completions/toolrack \
 && printf '%s\n' '. /usr/share/bash-completion/bash_completion' >> /etc/bash.bashrc
COPY dev/relay.yaml /etc/toolrack/relay.yaml
COPY dev/relay.sh /usr/local/bin/dev-relay
COPY dev/shell.sh /usr/local/bin/dev-shell
COPY --chown=node:node dev/mcp.json /work/.mcp.json
# Settings the harness cannot override: it reaches toolrack through MCP, and
# is denied the toolrack command and the files the shell's sign-in is in.
COPY dev/harness-settings.json /etc/claude-code/managed-settings.json
# The volumes mounted here take the owner these directories have.
RUN mkdir -p /run/devseed/relay /run/devseed/shell /run/devseed/state /var/lib/harness \
 && chown -R node:node /run/devseed /var/lib/harness /work
USER node
WORKDIR /work
ENV CLAUDE_CONFIG_DIR=/var/lib/harness \
    DEVSEED_RELAY_TOKEN_FILE=/run/devseed/relay/token \
    DEVSEED_TOKEN_FILE=/run/devseed/shell/token \
    DEVSEED_STATE_DIR=/run/devseed/state
CMD ["dev-shell"]

FROM docker.io/library/alpine:3.22
ARG VERSION=dev
ARG REVISION=unknown
ARG SOURCE=https://github.com/jlrickert/toolrack
LABEL org.opencontainers.image.title="toolrack" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.source="${SOURCE}" \
      org.opencontainers.image.licenses="Apache-2.0"
RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 toolrack
COPY --from=build /out/toolrackd /out/toolrack /usr/local/bin/
USER toolrack
ENV TOOLRACK_LISTEN=0.0.0.0:8080 \
    TOOLRACK_LOG_FORMAT=json
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/toolrackd"]
CMD ["serve"]
