FROM docker.io/library/golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/toolrackd ./cmd/toolrackd \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/toolrack ./cmd/toolrack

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
