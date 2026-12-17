# hytte-bot container image: one static binary on distroless, unprivileged.
#
#   docker run -v hytte-bot:/config -e HYTTE_BOT_CONFIG=/config/bot.json \
#     ghcr.io/hytte-chat/hytte-bot send -c deploys "hello"
#
# Until hytte publishes pkg/client, build with the hytte checkout as a named
# context:  docker buildx build --build-context hytte=../hytte .
ARG BUILDPLATFORM=linux/amd64
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build

ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev

COPY --from=hytte . /src/hytte
WORKDIR /src/hytte-bot
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN GOARM="${TARGETVARIANT#v}" CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/hytte-bot . \
 && mkdir -p /out/config

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

LABEL org.opencontainers.image.title="hytte-bot" \
      org.opencontainers.image.description="End-to-end encrypted bot client and webhook bridge for hytte" \
      org.opencontainers.image.url="https://hyttechat.com" \
      org.opencontainers.image.source="https://github.com/hytte-chat/hytte-bot" \
      org.opencontainers.image.licenses="MIT"

COPY --from=build /out/hytte-bot /usr/local/bin/hytte-bot
COPY --from=build --chown=65532:65532 /out/config /config

USER 65532:65532
ENV HYTTE_BOT_CONFIG=/config/bot.json
VOLUME /config
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/hytte-bot"]
