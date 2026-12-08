FROM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fleet-deploy-action .

# git reads the committed blobs at GITHUB_SHA. Runs as root: a docker:// step
# must append to the runner-owned $GITHUB_STEP_SUMMARY. The released image is
# pinned by digest in fleet-deploy.yaml, so the apk version is fixed at release.
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
RUN apk add --no-cache git
COPY --from=builder /fleet-deploy-action /fleet-deploy-action
ENTRYPOINT ["/fleet-deploy-action"]
