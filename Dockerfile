# syntax=docker/dockerfile:1

ARG GOLANG_BUILDER=registry.access.redhat.com/ubi10/go-toolset:1.26
ARG BASE_IMAGE=registry.access.redhat.com/ubi10/ubi-minimal:latest

FROM $GOLANG_BUILDER AS builder

# Arguments required by OSBS / Konflux / Cachito build systems
ARG CACHITO_ENV_FILE=/remote-source/cachito.env
ARG REMOTE_SOURCE=.
ARG REMOTE_SOURCE_DIR=/remote-source
ARG REMOTE_SOURCE_SUBDIR=
ARG DEST_ROOT=/dest-root
ARG PROXY_VERSION=dev

ARG GO_BUILD_EXTRA_ARGS="-tags strictfipsruntime -trimpath -buildvcs=false"
ARG GO_BUILD_EXTRA_ENV_ARGS="CGO_ENABLED=1 GO111MODULE=on"

COPY $REMOTE_SOURCE $REMOTE_SOURCE_DIR
WORKDIR $REMOTE_SOURCE_DIR/$REMOTE_SOURCE_SUBDIR

USER root
RUN mkdir -p ${DEST_ROOT}/

RUN rm -f go.work go.work.sum

# No third-party dependencies today; kept for Cachito/Konflux parity.
RUN if [ ! -f $CACHITO_ENV_FILE ]; then go mod download ; fi

RUN if [ -f $CACHITO_ENV_FILE ] ; then source $CACHITO_ENV_FILE ; fi ; \
    env ${GO_BUILD_EXTRA_ENV_ARGS} go build ${GO_BUILD_EXTRA_ARGS} \
      -ldflags="-s -w -X main.version=${PROXY_VERSION}" \
      -o ${DEST_ROOT}/mcp-auth-proxy ./cmd/mcp-auth-proxy

FROM $BASE_IMAGE

ARG DEST_ROOT=/dest-root
ARG USER_ID=65532
ARG PROXY_VERSION=dev

LABEL com.redhat.component="mcp-auth-proxy-container" \
      name="openstack-k8s-operators/mcp-auth-proxy" \
      version="${PROXY_VERSION}" \
      summary="Loopback rotating-bearer auth-proxy sidecar for MCP servers" \
      description="Loopback HTTP reverse proxy that injects rotating Kubernetes projected ServiceAccount tokens toward MCP servers" \
      io.k8s.display-name="mcp-auth-proxy" \
      io.k8s.description="Loopback HTTP reverse proxy that injects rotating Kubernetes projected ServiceAccount tokens toward MCP servers" \
      io.openshift.tags="mcp,openstack,sidecar,auth"

# Only CA certificates are required for upstream HTTPS verification when --ca-file is omitted
RUN microdnf install -y --nodocs ca-certificates && \
    microdnf clean all && \
    rm -rf /var/cache/yum /var/cache/dnf

ENV USER_UID=$USER_ID \
    HOME=/tmp \
    TMPDIR=/tmp

WORKDIR /
COPY --from=builder ${DEST_ROOT}/mcp-auth-proxy /mcp-auth-proxy
COPY LICENSE /licenses/LICENSE

USER 65532:65532

ENTRYPOINT ["/mcp-auth-proxy"]
