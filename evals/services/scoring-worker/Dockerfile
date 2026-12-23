FROM scratch
LABEL org.opencontainers.image.title="scoring-worker"
COPY --chmod=0555 server /build/server
ENTRYPOINT ["/build/server"]
