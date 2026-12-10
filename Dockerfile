# Multi-arch image for the alass sidecar. Build from the repository root:
#   docker build -f Dockerfile -t alass-sidecar .
FROM golang:1.27-bookworm AS sidecar
WORKDIR /src
COPY sidecar/go.mod sidecar/main.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/alass-sidecar .

FROM rust:1.83-bookworm AS alass
RUN cargo install alass-cli --version 2.0.0 --locked

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ffmpeg ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=alass /usr/local/cargo/bin/alass-cli /usr/local/bin/alass-cli
COPY --from=sidecar /out/alass-sidecar /usr/local/bin/alass-sidecar
ENV ALASS_MEDIA_ROOTS=/media \
    ALASS_ADDR=:8191 \
    ALASS_BIN=alass-cli \
    ALASS_TIMEOUT=10m
EXPOSE 8191
ENTRYPOINT ["/usr/local/bin/alass-sidecar"]
