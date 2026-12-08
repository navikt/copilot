FROM golang:1.26-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fleet-deploy-action .

# Not :nonroot: a docker:// step must append to the runner-owned $GITHUB_STEP_SUMMARY.
FROM gcr.io/distroless/static-debian12
COPY --from=builder /fleet-deploy-action /fleet-deploy-action
ENTRYPOINT ["/fleet-deploy-action"]
