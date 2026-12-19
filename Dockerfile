FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
# В контекст можно положить локальную копию подписанных репозиториев Alpine.
RUN --mount=type=bind,source=packages,target=/packages \
    if [ -f /packages/main/x86_64/APKINDEX.tar.gz ]; then \
      printf '%s\n' /packages/main /packages/community > /etc/apk/repositories; \
    fi && apk add --no-cache ca-certificates ffmpeg && \
    ffmpeg -hide_banner -encoders 2>/dev/null | grep -q libopus
COPY --chmod=0555 server /usr/local/bin/notes
USER 65534:65534
ENTRYPOINT ["/usr/local/bin/notes"]
