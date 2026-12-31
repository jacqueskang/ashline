FROM --platform=$BUILDPLATFORM golang:1.27 AS builder
WORKDIR /src

COPY site/intel/v1/models.json cli/internal/intel/snapshot.v1.json
COPY cli/ cli/

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev

WORKDIR /src/cli
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ashline ./cmd/ashline

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/ashline /ashline

EXPOSE 4318 9090
ENTRYPOINT ["/ashline"]
CMD ["serve"]
