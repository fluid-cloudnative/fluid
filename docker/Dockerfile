# Build from the repository root with --target <component>. See docker/README.md.
ARG GO_IMAGE=golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0
ARG ALPINE_IMAGE=alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
ARG HELM_VERSION=v3.22.2.post1

FROM ${GO_IMAGE} AS go-base
WORKDIR /go/src/github.com/fluid-cloudnative/fluid

FROM go-base AS go-source
COPY . .

# Only controllers need Helm and versioned runtime charts.
FROM go-base AS controller-source
COPY hack/download-helm.sh hack/download-helm.sh
ARG HELM_VERSION
RUN hack/download-helm.sh ${HELM_VERSION}
# Preserve Helm binaries supplied by make download-helm in the build context.
COPY . .

FROM go-base AS charts-builder
COPY charts/ charts/
COPY hack/helm/pin_runtime_chart_version.sh hack/helm/
ARG FLUID_VERSION
RUN bash hack/helm/pin_runtime_chart_version.sh "${FLUID_VERSION}"

FROM ${ALPINE_IMAGE} AS runtime-base
RUN apk add --update bash curl iproute2 libc6-compat tzdata vim && \
    rm -rf /var/cache/apk/*

FROM runtime-base AS controller-base
RUN apk add --update wget && rm -rf /var/cache/apk/*
ARG TARGETARCH
ARG HELM_VERSION
COPY --from=controller-source /go/src/github.com/fluid-cloudnative/fluid/bin/helm/${HELM_VERSION}/helm-linux-${TARGETARCH} /usr/local/bin/ddc-helm
RUN chmod u+x /usr/local/bin/ddc-helm

FROM controller-base AS controller-with-charts
COPY --from=charts-builder /go/src/github.com/fluid-cloudnative/fluid/charts/ /charts

# Controllers
FROM controller-source AS dataset-builder
RUN make dataset-controller-build && \
    cp bin/dataset-controller /go/bin/dataset-controller

FROM controller-with-charts AS dataset
COPY --from=dataset-builder /go/bin/dataset-controller /usr/local/bin/dataset-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["dataset-controller", "start"]

FROM controller-source AS application-builder
RUN make application-controller-build && \
    cp bin/fluidapp-controller /go/bin/fluidapp-controller

FROM controller-with-charts AS application
COPY --from=application-builder /go/bin/fluidapp-controller /usr/local/bin/fluidapp-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["fluidapp-controller", "start"]

FROM controller-source AS alluxioruntime-builder
RUN make alluxioruntime-controller-build && \
    cp bin/alluxioruntime-controller /go/bin/alluxioruntime-controller

FROM controller-with-charts AS alluxioruntime
COPY --from=alluxioruntime-builder /go/bin/alluxioruntime-controller /usr/local/bin/alluxioruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["alluxioruntime-controller", "start"]

FROM controller-source AS jindoruntime-builder
RUN make jindoruntime-controller-build && \
    cp bin/jindoruntime-controller /go/bin/jindoruntime-controller

# Jindo ships only its own charts and the shared library.
FROM controller-base AS jindoruntime
COPY --from=charts-builder /go/src/github.com/fluid-cloudnative/fluid/charts/library /charts/library
COPY --from=charts-builder /go/src/github.com/fluid-cloudnative/fluid/charts/jindofs /charts/jindofs
COPY --from=charts-builder /go/src/github.com/fluid-cloudnative/fluid/charts/jindofsx /charts/jindofsx
COPY --from=charts-builder /go/src/github.com/fluid-cloudnative/fluid/charts/jindocache /charts/jindocache
COPY --from=jindoruntime-builder /go/bin/jindoruntime-controller /usr/local/bin/jindoruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["jindoruntime-controller", "start"]

FROM controller-source AS juicefsruntime-builder
RUN make juicefsruntime-controller-build && \
    cp bin/juicefsruntime-controller /go/bin/juicefsruntime-controller

FROM controller-with-charts AS juicefsruntime
COPY --from=juicefsruntime-builder /go/bin/juicefsruntime-controller /usr/local/bin/juicefsruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["juicefsruntime-controller", "start"]

FROM controller-source AS thinruntime-builder
RUN make thinruntime-controller-build && \
    cp bin/thinruntime-controller /go/bin/thinruntime-controller

FROM controller-with-charts AS thinruntime
COPY --from=thinruntime-builder /go/bin/thinruntime-controller /usr/local/bin/thinruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["thinruntime-controller", "start"]

FROM controller-source AS cacheruntime-builder
RUN make cacheruntime-controller-build && \
    cp bin/cacheruntime-controller /go/bin/cacheruntime-controller

FROM controller-with-charts AS cacheruntime
COPY --from=cacheruntime-builder /go/bin/cacheruntime-controller /usr/local/bin/cacheruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["cacheruntime-controller", "start"]

FROM controller-source AS efcruntime-builder
RUN make efcruntime-controller-build && \
    cp bin/efcruntime-controller /go/bin/efcruntime-controller

FROM controller-with-charts AS efcruntime
COPY --from=efcruntime-builder /go/bin/efcruntime-controller /usr/local/bin/efcruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["efcruntime-controller", "start"]

FROM controller-source AS vineyardruntime-builder
RUN make vineyardruntime-controller-build && \
    cp bin/vineyardruntime-controller /go/bin/vineyardruntime-controller

FROM controller-with-charts AS vineyardruntime
COPY --from=vineyardruntime-builder /go/bin/vineyardruntime-controller /usr/local/bin/vineyardruntime-controller
RUN chmod -R u+x /usr/local/bin/
CMD ["vineyardruntime-controller", "start"]

# CSI and webhook
FROM go-source AS csi-builder
RUN make csi-build && \
    cp bin/fluid-csi /go/bin/fluid-csi

FROM runtime-base AS csi
WORKDIR /
COPY --from=csi-builder /go/bin/fluid-csi /usr/local/bin/fluid-csi
COPY csi/shell/check_mount.sh /usr/local/bin/check_mount.sh
COPY csi/shell/entrypoint.sh /usr/local/bin/entrypoint.sh
COPY csi/shell/check_bind_mounts.sh /usr/local/bin/check_bind_mounts.sh
RUN chmod u+x /usr/local/bin/fluid-csi && \
    chmod u+x /usr/local/bin/check_mount.sh && \
    chmod u+x /usr/local/bin/entrypoint.sh && \
    chmod u+x /usr/local/bin/check_bind_mounts.sh
ENTRYPOINT ["entrypoint.sh"]

FROM go-source AS webhook-builder
RUN make webhook-build && \
    cp bin/fluid-webhook /go/bin/fluid-webhook

FROM runtime-base AS webhook
COPY --from=webhook-builder /go/bin/fluid-webhook /usr/local/bin/fluid-webhook
RUN mkdir -p /etc/k8s-webhook-server/certs && \
    chmod -R u+w /etc/k8s-webhook-server/certs && \
    chmod -R u+x /usr/local/bin/
CMD ["fluid-webhook", "start"]

# CRD upgrader
FROM runtime-base AS crds
COPY ./charts/fluid/fluid/crds /fluid/crds
COPY ./tools/crd-upgrade/upgrade-crds.sh /fluid/upgrade-crds.sh
ENV K8S_VERSION=v1.24.6
ARG TARGETARCH
RUN curl -o /usr/local/bin/kubectl https://storage.googleapis.com/kubernetes-release/release/${K8S_VERSION}/bin/linux/${TARGETARCH}/kubectl && chmod +x /usr/local/bin/kubectl
