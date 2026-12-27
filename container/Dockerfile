FROM scratch
ARG TARGETARCH
ARG VERSION
ARG REVISION
LABEL org.opencontainers.image.source="https://github.com/wcpe/mcbot" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"

# 发行工具已验证 CGO_ENABLED=0。只复制目标平台的静态程序，不执行跨架构构建。
COPY --chmod=0555 mcbot-linux-${TARGETARCH} /mcbot
USER 65532:65532
STOPSIGNAL SIGTERM
ENTRYPOINT ["/mcbot"]
CMD ["-ipc"]
