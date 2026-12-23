FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.* ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -o /gateway .

FROM alpine
# Runs as root: the gateway needs the Docker socket.
COPY --from=build /gateway /gateway
ENTRYPOINT ["/gateway"]
