FROM scratch
LABEL org.opencontainers.image.title="planning-service"
COPY --chmod=0555 server /build/server
EXPOSE 8001
ENTRYPOINT ["/build/server"]
