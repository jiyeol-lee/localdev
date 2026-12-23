FROM postgres:15
LABEL org.opencontainers.image.title="batch-worker"
COPY --chmod=0555 server /build/server
ENTRYPOINT ["/build/server"]
