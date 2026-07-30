FROM golang:1.25-alpine AS build
WORKDIR /src
# Dependencies are copied first so the module layer caches independently of
# source changes.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/app ./cmd/app

FROM alpine:3.20
RUN apk add --no-cache ca-certificates

# Run as an unprivileged user: the process only needs to make outbound
# connections and read its own binary, so root buys nothing.
RUN adduser -D -u 10001 engram
USER engram

COPY --from=build /out/app /usr/local/bin/app
ENTRYPOINT ["app"]
