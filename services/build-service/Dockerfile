FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /build-service .

FROM alpine:3.23
# git clones repositories; the docker CLI talks to the host daemon through the mounted socket.
RUN apk add --no-cache git docker-cli docker-cli-buildx ca-certificates
COPY --from=build /build-service /usr/local/bin/build-service
ENTRYPOINT ["build-service"]
