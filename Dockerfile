# A machine for agents. The build context is a folder with the binaries of a release:
#   scripts/build.sh && docker build -f Dockerfile -t hop dist
# Debian, because the tools that agents install there expect glibc.
FROM debian:stable-slim
ARG TARGETARCH
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl git openssh-client \
 && rm -rf /var/lib/apt/lists/*
COPY --chmod=755 hop-linux-${TARGETARCH} /usr/local/bin/hop
EXPOSE 4670 4670/udp
CMD ["hop", "serve"]
