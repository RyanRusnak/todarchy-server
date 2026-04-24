FROM golang:1.22 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/todarchy-server ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/todarchy-server /usr/local/bin/todarchy-server
VOLUME ["/data"]
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/todarchy-server"]
