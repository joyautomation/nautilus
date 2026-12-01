# The official naut runtime image (#1581): ghcr.io/joyautomation/naut.
# It holds the release's own static `naut` binary and nothing else (no shell,
# no package manager, CA roots included for MQTT/TLS), so it is built from the
# release archives, never compiled here. stage.sh lays them out as
# linux/<arch>/naut in the build context; buildx supplies TARGETARCH.
#
#   docker run --rm -p 8080:8080 -v "$PWD/myproject:/project" \
#     --user "$(id -u):$(id -g)" ghcr.io/joyautomation/naut
#
# The base image is pinned by digest (the index of
# gcr.io/distroless/static-debian12:nonroot): bump it on purpose.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG TARGETARCH
COPY linux/${TARGETARCH}/naut /usr/local/bin/naut
WORKDIR /project
# The tag API and dashboard; NAUTILUS_ADDR overrides (a manifest's own
# server.addr: localhost:8080 would not be reachable from outside).
ENV NAUTILUS_ADDR=:8080
EXPOSE 8080
ENTRYPOINT ["naut"]
CMD ["run", "/project"]
