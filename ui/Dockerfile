# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1-trixie AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/bind9-ui .

FROM debian:trixie-slim
ARG UID=1000
ARG GID=1000
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid "${GID}" ui \
    && useradd --uid "${UID}" --gid "${GID}" --no-create-home --shell /usr/sbin/nologin ui
COPY --from=build /out/bind9-ui /usr/local/bin/bind9-ui
USER ui
EXPOSE 5380
HEALTHCHECK --interval=60s --timeout=5s --retries=3 CMD ["bind9-ui", "healthcheck"]
ENTRYPOINT ["bind9-ui"]
