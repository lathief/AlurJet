# syntax=docker/dockerfile:1

FROM golang:1.23.1-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY migrations/ ./migrations/

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/alurjet ./cmd/alurjet \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/mockapi ./cmd/mockapi

FROM gcr.io/distroless/static-debian12:nonroot AS alurjet
COPY --from=builder /out/alurjet /alurjet
USER nonroot:nonroot
ENTRYPOINT ["/alurjet"]

FROM gcr.io/distroless/static-debian12:nonroot AS mockapi
COPY --from=builder /out/mockapi /mockapi
USER nonroot:nonroot
ENTRYPOINT ["/mockapi"]
