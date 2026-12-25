# The card's program alone, for a card beside a machine's container. docs/guides/container.md says how it is run.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:0265811751813d84b20ece57dc7af6c2f9832595c5e8dc3d138f05aca9f9bf28 AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETARCH
# as for a release, with its checks, so that the bytes are the same
RUN scripts/build-release.sh /built linux/$TARGETARCH \
  && mkdir -p /out/usr/bin /out/usr/share/doc/cuckoo /out/usr/share/cuckoo /run/cards \
  && cp /built/cuckoo-linux-$TARGETARCH /out/usr/bin/cuckoo \
  && cp /built/LICENSES.txt /out/usr/share/doc/cuckoo/copyright \
  && cp examples/*.yaml /out/usr/share/cuckoo/

FROM scratch
COPY --from=go /out /
# a new volume here takes its owner from it
COPY --from=go --chown=1000:1000 --chmod=0700 /run/cards /cards
USER 1000:1000
ENTRYPOINT ["/usr/bin/cuckoo"]
