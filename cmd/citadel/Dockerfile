# The builder tag must satisfy the go directive in go.mod.
FROM golang:1.26-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /citadel ./cmd/citadel

FROM scratch
# citadel calls Hydra, Backstage and a GraphQL gateway over TLS.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /citadel /citadel
USER 65532:65532
ENTRYPOINT ["/citadel"]
