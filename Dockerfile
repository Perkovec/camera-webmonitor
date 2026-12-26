FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN go test ./...
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /monitor .

FROM alpine:3.23
COPY --from=build /monitor /usr/local/bin/monitor
USER 10001:10001
EXPOSE 8080
EXPOSE 8189/udp
ENTRYPOINT ["monitor", "-config", "/config.json"]
