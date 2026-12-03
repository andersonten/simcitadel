# The release image. GoReleaser builds the binary and passes it in the build
# context, one directory per platform. The kind acceptance builds from source
# instead, with cmd/citadel/Dockerfile.
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS certs
RUN apk add --no-cache ca-certificates

FROM scratch

ARG TARGETPLATFORM
# citadel calls Hydra, Backstage and a GraphQL gateway over TLS.
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY $TARGETPLATFORM/citadel /citadel

USER 65532:65532
ENTRYPOINT ["/citadel"]
