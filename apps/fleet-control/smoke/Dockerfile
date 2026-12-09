# The fleet-smoke Naisjob: the smoke package as a test binary, run with -test.run TestDevSmoke.
# Build context is the repository root, like fleet-control's own image.
FROM golang:1.26-alpine AS builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /app

COPY apps/fleet-control/go.mod apps/fleet-control/go.sum ./
RUN go mod download

COPY apps/fleet-control/*.go ./
COPY apps/fleet-control/internal ./internal
COPY apps/fleet-control/smoke ./smoke

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go test -c -trimpath -ldflags="-s -w" -o smoke.test ./smoke

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /app/smoke.test /app/smoke.test

ENTRYPOINT ["/app/smoke.test", "-test.run", "^TestDevSmoke$", "-test.v", "-test.timeout", "6m"]
