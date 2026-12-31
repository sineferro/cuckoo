# The card's program alone, for a card beside a machine's container. docs/guides/container.md says how it is run.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS go
RUN mkdir /cards

FROM go AS compiled
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETARCH
# as for a release, with its checks, so that the bytes are the same
RUN scripts/build-release.sh /built linux/$TARGETARCH

# Files by the names that a release gives them, as scripts/release-image.sh puts those of the release in the place of this stage
FROM scratch AS programs
COPY --from=compiled /built /

FROM scratch
ARG TARGETARCH
COPY --from=programs --chmod=0755 cuckoo-linux-$TARGETARCH /usr/bin/cuckoo
# no --chmod, as BuildKit would give the directories that it makes the mode of the file, and then nobody could enter them
COPY --from=programs LICENSES.txt /usr/share/doc/cuckoo/copyright
COPY examples/*.yaml /usr/share/cuckoo/
# a new volume here takes its owner from it
COPY --from=go --chown=1000:1000 --chmod=0700 /cards /cards
USER 1000:1000
ENTRYPOINT ["/usr/bin/cuckoo"]
