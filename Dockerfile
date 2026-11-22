FROM node:24-alpine AS web
WORKDIR /src
ARG AVDA_WEB_BASE=/
COPY web/package*.json ./web/
RUN npm ci --prefix web
COPY web ./web
RUN AVDA_WEB_BASE=${AVDA_WEB_BASE} npm run build --prefix web

FROM golang:1.26-alpine AS server
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./internal/webui/assets
RUN CGO_ENABLED=0 go build -trimpath -o /out/avda ./cmd/avda

FROM alpine:3.23
ARG AVDA_WITH_CHROMIUM=false
RUN apk add --no-cache ca-certificates tzdata \
    && case "$AVDA_WITH_CHROMIUM" in \
        true) apk add --no-cache chromium ;; \
        false) ;; \
        *) echo "AVDA_WITH_CHROMIUM must be true or false" >&2; exit 1 ;; \
    esac \
    && addgroup -g 1000 avda \
    && adduser -D -u 1000 -G avda avda \
    && mkdir -p /data /data/javdb-chromium-profile \
    && chown 1000:1000 /data /data/javdb-chromium-profile \
    && chmod 0700 /data/javdb-chromium-profile
COPY --from=server /out/avda /usr/local/bin/avda
USER 1000:1000
ENV AVDA_ADDR=0.0.0.0:8787 AVDA_DB_PATH=/data/avda.db
EXPOSE 8787
ENTRYPOINT ["/usr/local/bin/avda"]
