# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
#
# Builds the static podmantui binary. The binary is copied out of the image
# by scripts/build.sh and runs on the host as the user (it drives rootless podman).

ARG GO_IMAGE=docker.io/library/golang:1.25-alpine

FROM ${GO_IMAGE} AS deps
LABEL io.podmantui.project=podmantui
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download

FROM deps AS test
LABEL io.podmantui.project=podmantui
COPY . .
RUN go vet ./... && go test ./...

FROM test AS build
LABEL io.podmantui.project=podmantui
ARG VERSION=dev
RUN go build -ldflags "-s -w -X main.version=${VERSION}" -o /out/podmantui ./cmd/podmantui

FROM scratch AS final
LABEL io.podmantui.project=podmantui
COPY --from=build /out/podmantui /podmantui
ENTRYPOINT ["/podmantui"]
