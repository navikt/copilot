FROM golang:1.26-alpine AS builder

ARG TARGETOS
ARG TARGETARCH

LABEL io.modelcontextprotocol.server.name="io.github.navikt/fleet-gateway"

# Built from the repo root so the replace directive can reach lib/actorjwt.
WORKDIR /src
COPY lib/actorjwt/ lib/actorjwt/
COPY apps/fleet-gateway/go.mod apps/fleet-gateway/go.sum* apps/fleet-gateway/
WORKDIR /src/apps/fleet-gateway
RUN go mod download

COPY apps/fleet-gateway/*.go ./
COPY apps/fleet-gateway/internal/ ./internal/

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o main .

FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder /src/apps/fleet-gateway/main .

EXPOSE 8080

CMD ["./main"]
