FROM oven/bun:1.3.5-alpine
WORKDIR /app
COPY node_modules ./node_modules
COPY src ./src
EXPOSE 4000
ENTRYPOINT ["bun", "--no-install", "src/server.ts"]
