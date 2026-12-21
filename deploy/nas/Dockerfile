# Build with deploy/nas/build-image.sh. The context contains only localgit and the launcher.
ARG BASE_IMAGE=debian:trixie-slim
FROM ${BASE_IMAGE}
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    bash ca-certificates fuse3 git gocryptfs tini util-linux \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --gid 10001 orbit && useradd --uid 10001 --gid 10001 -M -d /run/orbit/home orbit \
 && mkdir -p /nas /run/orbit /legacy
COPY --chmod=0755 localgit orbit-nas /usr/local/bin/
ENTRYPOINT ["/usr/bin/tini","--","/usr/local/bin/orbit-nas"]
CMD ["serve"]
