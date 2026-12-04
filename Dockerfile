# Static binary on an empty image: no shell, no libc, nothing but gciwog and CA certificates.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/gciwog ./cmd/gciwog \
 && mkdir -p /out/data

FROM scratch
LABEL org.opencontainers.image.source=https://github.com/cl8dep/gciwog \
      org.opencontainers.image.description="GitLab CI without GitLab" \
      org.opencontainers.image.licenses=MIT
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/gciwog /gciwog
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
WORKDIR /data
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/gciwog"]
