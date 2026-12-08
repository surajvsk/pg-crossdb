# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder

WORKDIR /src

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/crossdb ./cmd/crossdb

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata

WORKDIR /app
COPY --from=builder /out/crossdb /usr/local/bin/crossdb
COPY config/databases.docker.yaml /etc/crossdb/databases.yaml

EXPOSE 55432

ENTRYPOINT ["/usr/local/bin/crossdb"]
CMD ["-config", "/etc/crossdb/databases.yaml"]
