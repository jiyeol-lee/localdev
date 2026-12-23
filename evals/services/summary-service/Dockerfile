FROM scratch
LABEL org.opencontainers.image.title="summary-service"
COPY --chmod=0555 server /build/server
EXPOSE 8000
ENTRYPOINT ["/build/server"]
