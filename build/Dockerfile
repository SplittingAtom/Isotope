# The Go binaries. One file for all three: --build-arg BINARY=isotope-api.
FROM golang:1.27-alpine AS builder
ARG BINARY
ARG VERSION=dev
ARG COMMIT=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api api
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w \
      -X github.com/splittingatom/isotope/internal/version.Version=${VERSION} \
      -X github.com/splittingatom/isotope/internal/version.Commit=${COMMIT}" \
    -o /isotope "./cmd/${BINARY}"

# No shell, no package manager, a non-root user, and nothing written to disk.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=builder /isotope /isotope
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/isotope"]
