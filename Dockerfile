FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/sagemcom-exporter ./cmd/sagemcom-exporter

FROM alpine:3.22
RUN apk add --no-cache ca-certificates && addgroup -S exporter && adduser -S -G exporter exporter
USER exporter
COPY --from=build /out/sagemcom-exporter /usr/local/bin/sagemcom-exporter
EXPOSE 9780
ENTRYPOINT ["/usr/local/bin/sagemcom-exporter"]
