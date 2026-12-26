# Build stage
FROM golang:1.22-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/mineguard-exporter .

# Runtime stage
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /out/mineguard-exporter /usr/local/bin/mineguard-exporter
USER nobody
EXPOSE 9482
ENTRYPOINT ["/usr/local/bin/mineguard-exporter"]
