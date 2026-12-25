# syntax=docker/dockerfile:1

# One multi-stage file for every binary. Pick the image with --target:
#
#   docker build -f deploy/docker/Dockerfile --target api     -t rp365-api .
#   docker build -f deploy/docker/Dockerfile --target worker  -t rp365-worker .
#   docker build -f deploy/docker/Dockerfile --target migrate -t rp365-migrate .
#
# Final images are distroless, static and run as a non-root user. They contain
# no shell and no secrets; configuration is injected through the environment.

# Both base images are pinned by digest, so every build starts from the same
# bytes. To take newer ones: `docker buildx imagetools inspect <image:tag>`
# and put the digest here (looked up 25 Dec 2026).
ARG GO_VERSION=1.26

FROM golang:${GO_VERSION}-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS runtime
USER nonroot:nonroot
WORKDIR /app

# The api image is the one the publish workflow builds and the cluster runs.
# It also carries the worker and the operational tools, so one image tag can
# serve the API, run the worker (command /app/worker), apply migrations
# (/app/migrate up), rebuild the search index (/app/reindex) and create an
# administrator (/app/adminctl) without publishing separate images.
FROM runtime AS api
COPY --from=build /out/api /out/worker /out/migrate /out/reindex /out/adminctl /out/seed /app/
EXPOSE 8080
ENTRYPOINT ["/app/api"]

FROM runtime AS worker
COPY --from=build /out/worker /app/worker
ENTRYPOINT ["/app/worker"]

FROM runtime AS adminctl
COPY --from=build /out/adminctl /app/adminctl
ENTRYPOINT ["/app/adminctl"]

FROM runtime AS migrate
COPY --from=build /out/migrate /app/migrate
ENTRYPOINT ["/app/migrate"]
CMD ["status"]
