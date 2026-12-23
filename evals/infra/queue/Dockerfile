FROM scratch
COPY goaws /goaws
COPY queues.yaml /queues.yaml
ENTRYPOINT ["/goaws", "-config", "/queues.yaml", "-loglevel", "warn"]
