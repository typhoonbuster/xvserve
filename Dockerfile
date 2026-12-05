# Container image of the server: the xvserver program alone.
#
# The server keeps its files (xvserver.json, certificates, saved state) in
# /data: mount a volume or a folder there to keep them. See README.md
# ("Docker") and docker-compose.yml.

FROM docker.io/library/golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /xvserver ./cmd/xvserver

FROM scratch
COPY --from=build /xvserver /xvserver
WORKDIR /data
VOLUME /data
# HTTPS API, Hall (real-time), Hall (non real-time), administration page
EXPOSE 32346 32348 32349 32350
ENTRYPOINT ["/xvserver"]
CMD ["serve"]
