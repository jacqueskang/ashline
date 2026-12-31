FROM golang:1.25 AS builder
WORKDIR /src

COPY site/intel/v1/models.json cli/internal/intel/snapshot.v1.json
COPY cli/ cli/

WORKDIR /src/cli
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ashline ./cmd/ashline

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/ashline /ashline

EXPOSE 4318 9090
ENTRYPOINT ["/ashline"]
CMD ["serve"]
