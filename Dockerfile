# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/shortlink ./cmd/shortlink

# distroless/static has CA certs and a non-root user, and no shell.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/shortlink /shortlink
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/shortlink"]
