FROM golang:1.26-alpine AS builder

ARG TARGETOS
ARG TARGETARCH

# Built from the repo root so the replace directive can reach lib/actorjwt.
WORKDIR /src
COPY lib/actorjwt/ lib/actorjwt/
COPY apps/fleet-gateway-runtime/go.mod apps/fleet-gateway-runtime/go.sum* apps/fleet-gateway-runtime/
WORKDIR /src/apps/fleet-gateway-runtime
RUN go mod download

COPY apps/fleet-gateway-runtime/*.go ./
COPY apps/fleet-gateway-runtime/internal ./internal

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o main .

FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder /src/apps/fleet-gateway-runtime/main .

EXPOSE 8080

CMD ["./main"]
