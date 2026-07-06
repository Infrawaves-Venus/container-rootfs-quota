ARG GO_VERSION=1.26.4-trixie
ARG BASE_IMAGE=gcr.io/distroless/base-debian13:latest

FROM golang:${GO_VERSION} AS builder

ARG BASE_PROJECT=github.com/infrawaves-venus/venus-kit
ARG PROJECT=github.com/infrawaves-venus/container-rootfs-quota
ARG ARCH=amd64
ARG VERSION_PACKAGE=pkg/version
ARG NAME=agent
ARG VARIANT
ARG GC_FLAGS
ARG LD_FLAGS="-w -s"

ENV CGO_ENABLED=1 GOOS=linux GOARCH=${ARCH}

WORKDIR /go/src/${PROJECT}
RUN --mount=type=bind,source=/,target=/go/src/${PROJECT} go build \
-v -mod=vendor ${GC_FLAGS} -ldflags \
"${LD_FLAGS} -X \"${BASE_PROJECT}/${VERSION_PACKAGE}.CommitID=`git rev-parse HEAD`\" \
-X \"${BASE_PROJECT}/${VERSION_PACKAGE}.BuiltAt=`date -u +'%Y-%m-%dT%H:%M:%SZ'`\" \
-X \"${BASE_PROJECT}/${VERSION_PACKAGE}.Name=${NAME}\" \
-X \"${BASE_PROJECT}/${VERSION_PACKAGE}.Architecture=${ARCH}\" \
-X \"${BASE_PROJECT}/${VERSION_PACKAGE}.Variant=${VARIANT}\" \
-X \"${BASE_PROJECT}/${VERSION_PACKAGE}.RecentCommits=`git log -n 20 --oneline | tee /dev/null `\"" \
-o /opt/infrawaves/${NAME}.elf ${PROJECT}/cmd/${NAME}

FROM ${BASE_IMAGE}
ARG NAME=agent
ENV GIN_MODE=release
COPY --from=builder /opt/infrawaves/${NAME}.elf /usr/local/bin/${NAME}
VOLUME ["/etc/infrawaves"]
EXPOSE 443
ENTRYPOINT ["agent"]
