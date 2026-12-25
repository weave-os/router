# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26.10-bookworm AS tools-build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/initdb ./cmd/initdb
COPY internal ./internal
COPY smoke/hmmstub ./smoke/hmmstub
COPY deploy/selfhosted/standalone/hmm-stub ./deploy/selfhosted/standalone/hmm-stub
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    export CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" && \
    go build -o /router-initdb ./cmd/initdb && \
    go build -o /hmm-stub ./deploy/selfhosted/standalone/hmm-stub

FROM gcr.io/distroless/static-debian12:nonroot AS classifier
COPY --from=tools-build /hmm-stub /hmm-stub
ENTRYPOINT ["/hmm-stub", "serve"]

FROM docker.io/migrate/migrate:v4.17.1@sha256:de154de4b7f9d0d751aacb1ec6023f5fc96f874eb88b65d050f761a33376aa4b AS golang-migrate

# Same PostgreSQL 15 image as Compose, for its matching psql and libpq.
FROM docker.io/library/postgres:15.18-alpine@sha256:3d0f7584ed7d04e27fa050d6683a74746608faf21f202be78460d679cc56461f AS migrate
COPY --from=golang-migrate /usr/local/bin/migrate /usr/local/bin/migrate
COPY --from=tools-build /router-initdb /bundle/router-initdb
COPY db/migrations /migrations
COPY deploy/selfhosted/standalone/schema-version.sh deploy/selfhosted/standalone/migrate.sh /bundle/
RUN sh /bundle/schema-version.sh /migrations > /bundle/schema-version
USER postgres
ENTRYPOINT ["/bin/sh", "/bundle/migrate.sh"]
CMD []
