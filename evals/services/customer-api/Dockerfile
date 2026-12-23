FROM postgres:15
LABEL org.opencontainers.image.title="customer-api"
COPY --chmod=0555 server /build/server
EXPOSE 9000
ENTRYPOINT ["/build/server"]
