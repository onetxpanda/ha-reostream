ARG BUILD_FROM=alpine:3.21
FROM golang:1.26-alpine AS build

WORKDIR /src
COPY src/go.mod src/go.sum ./
COPY src/third_party ./third_party
RUN go mod download
COPY src/cmd ./cmd
COPY src/internal ./internal

ARG BUILD_VERSION=0.3.0
ENV CGO_ENABLED=0
RUN go build -trimpath \
    -ldflags="-s -w -X github.com/VoltTech21/reostream/internal/control.version=${BUILD_VERSION}" \
    -o /out/reostream ./cmd/reostream

FROM alpine:3.21

RUN apk add --no-cache iproute2 jq ca-certificates tzdata

COPY --from=build /out/reostream /usr/local/bin/reostream
COPY reostream-dhcp-script /usr/local/bin/reostream-dhcp-script
COPY run.sh /usr/local/bin/run.sh
RUN chmod +x /usr/local/bin/reostream /usr/local/bin/reostream-dhcp-script /usr/local/bin/run.sh

ENTRYPOINT ["/usr/local/bin/run.sh"]
